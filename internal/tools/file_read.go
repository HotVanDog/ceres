package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/alex0esc/ceres/pkg/handles"
	"github.com/alex0esc/ceres/pkg/tool"
)

// FileReadTool reads a file inside the sandbox container and returns its
// content, optionally prefixed with line numbers.
type FileReadTool struct{}

// NewFileReadTool constructs a FileReadTool.
func NewFileReadTool() FileReadTool {
	return FileReadTool{}
}

func (FileReadTool) Name() string {
	return "file_read"
}

func (FileReadTool) Description() string {
	return "Reads a file inside the sandbox container and returns its content. By default, each line is prefixed by " +
		"its line number (format: \"<line_number>: <content>\"); use the line numbers to target specific lines " +
		"with file-editing tools. Set 'line_numbers' to false to get the raw content without line numbers. " +
		"Optionally provide 'start_line' and/or 'end_line' (1-based, inclusive) to only return a slice of the file " +
		"instead of the full content; line numbers always refer to the position in the full file."
}

func (FileReadTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Absolute or working-directory-relative path of the file to read inside the sandbox container.",
			},
			"start_line": map[string]any{
				"type":        []string{"integer", "null"},
				"description": "Optional 1-based line number to start reading from (inclusive). Defaults to the first line.",
			},
			"end_line": map[string]any{
				"type":        []string{"integer", "null"},
				"description": "Optional 1-based line number to stop reading at (inclusive). Defaults to the last line.",
			},
			"line_numbers": map[string]any{
				"type":        []string{"boolean", "null"},
				"description": "Optional. Whether to prefix each line with its line number. Defaults to true.",
			},
		},
		"required":             []string{"path", "start_line", "end_line", "line_numbers"},
		"additionalProperties": false,
	}
}

func (t FileReadTool) Handler() tool.ToolHandler {
	return func(ctx context.Context, argumentsJSON string, handle handles.AgentHandle) (string, error) {
		var args struct {
			Path        string `json:"path"`
			StartLine   int    `json:"start_line"`
			EndLine     int    `json:"end_line"`
			LineNumbers *bool  `json:"line_numbers"`
		}
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", fmt.Errorf("file_read: invalid arguments: %w", err)
		}
		if args.Path == "" {
			return "", fmt.Errorf("file_read: path must not be empty")
		}
		if args.StartLine < 0 || args.EndLine < 0 {
			return "", fmt.Errorf("file_read: start_line and end_line must be positive line numbers, got start_line=%d end_line=%d", args.StartLine, args.EndLine)
		}
		if args.StartLine > 0 && args.EndLine > 0 && args.StartLine > args.EndLine {
			return "", fmt.Errorf("file_read: start_line (%d) must not be greater than end_line (%d)", args.StartLine, args.EndLine)
		}

		// Line numbers are on unless explicitly disabled (null/omitted = true).
		withLineNumbers := args.LineNumbers == nil || *args.LineNumbers

		execCtx, cancel := context.WithTimeout(ctx, sandboxOpTimeout+2*killAfterBuffer)
		defer cancel()
		// "cat" is used instead of the docker SDK's file-copy API so we can
		// reuse the existing exec plumbing (runInContainer) and get a clear
		// stderr/exit code if the file is missing or unreadable.
		cmd := fmt.Sprintf("cat -- %s", shellQuote(args.Path))
		stdout, stderr, exitCode, err := runInContainer(execCtx, handle.SandboxContainer(), cmd)
		if err != nil {
			return "", fmt.Errorf("file_read: failed to read file from sandbox: %w", err)
		}
		if exitCode != 0 {
			return "", fmt.Errorf("file_read: cat exited with code %d: %s", exitCode, strings.TrimSpace(stderr))
		}

		content, err := formatLines(stdout, args.StartLine, args.EndLine, withLineNumbers)
		if err != nil {
			return "", fmt.Errorf("file_read: %w", err)
		}

		out := struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}{
			Path:    args.Path,
			Content: content,
		}
		return marshalResult("file_read", out)
	}
}

// formatLines selects the lines start..end (1-based, inclusive; values <= 0
// mean "from the first line" / "until the last line") from content and
// returns them joined by "\n". If withNumbers is true, each line is prefixed
// with its line number in the full file ("<n>: <line>").
func formatLines(content string, start, end int, withNumbers bool) (string, error) {
	sliced := start > 0 || end > 0

	content = strings.TrimSuffix(content, "\n")
	if content == "" {
		if sliced {
			return "", fmt.Errorf("file is empty, no lines to select")
		}
		return "", nil
	}

	lines := strings.Split(content, "\n")
	total := len(lines)

	if start <= 0 {
		start = 1
	}
	if end <= 0 || end > total {
		end = total
	}
	if start > end {
		return "", fmt.Errorf("start_line %d is beyond the file's available lines (1-%d)", start, total)
	}

	var b strings.Builder
	for i := start - 1; i < end; i++ {
		if i > start-1 {
			b.WriteByte('\n')
		}
		if withNumbers {
			fmt.Fprintf(&b, "%d: %s", i+1, lines[i])
		} else {
			b.WriteString(lines[i])
		}
	}
	return b.String(), nil
}
