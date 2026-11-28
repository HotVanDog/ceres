package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/alex0esc/ceres/internal/task"
	"github.com/alex0esc/ceres/pkg/config"
	"github.com/alex0esc/ceres/pkg/handles"
	"github.com/alex0esc/ceres/pkg/tool"
)

// ViewImageTool reads images from the sandbox container and appends them
// to the agent's chat history as base64-encoded images in one user entry.
type ViewImageTool struct{}

// NewViewImageTool constructs a ViewImageTool. The maximum image size is
// configured per agent and read in the handler.
func NewViewImageTool() ViewImageTool {
	return ViewImageTool{}
}

func (ViewImageTool) Name() string {
	return "view_image"
}

func (ViewImageTool) Description() string {
	return "Reads one or more images from the sandbox container and appends them as a user prompt in the chat history. " +
		"The paths may be absolute or relative to the sandbox working directory. A maximum image size applies per image configured by the user. " +  
		"Use this tool to inspect images in the sandbox to see if your code is working correctly or to extract data from documents."
}

func (ViewImageTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"paths": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "A list of absolute or working-directory-relative paths of the images inside the sandbox container.",
			},
		},
		"required":             []string{"paths"},
		"additionalProperties": false,
	}
}

func (ViewImageTool) Handler() tool.ToolHandler {
	return func(ctx context.Context, argumentsJSON string, handle handles.AgentHandle) (string, error) {
		var args struct {
			Paths []string `json:"paths"`
		}

		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", fmt.Errorf("view_image: invalid arguments: %w", err)
		}
		if len(args.Paths) == 0 {
			return "", fmt.Errorf("view_image: paths must not be empty")
		}

		var defSize int64 = 8192
		maxSize := config.ReadEntry(handle.Config(), "tool_settings.view_image.max_size_kb", defSize) * 1024

		type imageInfo struct {
			Path     string `json:"path"`
			MimeType string `json:"mime_type"`
			Size     int64  `json:"size"`
		}

		imageInputs := make([]task.ImageInput, 0, len(args.Paths))
		infos := make([]imageInfo, 0, len(args.Paths))
		for _, imagePath := range args.Paths {
			if strings.TrimSpace(imagePath) == "" {
				return "", fmt.Errorf("view_image: path must not be empty")
			}

			var buf bytes.Buffer
			readCtx, cancel := context.WithTimeout(ctx, sandboxOpTimeout+2*killAfterBuffer)
			size, err := streamFileFromContainer(readCtx, handle.SandboxContainer(), imagePath, &buf, maxSize)
			cancel()
			if err != nil {
				return "", fmt.Errorf("view_image: %w", err)
			}
			imageData := buf.Bytes()

			mimeType := DetectImageMimeType(imagePath, imageData)
			if mimeType == "" {
				return "", fmt.Errorf(
					"view_image: could not determine a supported image MIME type for %q",
					imagePath,
				)
			}

			imageInputs = append(imageInputs, task.ImageInput{
				MimeType:    mimeType,
				Base64Image: base64.StdEncoding.EncodeToString(imageData),
			})
			infos = append(infos, imageInfo{Path: imagePath, MimeType: mimeType, Size: size})
		}

		// Append all images in one user entry, like file_attach does for files.
		handle.ClientHandle().AppendUserPrompt(task.Prompt{Images: imageInputs})

		// The appended user message contains the images themselves but no
		// textual metadata, so path/mime_type/size are still new information.
		out := struct {
			Images  []imageInfo `json:"images"`
			Message string      `json:"message"`
		}{
			Images:  infos,
			Message: fmt.Sprintf("view_image succeeded: %d image(s) were appended to the chat.", len(infos)),
		}

		result, err := json.Marshal(out)
		if err != nil {
			return "", fmt.Errorf("view_image: failed to marshal result: %w", err)
		}

		return string(result), nil
	}
}

func DetectImageMimeType(path string, data []byte) string {
	detected := http.DetectContentType(data)
	if strings.HasPrefix(detected, "image/") {
		return detected
	}

	ext := strings.ToLower(filepath.Ext(path))
	if ext != "" {
		if mimeType := mime.TypeByExtension(ext); strings.HasPrefix(mimeType, "image/") {
			return mimeType
		}

		switch ext {
		case ".jpg", ".jpeg":
			return "image/jpeg"
		case ".png":
			return "image/png"
		case ".gif":
			return "image/gif"
		case ".webp":
			return "image/webp"
		case ".bmp":
			return "image/bmp"
		case ".tif", ".tiff":
			return "image/tiff"
		}
	}

	return ""
}
