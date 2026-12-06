package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/alex0esc/ceres/internal/history"
	"github.com/alex0esc/ceres/internal/task"
	"github.com/alex0esc/ceres/pkg/config"
	"github.com/alex0esc/ceres/pkg/handles"
	"github.com/alex0esc/ceres/pkg/tool"
)

// SubagentCallTool lets an agent delegate tasks to subagents and wait for their responses.
// Multiple tasks can be submitted and run in parallel.
type SubagentCallTool struct{}

// NewSubagentCallTool constructs a SubagentCallTool. The timeout is configured
// per agent and read in the handler.
func NewSubagentCallTool() *SubagentCallTool {
	return &SubagentCallTool{}
}

func (t *SubagentCallTool) Name() string {
	return "subagent_call"
}

func (SubagentCallTool) Description() string {
	return "Delegate tasks to subagents and wait for their responses. " +
		"Submit one or more tasks to run in parallel. Each task specifies which subagent should execute it and the prompt to send. " +
		"Tasks are fully independent - include all necessary context in each prompt, as subagents have no memory of other tasks or conversations. " +
		"A busy subagent queues the task. The timeout per task is configured per agent (tool_settings.subagent.timeout). " +
		"You receive the subagent's final response message - not its intermediate steps or tool calls. " +
		"Use subagent_list first to see available subagents."
}

func (t *SubagentCallTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tasks": map[string]any{
				"type":        "array",
				"description": "List of tasks to delegate. Must contain at least one task. Each task has an 'agent' (subagent name) and a 'prompt' (the task to execute). Tasks run in parallel.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"agent": map[string]any{
							"type":        "string",
							"description": "Name of the subagent to execute this task. Use subagent_list to see available names.",
						},
						"prompt": map[string]any{
							"type":        "string",
							"description": "The complete task description with all necessary context. Must be self-contained.",
						},
					},
					"required":             []string{"agent", "prompt"},
					"additionalProperties": false,
				},
			},
		},
		"required":             []string{"tasks"},
		"additionalProperties": false,
	}
}

type subagentTask struct {
	Agent  string `json:"agent"`
	Prompt string `json:"prompt"`
}

type subagentCallArgs struct {
	Tasks []subagentTask `json:"tasks"`
}

type callResult struct {
	agent    string
	output   string
	err      error
	duration time.Duration
}

func (t *SubagentCallTool) Handler() tool.ToolHandler {
	return func(ctx context.Context, argumentsJSON string, handle handles.AgentHandle) (string, error) {
		if handle == nil {
			return "", fmt.Errorf("subagent_call: agent handle is nil")
		}

		var args subagentCallArgs
		if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
			return "", fmt.Errorf("subagent_call: invalid arguments: %w", err)
		}

		if len(args.Tasks) == 0 {
			return "", fmt.Errorf("subagent_call: 'tasks' must contain at least 1 entry")
		}

		return t.callSubagents(ctx, args.Tasks, handle)
	}
}

// callSubagents submits all tasks in parallel using goroutines, collects results,
// and returns them in the same order as submitted.
func (t *SubagentCallTool) callSubagents(ctx context.Context, tasks []subagentTask, handle handles.AgentHandle) (string, error) {
	results := make([]callResult, len(tasks))
	var wg sync.WaitGroup

	subagents := getSubagents()
	timeout := config.ReadEntry(handle.Config(), "tool_settings.subagent.timeout", time.Hour)

	for i, tsk := range tasks {
		wg.Add(1)
		go func(idx int, item subagentTask) {
			defer wg.Done()
			start := time.Now()
			res := callResult{agent: item.Agent}
			defer func() {
				res.duration = time.Since(start)
				results[idx] = res
			}()

			// Validate: agent must not call itself
			if item.Agent == handle.Name() {
				res.err = fmt.Errorf("agent cannot call itself")
				return
			}

			// Validate: prompt must not be empty
			prompt := strings.TrimSpace(item.Prompt)
			if prompt == "" {
				res.err = fmt.Errorf("prompt must not be empty")
				return
			}

			// Find the subagent
			agnt, ok := subagents[item.Agent]
			if !ok {
				res.err = fmt.Errorf("unknown subagent %q", item.Agent)
				return
			}

			// Build tasks - clear + ask so it starts fresh and only returns the final response
			subTasks := task.TaskClearAskMultiple(
				[]task.Prompt{{Text: prompt}},
				timeout,
			)
			for i := range subTasks {
				subTasks[i].ParentCtx = ctx
			}

			// Submit and wait
			chs := agnt.SubmitTasks(subTasks)
			if len(chs) != 2 {
				res.err = fmt.Errorf("unexpected subagent task batch size: %d", len(chs))
				return
			}

			clearRes := <-chs[0]
			if clearRes.Err != nil {
				slog.Error("subagent_call: error in clear task", "agent", agnt.Name(), "error", clearRes.Err)
				res.err = clearRes.Err
				return
			}

			askRes := <-chs[1]
			if askRes.Err != nil {
				slog.Error("subagent_call: error in ask task", "agent", agnt.Name(), "error", askRes.Err)
				res.err = askRes.Err
				return
			}
			if askRes.Interrupted {
				slog.Error("subagent_call: subagent was interrupted", "agent", agnt.Name())
				res.err = fmt.Errorf("subagent was interrupted")
				return
			}

			// Extract only the final assistant message
			if askRes.Response == nil {
				res.output = "(empty response)"
				return
			}
			filtered := askRes.Response.Filter(history.EntryTypeAssistant)
			if len(filtered.Entries) == 0 {
				res.output = "(empty response)"
				return
			}

			_, last := filtered.LastEntry()
			res.output = last.String()
		}(i, tsk)
	}

	wg.Wait()

	// Format all results
	type resultEntry struct {
		Agent     string  `json:"agent"`
		Status    string  `json:"status"`
		DurationS float64 `json:"duration_s"`
		Output    string  `json:"output,omitempty"`
		Error     string  `json:"error,omitempty"`
	}
	out := make([]resultEntry, 0, len(results))
	for _, r := range results {
		entry := resultEntry{
			Agent:     r.agent,
			DurationS: r.duration.Seconds(),
		}
		if r.err != nil {
			entry.Status = "error"
			entry.Error = r.err.Error()
		} else {
			entry.Status = "ok"
			entry.Output = r.output
		}
		out = append(out, entry)
	}

	return marshalResult("subagent_call", map[string]any{
		"results": out,
	})
}
