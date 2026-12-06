package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/alex0esc/ceres/internal/inference"
	"github.com/alex0esc/ceres/pkg/config"
	"github.com/alex0esc/ceres/pkg/handles"
	"github.com/alex0esc/ceres/pkg/tool"
)

// SearxngTool queries a SearXNG instance and returns the results to the agent.
type SearxngTool struct {
	// HTTPClient allows overriding the client (useful for tests). Defaults to
	// a client with a 10s timeout if nil.
	HTTPClient *http.Client

	baseURL string
}

// NewSearxngTool constructs a SearxngTool, reading all relevant config
// values once up front.
func NewSearxngTool() *SearxngTool {
	baseURL := config.ReadEntry(inference.GetEndpointsConfig(), "tool_settings.searxng.url", "http://localhost:8080")

	return &SearxngTool{
		baseURL: baseURL,
	}
}

type searxngArgs struct {
	Query      string `json:"query"`
	MaxResults int    `json:"max_results"`
}

// searxngResponse models the subset of the SearXNG JSON API we care about.
type searxngResponse struct {
	Query   string `json:"query"`
	Results []struct {
		Title   string `json:"title"`
		URL     string `json:"url"`
		Content string `json:"content"`
		Engine  string `json:"engine"`
	} `json:"results"`
}

func (t *SearxngTool) Name() string {
	return "web_search"
}

func (t *SearxngTool) Description() string {
	return "Searches the web via a SearXNG instance and returns a list of results (title, url, snippet) for the given query." +
		"IMPORTANT: If using the tool avoid multiple small and simular sounding request, instead increase the number of max_results!" +
		"Before doing the next search first check the current Results with web_extract and reason if you really need another search!"
}

func (t *SearxngTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"query": map[string]any{
				"type":        "string",
				"description": "The search query to send to SearXNG.",
			},
			"max_results": map[string]any{
				"type":        []string{"integer", "null"},
				"description": "Maximum number of results to return (default 5, max 20). Set null for default.",
			},
		},
		"required":             []string{"query", "max_results"},
		"additionalProperties": false,
	}
}

func (t *SearxngTool) client() *http.Client {
	if t.HTTPClient != nil {
		return t.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (t *SearxngTool) Handler() tool.ToolHandler {
	return func(ctx context.Context, argumentsJSON string, handle handles.AgentHandle) (string, error) {
		var args searxngArgs
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", fmt.Errorf("web_search: invalid arguments: %w", err)
		}
		if strings.TrimSpace(args.Query) == "" {
			return "", fmt.Errorf("web_search: query must not be empty")
		}

		base := t.baseURL
		if base == "" {
			return "", fmt.Errorf("web_search: no SearXNG base URL configured (set SearxngTool.BaseURL or SEARXNG_URL)")
		}

		limit := args.MaxResults
		if limit <= 0 {
			limit = 5
		}
		if limit > 20 {
			limit = 20
		}

		reqURL := strings.TrimRight(base, "/") + "/search?" + url.Values{
			"q":      {args.Query},
			"format": {"json"},
		}.Encode()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
		if err != nil {
			return "", fmt.Errorf("web_search: failed to build request: %w", err)
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "agent-tool/searxng")

		body, err := doJSONRequest(ctx, t.client(), req, "searxng")
		if err != nil {
			return "", fmt.Errorf("web_search: %w", err)
		}

		var parsed searxngResponse
		if err := json.Unmarshal(body, &parsed); err != nil {
			return "", fmt.Errorf("web_search: failed to parse searxng response: %w", err)
		}

		type result struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content,omitempty"`
			Engine  string `json:"engine,omitempty"`
		}
		out := struct {
			Query   string   `json:"query"`
			Results []result `json:"results"`
		}{
			Query:   args.Query,
			Results: []result{},
		}

		for i, r := range parsed.Results {
			if i >= limit {
				break
			}
			out.Results = append(out.Results, result{
				Title:   r.Title,
				URL:     r.URL,
				Content: r.Content,
				Engine:  r.Engine,
			})
		}

		return marshalResult("web_search", out)
	}
}
