package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/alex0esc/ceres/pkg/handles"
	"github.com/bwmarrin/discordgo"
)

// all subagents needed for subagent tools
var subAgents map[string]handles.AgentHandle = nil

// sandboxOpTimeout is the fixed, ample timeout used by the lightweight sandbox
// operations (file read/edit, view_image, discord file reads) that don't need
// a user-tunable, potentially long-running timeout like bash.
const sandboxOpTimeout = 10 * time.Second

func SetSubagents(agents map[string]handles.AgentHandle) {
	subAgents = agents
}

func getSubagents() map[string]handles.AgentHandle {
	if subAgents == nil {
		log.Fatal("subagents have not been intialized!")
	}
	return subAgents
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// marshalResult encodes a tool result as JSON and adds the tool's error prefix.
func marshalResult(name string, v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("%s: failed to marshal result: %w", name, err)
	}
	return string(b), nil
}

// doJSONRequest executes an HTTP request for the HTTP-based tools and returns
// the response body. Callers decode it and add their own tool-specific wording.
func doJSONRequest(ctx context.Context, c *http.Client, req *http.Request, label string) ([]byte, error) {
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to reach %s: %w", label, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read %s response: %w", label, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s returned status %s: %s", label, resp.Status, truncateString(string(body), 300))
	}
	return body, nil
}

// truncateString shortens s to n bytes with a trailing ellipsis.
func truncateString(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// discordMaxMessageLength is the maximum number of characters allowed per
// Discord message. Discord's hard limit is 2000 for normal messages (up to
// 4000 in some boosted contexts); we stay safely under that.
const discordMaxMessageLength = 1900

// SendChunked sends msg to the given channel, splitting it into multiple
// messages if it exceeds Discord's length limit. If files are provided, they
// are attached to the final message.
func SendChunked(s *discordgo.Session, channelID, msg string, files ...*discordgo.File) error {
	chunks := splitMessage(msg, discordMaxMessageLength)
	if len(chunks) == 0 {
		chunks = []string{""}
	}

	for i, chunk := range chunks {
		last := i == len(chunks)-1
		if last && len(files) > 0 {
			if _, err := s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
				Content: chunk,
				Files:   files,
			}); err != nil {
				return fmt.Errorf("error while sending message to discord: %v", err)
			}
			continue
		}

		if chunk == "" {
			continue
		}
		if _, err := s.ChannelMessageSend(channelID, chunk); err != nil {
			return fmt.Errorf("error while sending message to discord: %v", err)
		}
	}
	return nil
}

// splitMessage splits s into chunks of at most maxLen characters, preferring
// to break on newlines and, failing that, on spaces, so that words and lines
// aren't cut in the middle where possible.
func splitMessage(s string, maxLen int) []string {
	if len(s) <= maxLen {
		return []string{s}
	}

	var chunks []string
	for len(s) > maxLen {
		limit := maxLen

		// try to break on the last newline within the limit
		splitAt := -1
		if idx := lastIndexInRange(s, "\n", limit); idx > 0 {
			splitAt = idx + 1 // include the newline in the current chunk
		} else if idx := lastIndexInRange(s, " ", limit); idx > 0 {
			splitAt = idx + 1 // include the space in the current chunk
		} else {
			splitAt = limit // hard cut, no good break point found
		}

		chunks = append(chunks, s[:splitAt])
		s = s[splitAt:]
	}
	if len(s) > 0 {
		chunks = append(chunks, s)
	}
	return chunks
}

// lastIndexInRange returns the last index of sep within s[:limit], or -1 if
// not found.
func lastIndexInRange(s, sep string, limit int) int {
	if limit > len(s) {
		limit = len(s)
	}
	return strings.LastIndex(s[:limit], sep)
}
