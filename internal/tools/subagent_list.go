package tools

import (
	"context"
	"fmt"

	"github.com/alex0esc/ceres/pkg/handles"
	"github.com/alex0esc/ceres/pkg/tool"
)

// SubagentListTool lets an agent see all available subagents and their status.
type SubagentListTool struct{}

// NewSubagentListTool constructs a SubagentListTool.
func NewSubagentListTool() SubagentListTool {
	return SubagentListTool{}
}

func (SubagentListTool) Name() string {
	return "subagent_list"
}

func (SubagentListTool) Description() string {
	return "List all available subagents (excluding the current agent) with their names, descriptions, and current status. " +
		"Use this before calling subagent_call to see which subagents you can delegate work to."
}

func (SubagentListTool) Parameters() map[string]any {
	return map[string]any{
		"type":                 "object",
		"properties":           map[string]any{},
		"additionalProperties": false,
	}
}

func (t SubagentListTool) Handler() tool.ToolHandler {
	return func(ctx context.Context, argumentsJSON string, handle handles.AgentHandle) (string, error) {
		_ = ctx

		if handle == nil {
			return "", fmt.Errorf("subagent_list: agent handle is nil")
		}

		type entry struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Status      string `json:"status"`
		}

		subagents := getSubagents()
		out := make([]entry, 0, len(subagents))
		for name, agnt := range subagents {
			if agnt == handle {
				continue
			}
			out = append(out, entry{
				Name:        name,
				Description: agnt.Description(),
				Status:      agnt.State().String(),
			})
		}

		return marshalResult("subagent_list", map[string]any{
			"subagents": out,
		})
	}
}
