package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/alex0esc/ceres/internal/artifacts"
	"github.com/alex0esc/ceres/pkg/handles"
	"github.com/alex0esc/ceres/pkg/tool"
)

// FileDownloadTool streams artifacts from the agent's artifact store back into
// the sandbox container. Each input is a (token, dest_path) pair; dest_path
// must name the target file, not just a directory. Existing files are never
// overwritten – the whole call fails with an error instead.
type FileDownloadTool struct{}

func NewFileDownloadTool() FileDownloadTool {
	return FileDownloadTool{}
}

func (FileDownloadTool) Name() string {
	return "file_download"
}

func (FileDownloadTool) Description() string {
	return "Downloads one or more files from the artifact store into the sandbox container. " +
		"Each item needs a token (from a previous file_attach or a user upload) and a dest_path that names the exact target file which should be created." +
		"An existing destination file is never overwritten and no directories are created; the tool call fails with an error instead."
}

func (FileDownloadTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"files": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"token": map[string]any{
							"type":        "string",
							"description": "Artifact token to download.",
						},
						"dest_path": map[string]any{
							"type":        "string",
							"description": "Exact destination path inside the sandbox, including the filename, e.g. /test/downloadedfile.txt.",
						},
					},
					"required":             []string{"token", "dest_path"},
					"additionalProperties": false,
				},
				"description": "A list of files to download into the sandbox.",
			},
		},
		"required":             []string{"files"},
		"additionalProperties": false,
	}
}

func (FileDownloadTool) Handler() tool.ToolHandler {
	return func(ctx context.Context, argumentsJSON string, handle handles.AgentHandle) (string, error) {
		var args struct {
			Files []struct {
				Token    string `json:"token"`
				DestPath string `json:"dest_path"`
			} `json:"files"`
		}
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", fmt.Errorf("file_download: invalid arguments: %w", err)
		}
		if len(args.Files) == 0 {
			return "", fmt.Errorf("file_download: files must not be empty")
		}

		// Validate everything first, including duplicate destinations, so a
		// bad argument cannot cause a partially downloaded batch.
		seen := make(map[string]bool, len(args.Files))
		for _, f := range args.Files {
			if !artifacts.ValidToken(f.Token) {
				return "", fmt.Errorf("file_download: invalid token %q", f.Token)
			}
			if strings.TrimSpace(f.DestPath) == "" {
				return "", fmt.Errorf("file_download: dest_path must not be empty")
			}
			if seen[f.DestPath] {
				return "", fmt.Errorf("file_download: duplicate dest_path %q", f.DestPath)
			}
			seen[f.DestPath] = true
		}

		// Pre-flight check of all destinations in one exec call. This reports
		// conflicts before any file is written; streamFileToContainer still
		// enforces noclobber as the race-free final guard.
		quoted := make([]string, 0, len(args.Files))
		for _, f := range args.Files {
			quoted = append(quoted, shellQuote(f.DestPath))
		}
		checkCmd := "for p in " + strings.Join(quoted, " ") +
			`; do if [ -e "$p" ] || [ -L "$p" ]; then printf '%s\n' "$p"; fi; done`
		stdout, stderr, exitCode, err := runInContainer(ctx, handle.SandboxContainer(), checkCmd)
		if err != nil {
			return "", fmt.Errorf("file_download: failed to check destinations: %w", err)
		}
		if exitCode != 0 {
			return "", fmt.Errorf("file_download: failed to check destinations: %s", strings.TrimSpace(stderr))
		}
		if strings.TrimSpace(stdout) != "" {
			return "", fmt.Errorf("file_download: destination already exists: %s", strings.TrimSpace(stdout))
		}

		var total int64
		for _, f := range args.Files {
			src, err := artifacts.Open(handle.Name(), f.Token)
			if err != nil {
				return "", fmt.Errorf("file_download: invalid token %q: %w", f.Token, err)
			}
			written, err := streamFileToContainer(ctx, handle.SandboxContainer(), f.DestPath, src)
			src.Close()
			if err != nil {
				return "", fmt.Errorf("file_download: failed to download %q to %q: %w", f.Token, f.DestPath, err)
			}
			total += written
		}

		return fmt.Sprintf(
			"file_download succeeded: %d file(s) were streamed into the sandbox (%d bytes total).",
			len(args.Files), total,
		), nil
	}
}
