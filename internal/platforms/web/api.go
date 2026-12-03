package web

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/alex0esc/ceres/internal/artifacts"
	"github.com/alex0esc/ceres/internal/task"
	"github.com/alex0esc/ceres/internal/tools"
	"github.com/alex0esc/ceres/pkg/command"
	"github.com/alex0esc/ceres/pkg/handles"
)

// maxMessageBody caps a single JSON POST so a huge image cannot exhaust memory.
const maxMessageBody = 32 << 20 // 32 MiB

// Limits for the multipart variant: images stay in memory, ordinary files are
// streamed to the artifact store and may be many gigabytes large.
const (
	maxUploadTextBytes  = 64 << 10
	maxUploadImageBytes = 20 << 20
)

// uploadFilename strips any client-supplied directory from a multipart
// filename. Browsers normally send a basename, but a crafted client must not
// be able to influence where an artifact ends up.
func uploadFilename(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	if name == "" || name == "." || name == "/" {
		return "file"
	}
	return name
}

type messageImage struct {
	Base64   string `json:"base64"`
	MimeType string `json:"mime_type"`
}

type messageRequest struct {
	Text   string         `json:"text"`
	Agent  string         `json:"agent"`
	Images []messageImage `json:"images"`
}

type agentInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	State       string `json:"state"`
}

// commandInfo is the JSON-safe view of command.Command. Handlers are functions
// and cannot be serialized, so only names, descriptions and the nested command
// tree are sent; that is everything the browser autocomplete needs.
type commandInfo struct {
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Subcommands []commandInfo `json:"subcommands,omitempty"`
}

func commandInfos(cmds []command.Command) []commandInfo {
	if len(cmds) == 0 {
		return nil
	}
	out := make([]commandInfo, 0, len(cmds))
	for _, c := range cmds {
		out = append(out, commandInfo{
			Name:        c.Name,
			Description: c.Description,
			Subcommands: commandInfos(c.Subcommands),
		})
	}
	return out
}

// handleCommands exposes the registered command tree so the browser can build
// slash-command autocomplete without duplicating any command definitions.
func (w *Web) handleCommands(rw http.ResponseWriter, _ *http.Request) {
	rw.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(rw).Encode(map[string]any{
		"commands": commandInfos(command.All()),
	})
}

// handleStatus reports the selected agent's live token usage and compression
// state. The browser polls it to keep the header counter and working indicator
// in sync without waiting for a fresh WebSocket snapshot.
func (w *Web) handleStatus(rw http.ResponseWriter, req *http.Request) {
	agnt, ok := w.agentHandle(req.URL.Query().Get("agent"))
	if !ok {
		http.Error(rw, "no agent available", http.StatusServiceUnavailable)
		return
	}

	rw.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(rw).Encode(map[string]any{
		"tokens":      agnt.ClientHandle().TotalTokens(),
		"compressing": agnt.ClientHandle().IsCompressing(),
		"state":       strings.ToLower(agnt.State().String()),
		"image_mode":  agnt.ImageMode(),
	})
}

// handleAgents lists all available agents in a stable order so the sidebar can
// show them. "current" marks the agent a fresh WebSocket would attach to.
func (w *Web) handleAgents(rw http.ResponseWriter, _ *http.Request) {
	w.mu.Lock()
	agents := w.agents
	w.mu.Unlock()

	names := make([]string, 0, len(agents))
	for name := range agents {
		names = append(names, name)
	}
	slices.Sort(names)

	infos := make([]agentInfo, 0, len(names))
	for _, name := range names {
		agnt := agents[name]
		infos = append(infos, agentInfo{
			Name:        agnt.Name(),
			Description: agnt.Description(),
			State:       agnt.State().String(),
		})
	}

	current := ""
	if agnt, ok := w.agentHandle(""); ok {
		current = agnt.Name()
	}

	rw.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(rw).Encode(map[string]any{
		"agents":  infos,
		"current": current,
	})
}

// handleMessage accepts a prompt from the browser and forwards it to the
// selected agent. The reply itself arrives asynchronously over the WebSocket,
// just like tokens triggered by any other platform. Slash commands are handled
// synchronously and their result is returned in the response.
func (w *Web) handleMessage(rw http.ResponseWriter, req *http.Request) {
	// File uploads cannot go through the JSON body: they must be streamed
	// straight into the artifact store instead of being base64-buffered.
	if strings.HasPrefix(req.Header.Get("Content-Type"), "multipart/form-data") {
		w.handleMessageMultipart(rw, req)
		return
	}

	req.Body = http.MaxBytesReader(rw, req.Body, maxMessageBody)
	var body messageRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		http.Error(rw, "invalid json body", http.StatusBadRequest)
		return
	}

	text := strings.TrimSpace(body.Text)

	// Decode and validate every image before submitting the task. The mime type
	// is sniffed from the bytes, exactly like Discord's attachment handler does,
	// so a client-supplied type cannot smuggle non-images into the history.
	images := make([]task.ImageInput, 0, len(body.Images))
	for _, img := range body.Images {
		data, err := base64.StdEncoding.DecodeString(img.Base64)
		if err != nil {
			http.Error(rw, "invalid image data", http.StatusBadRequest)
			return
		}
		mimeType := tools.DetectImageMimeType("", data)
		if mimeType == "" {
			http.Error(rw, "unsupported image type", http.StatusBadRequest)
			return
		}
		images = append(images, task.ImageInput{Base64Image: img.Base64, MimeType: mimeType})
	}

	if text == "" && len(images) == 0 {
		http.Error(rw, "empty message", http.StatusBadRequest)
		return
	}

	agnt, ok := w.agentHandle(body.Agent)
	if !ok {
		http.Error(rw, "no agent available", http.StatusServiceUnavailable)
		return
	}

	w.submitPrompt(rw, agnt, text, images, nil)
}

// handleMessageMultipart accepts text, images and arbitrary files in one
// request. Images are bounded and buffered for history; files are streamed
// into the artifact store and only their metadata rides along in the prompt.
// Everything ends up in a single user entry via AppendUserPrompt.
func (w *Web) handleMessageMultipart(rw http.ResponseWriter, req *http.Request) {
	agnt, ok := w.agentHandle(req.URL.Query().Get("agent"))
	if !ok {
		http.Error(rw, "no agent available", http.StatusServiceUnavailable)
		return
	}
	reader, err := req.MultipartReader()
	if err != nil {
		http.Error(rw, "invalid multipart body", http.StatusBadRequest)
		return
	}

	var text string
	images := make([]task.ImageInput, 0)
	files := make([]task.FileInput, 0)

	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			http.Error(rw, "invalid multipart body", http.StatusBadRequest)
			return
		}

		switch part.FormName() {
		case "text":
			data, err := io.ReadAll(io.LimitReader(part, maxUploadTextBytes+1))
			part.Close()
			if err != nil || len(data) > maxUploadTextBytes {
				http.Error(rw, "text is too large", http.StatusBadRequest)
				return
			}
			text = strings.TrimSpace(string(data))

		case "image":
			filename := uploadFilename(part.FileName())
			// With image mode off, images take the same path as files: stream
			// them into artifacts instead of buffering them as base64.
			if !agnt.ImageMode() {
				token, size, err := artifacts.Store(agnt.Name(), part)
				part.Close()
				if err != nil {
					log.Printf("web: failed to store uploaded image: %v", err)
					http.Error(rw, "failed to store file", http.StatusInternalServerError)
					return
				}
				files = append(files, task.FileInput{Token: token, Filename: filename, Size: size})
				continue
			}
			data, err := io.ReadAll(io.LimitReader(part, maxUploadImageBytes+1))
			part.Close()
			if err != nil || len(data) > maxUploadImageBytes {
				http.Error(rw, "image is too large", http.StatusBadRequest)
				return
			}
			mimeType := tools.DetectImageMimeType(filename, data)
			if mimeType == "" {
				http.Error(rw, "unsupported image type", http.StatusBadRequest)
				return
			}
			images = append(images, task.ImageInput{
				Base64Image: base64.StdEncoding.EncodeToString(data),
				MimeType:    mimeType,
			})

		case "file":
			filename := uploadFilename(part.FileName())
			token, size, err := artifacts.Store(agnt.Name(), part)
			part.Close()
			if err != nil {
				log.Printf("web: failed to store uploaded file: %v", err)
				http.Error(rw, "failed to store file", http.StatusInternalServerError)
				return
			}
			files = append(files, task.FileInput{Token: token, Filename: filename, Size: size})

		default:
			part.Close()
		}
	}

	if text == "" && len(images) == 0 && len(files) == 0 {
		http.Error(rw, "empty message", http.StatusBadRequest)
		return
	}
	w.submitPrompt(rw, agnt, text, images, files)
}

// submitPrompt forwards one prompt to the agent. Slash commands are answered
// synchronously; everything else is answered over the WebSocket.
func (w *Web) submitPrompt(rw http.ResponseWriter, agnt handles.AgentHandle, text string, images []task.ImageInput, files []task.FileInput) {
	if handled, msg := command.CheckCommand(agnt, text); handled {
		rw.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(rw).Encode(map[string]any{
			"command_result": msg,
			"image_mode":     agnt.ImageMode(),
		})
		return
	}

	tsk := task.TaskAskSingle(task.Prompt{Text: text, Images: images, Files: files}, w.messageTimeout)
	results := agnt.SubmitTasks([]task.Task{tsk})
	go func() {
		if err := (<-results[0]).Err; err != nil {
			slog.Error("web: error while processing message", "agent", agnt.Name(), "error", err)
			agnt.ClientHandle().PublishError(err.Error())
		}
	}()

	rw.WriteHeader(http.StatusNoContent)
}
