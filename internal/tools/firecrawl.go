package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/alex0esc/ceres/internal/inference"
	"github.com/alex0esc/ceres/pkg/config"
	"github.com/alex0esc/ceres/pkg/handles"
	"github.com/alex0esc/ceres/pkg/tool"
)

// WebExtractTool sends a scrape request to the Firecrawl API and returns the
// extracted page content (as Markdown) to the agent.
type WebExtractTool struct {
	// HTTPClient allows overriding the client (useful for tests). Defaults to
	// a client with a 60s timeout if nil (crawls can take a while).
	HTTPClient *http.Client

	apiKey  string
	baseURL string
}

// NewWebExtractTool constructs a WebExtractTool, reading all relevant
// config values once up front.
func NewWebExtractTool() *WebExtractTool {
	cfg := inference.GetEndpointsConfig()

	apiKey := config.ReadEntry(cfg, "tool_settings.firecrawl.api_key", "")
	baseURL := strings.TrimRight(config.ReadEntry(cfg, "tool_settings.firecrawl.url", "http://localhost:3002"), "/")

	return &WebExtractTool{
		apiKey:  apiKey,
		baseURL: baseURL,
	}
}

type webExtractArgs struct {
	URL       string `json:"url"`
	OnlyText  bool   `json:"only_main_content"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

// firecrawlScrapeRequest models the request body for POST /v1/scrape.
type firecrawlScrapeRequest struct {
	URL             string   `json:"url"`
	Formats         []string `json:"formats"`
	OnlyMainContent bool     `json:"onlyMainContent"`
}

// firecrawlScrapeResponse models the subset of the Firecrawl response we care about.
type firecrawlScrapeResponse struct {
	Success bool `json:"success"`
	Data    struct {
		Markdown string `json:"markdown"`
		Metadata struct {
			Title       string `json:"title"`
			Description string `json:"description"`
			SourceURL   string `json:"sourceURL"`
			StatusCode  int    `json:"statusCode"`
		} `json:"metadata"`
	} `json:"data"`
	Error string `json:"error"`
}

func (t *WebExtractTool) Name() string {
	return "web_extract"
}

func (t *WebExtractTool) Description() string {
	return "Fetches a URL via Firecrawl and returns the extracted page content as clean Markdown. " +
		"Use start_line/end_line to inspect long pages in manageable chunks and search for specific sections systematically. " +
		"IMPORTANT: If info is missing from the result, don't guess it -- extract another page or tell the user it's missing!"
}

func (t *WebExtractTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"url": map[string]any{
				"type":        "string",
				"description": "The URL of the page to extract content from.",
			},
			"only_main_content": map[string]any{
				"type":        []string{"boolean", "null"},
				"description": "If true (default), strips navigation, ads, and boilerplate, keeping only the main article/page content. Set null for default.",
			},
			"start_line": map[string]any{
				"type":        []string{"integer", "null"},
				"description": "1-based start line (inclusive). Set null or 0 to start at the first line.",
			},
			"end_line": map[string]any{
				"type":        []string{"integer", "null"},
				"description": "1-based end line (inclusive). Set null or 0 to read until the last line.",
			},
		},
		"required":             []string{"url", "only_main_content", "start_line", "end_line"},
		"additionalProperties": false,
	}
}
func (t *WebExtractTool) client() *http.Client {
	if t.HTTPClient != nil {
		return t.HTTPClient
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (t *WebExtractTool) Handler() tool.ToolHandler {
	return func(ctx context.Context, argumentsJSON string, handle handles.AgentHandle) (string, error) {
		var args webExtractArgs
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", fmt.Errorf("web_extract: invalid arguments: %w", err)
		}
		if strings.TrimSpace(args.URL) == "" {
			return "", fmt.Errorf("web_extract: url must not be empty")
		}

		// Default to true unless explicitly present as false. Since Go's zero
		// value for bool is false, we treat the JSON field as "opt-out" by
		// re-parsing into a map to detect presence.
		onlyMain := true
		var raw map[string]any
		if err := json.Unmarshal([]byte(argumentsJSON), &raw); err == nil {
			if v, ok := raw["only_main_content"].(bool); ok {
				onlyMain = v
			}
		}

		reqBody := firecrawlScrapeRequest{
			URL:             args.URL,
			Formats:         []string{"markdown"},
			OnlyMainContent: onlyMain,
		}
		bodyBytes, err := json.Marshal(reqBody)
		if err != nil {
			return "", fmt.Errorf("web_extract: failed to build request body: %w", err)
		}

		endpoint := t.baseURL + "/v1/scrape"
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			return "", fmt.Errorf("web_extract: failed to build request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+t.apiKey)

		respBytes, err := doJSONRequest(ctx, t.client(), req, "firecrawl")
		if err != nil {
			return "", fmt.Errorf("web_extract: %w", err)
		}

		var parsed firecrawlScrapeResponse
		if err := json.Unmarshal(respBytes, &parsed); err != nil {
			return "", fmt.Errorf("web_extract: failed to parse firecrawl response: %w", err)
		}

		if !parsed.Success {
			msg := parsed.Error
			if msg == "" {
				msg = "unknown error"
			}
			return "", fmt.Errorf("web_extract: firecrawl scrape failed: %s", msg)
		}

		if args.StartLine < 0 || args.EndLine < 0 {
			return "", fmt.Errorf("web_extract: start_line and end_line must be >= 0 (0 means default), got start_line=%d end_line=%d", args.StartLine, args.EndLine)
		}
		if args.StartLine > 0 && args.EndLine > 0 && args.StartLine > args.EndLine {
			return "", fmt.Errorf("web_extract: start_line (%d) must not be greater than end_line (%d)", args.StartLine, args.EndLine)
		}

		content := parsed.Data.Markdown
		lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
		if content == "" {
			lines = []string{}
		}
		totalLines := len(lines)

		start := args.StartLine
		end := args.EndLine
		if start <= 0 {
			start = 1
		}
		if end <= 0 || end > totalLines {
			end = totalLines
		}

		selected := []string{}
		if totalLines == 0 {
			start, end = 0, 0
		} else if start > totalLines {
			start = totalLines + 1
			end = totalLines
		} else {
			selected = lines[start-1 : end]
		}
		truncated := totalLines > 0 && (start > 1 || end < totalLines)

		out := struct {
			URL           string `json:"url"`
			Title         string `json:"title,omitempty"`
			Description   string `json:"description,omitempty"`
			Content       string `json:"content"`
			StartLine     int    `json:"start_line"`
			EndLine       int    `json:"end_line"`
			ReturnedLines int    `json:"returned_lines"`
			TotalLines    int    `json:"total_lines"`
			Truncated     bool   `json:"truncated,omitempty"`
			Note          string `json:"note"`
		}{
			URL:           args.URL,
			Title:         parsed.Data.Metadata.Title,
			Description:   parsed.Data.Metadata.Description,
			Content:       strings.Join(selected, "\n"),
			StartLine:     start,
			EndLine:       end,
			ReturnedLines: len(selected),
			TotalLines:    totalLines,
			Truncated:     truncated,
			Note:          "If info is missing, don't guess -- extract another page or say it's missing.",
		}
		return marshalResult("web_extract", out)
	}
}
