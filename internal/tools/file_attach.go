package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/alex0esc/ceres/internal/artifacts"
	"github.com/alex0esc/ceres/internal/task"
	"github.com/alex0esc/ceres/pkg/handles"
	"github.com/alex0esc/ceres/pkg/tool"
)

// FileAttachTool attaches files from the sandbox to the agent's chat history.
// The files are stored as artifacts and appended to the history as one user
// entry, like view_image does for images. The token/filename/size metadata is
// part of that user entry, so the tool result only confirms success.
type FileAttachTool struct{}

func NewFileAttachTool() FileAttachTool {
	return FileAttachTool{}
}

func (FileAttachTool) Name() string {
	return "file_attach"
}

func (FileAttachTool) Description() string {
	return "Attaches one or more files from the sandbox container to the chat and makes it visible for the user. " +
		"The files are streamed into the the artifact store and thier metadata is appended as a user message. " +
		"This tool call makes it possible for the user to download any file directly from the artifact store." +
		"Use this tool call to send any files to the user."
}

func (FileAttachTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"paths": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Absolute or working-directory-relative paths of the files inside the sandbox container.",
			},
		},
		"required":             []string{"paths"},
		"additionalProperties": false,
	}
}

func (FileAttachTool) Handler() tool.ToolHandler {
	return func(ctx context.Context, argumentsJSON string, handle handles.AgentHandle) (string, error) {
		var args struct {
			Paths []string `json:"paths"`
		}
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", fmt.Errorf("file_attach: invalid arguments: %w", err)
		}
		if len(args.Paths) == 0 {
			return "", fmt.Errorf("file_attach: paths must not be empty")
		}

		files := make([]task.FileInput, 0, len(args.Paths))
		for _, filePath := range args.Paths {
			if strings.TrimSpace(filePath) == "" {
				return "", fmt.Errorf("file_attach: path must not be empty")
			}

			// The docker exec output is piped straight into the artifact store,
			// so even multi-gigabyte files never sit in memory as a whole.
			reader, writer := io.Pipe()
			go func(p string, w *io.PipeWriter) {
				_, err := streamFileFromContainer(ctx, handle.SandboxContainer(), p, w, noSizeLimit)
				w.CloseWithError(err)
			}(filePath, writer)

			token, size, err := artifacts.Store(handle.Name(), reader)
			reader.Close()
			if err != nil {
				return "", fmt.Errorf("file_attach: failed to attach %q: %w", filePath, err)
			}
			files = append(files, task.FileInput{
				Token:    token,
				Filename: path.Base(filePath),
				Size:     size,
			})
		}

		handle.ClientHandle().AppendUserPrompt(task.Prompt{Files: files})

		// token, filename and size are already visible to the model through
		// the user message that was just appended, so repeating them here
		// would only duplicate data. The result just confirms the outcome.
		return fmt.Sprintf(
			"file_attach succeeded: %d file(s) were appended to the chat as a user message and are available to the user for download.",
			len(files),
		), nil
	}
}
