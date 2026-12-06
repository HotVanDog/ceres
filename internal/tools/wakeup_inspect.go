package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/alex0esc/ceres/pkg/handles"
	"github.com/alex0esc/ceres/pkg/tool"
)

// WakeupInspectTool lets an agent inspect the details of a specific wakeup.
type WakeupInspectTool struct{}

// NewWakeupInspectTool constructs a WakeupInspectTool.
func NewWakeupInspectTool() WakeupInspectTool {
	return WakeupInspectTool{}
}

func (WakeupInspectTool) Name() string {
	return "wakeup_inspect"
}

func (WakeupInspectTool) Description() string {
	return "Inspect a specific wakeup by name to see its full details including description, schedule, steps, timeout, and status. " +
		"Use wakeup_list first to see which wakeups exist, then use this tool to examine a specific wakeup in detail. " +
		"Returns all information about the wakeup including the task steps that will run when it fires."
}

func (WakeupInspectTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"name": map[string]any{
				"type":        "string",
				"description": "Name of the wakeup to inspect",
			},
		},
		"required":             []string{"name"},
		"additionalProperties": false,
	}
}

func (WakeupInspectTool) Handler() tool.ToolHandler {
	return func(ctx context.Context, argumentsJSON string, handle handles.AgentHandle) (string, error) {
		_ = ctx

		if handle == nil {
			return "", fmt.Errorf("wakeup_inspect: agent handle is nil")
		}

		var args struct {
			Name string `json:"name"`
		}

		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", fmt.Errorf("wakeup_inspect: invalid arguments: %w", err)
		}

		name := strings.TrimSpace(args.Name)
		if name == "" {
			return "", fmt.Errorf("wakeup_inspect: name is required")
		}

		wakeup, ok := handle.WakeupManager().Get(name)
		if !ok {
			return "", fmt.Errorf("wakeup_inspect: no wakeup named %q", name)
		}

		// Determine if it's internal or external
		internalWakeups := handle.WakeupManager().ListInternalWakeups()
		isInternal := false
		for _, w := range internalWakeups {
			if w.Name() == name {
				isInternal = true
				break
			}
		}

		tasks := wakeup.Tasks()

		type stepInfo struct {
			Type    string   `json:"type"`
			Timeout string   `json:"timeout,omitempty"`
			Prompts []string `json:"prompts,omitempty"`
		}

		steps := make([]stepInfo, 0, len(tasks))
		for _, tsk := range tasks {
			step := stepInfo{Type: tsk.Tasktype.String()}
			if tsk.Timeout > 0 {
				step.Timeout = tsk.Timeout.String()
			}
			if len(tsk.Prompts) > 0 {
				prompts := make([]string, 0, len(tsk.Prompts))
				for _, p := range tsk.Prompts {
					prompts = append(prompts, p.Text)
				}
				step.Prompts = prompts
			}
			steps = append(steps, step)
		}

		// Build the result
		result := struct {
			Name        string     `json:"name"`
			Description string     `json:"description"`
			FireAt      string     `json:"fire_at,omitempty"`
			CronSpec    string     `json:"cron_spec,omitempty"`
			Steps       []stepInfo `json:"steps"`
			Active      bool       `json:"active"`
			CanDelete   bool       `json:"can_delete"`
		}{
			Name:        wakeup.Name(),
			Description: wakeup.Description(),
			CronSpec:    wakeup.CronSpec(),
			Steps:       steps,
			Active:      wakeup.Running(),
			CanDelete:   isInternal,
		}

		if fireAt := wakeup.FireAt(); !fireAt.IsZero() {
			result.FireAt = fireAt.Format(time.RFC3339)
		}

		return marshalResult("wakeup_inspect", result)
	}
}
