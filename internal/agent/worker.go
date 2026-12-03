package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/alex0esc/ceres/internal/artifacts"
	"github.com/alex0esc/ceres/internal/history"
	"github.com/alex0esc/ceres/internal/task"
	"github.com/alex0esc/ceres/pkg/handles"
)

func (agent *Agent) worker() {
	for range agent.workCh {
		for {
			agent.mutex.Lock()
			if agent.state == handles.AgentStateStopped {
				agent.mutex.Unlock()
				break
			}
			if len(agent.queue) == 0 {
				agent.state = handles.AgentStateIdle
				agent.mutex.Unlock()
				break
			}
			t := agent.queue[0]
			agent.queue = agent.queue[1:]
			agent.state = handles.AgentStateBusy

			var runCtx context.Context
			var cancel context.CancelFunc
			if t.Timeout > 0 {
				runCtx, cancel = context.WithTimeout(t.ParentCtx, t.Timeout)
			} else {
				runCtx, cancel = context.WithCancel(t.ParentCtx)
			}

			agent.currentTask = t
			agent.mutex.Unlock()

			switch t.Tasktype {
			case task.TaskTypeCompress:
				err := agent.Client.CompressHistory(runCtx)
				t.ResultCh <- task.TaskResult{Response: nil, Err: err}
			case task.TaskTypeClear:
				agent.clearArtifacts()
				agent.Client.ReplaceHistory(history.History{})
				t.ResultCh <- task.TaskResult{Response: nil, Err: nil}
			case task.TaskTypeUndo:
				undone := agent.Client.Snapshot().History
				agent.Client.ReplaceHistory(undone.Undo())
				t.ResultCh <- task.TaskResult{Response: nil, Err: nil}
			case task.TaskTypeAsk:
				var fullResp *history.History = &history.History{}
				for _, promt := range t.Prompts {
					resp, err, interrupted := agent.Client.AskStream(runCtx, promt, agent)
					if interrupted {
						t.ResultCh <- task.TaskResult{Response: fullResp, Err: nil, Interrupted: true}
						goto Done
					}
					if err != nil {
						t.ResultCh <- task.TaskResult{Response: fullResp, Err: err, Interrupted: false}
						goto Done
					}

					fullResp.Append(*resp)
				}
				t.ResultCh <- task.TaskResult{Response: fullResp, Err: nil, Interrupted: false}
			}
		Done:
			cancel()
			agent.currentTask = nil

			// persist the agent's chat history after every finished task
			if err := history.StorageSave(agent.name, agent.Client.Snapshot().History); err != nil {
				slog.Error("failed to persist history", "agent", agent.name, "error", err)
			}
		}
	}
}

// clearArtifacts removes all files of the agent when its chat is completely
// cleared. Compression deliberately leaves them alone: the agent may still
// remember a token from the compressed part of the conversation and expect
// the file to be downloadable.
func (agent *Agent) clearArtifacts() {
	if err := artifacts.DeleteAll(agent.name); err != nil {
		slog.Error("failed to clear artifacts", "agent", agent.name, "error", err)
	}
}

// SubmitTasks enqueues tasks atomically and returns one result channel per task.
func (agent *Agent) SubmitTasks(tasks []task.Task) []<-chan task.TaskResult {
	results := make([]<-chan task.TaskResult, len(tasks))
	if len(tasks) == 0 {
		return results
	}

	prepared := make([]*task.Task, 0, len(tasks))
	agent.mutex.Lock()
	stopped := agent.state == handles.AgentStateStopped
	for i, tsk := range tasks {
		resultCh := make(chan task.TaskResult, 1)
		results[i] = resultCh
		tsk.ResultCh = resultCh

		if inChain(tsk.ParentCtx, agent.name) {
			err := fmt.Errorf("agent cycle detected: agent %q calls itself (directly or indirectly)", agent.name)
			slog.Error("submit tasks: rejecting task", "agent", agent.name, "task_type", tsk.Tasktype.String(), "error", err)
			resultCh <- task.TaskResult{Err: err}
			continue
		}
		if stopped {
			err := errors.New("agent is stopped")
			slog.Error("submit tasks: rejecting task", "agent", agent.name, "task_type", tsk.Tasktype.String(), "error", err)
			resultCh <- task.TaskResult{Err: err}
			continue
		}

		tsk.ParentCtx = withAgent(tsk.ParentCtx, agent.name)
		taskCopy := tsk
		prepared = append(prepared, &taskCopy)
	}
	if len(prepared) > 0 {
		agent.queue = append(agent.queue, prepared...)
	}
	agent.mutex.Unlock()

	if len(prepared) > 0 {
		// wake up the worker; non-blocking, since the worker drains the whole queue once woken
		select {
		case agent.workCh <- struct{}{}:
		default:
		}
	}
	return results
}

type callChainKey struct{}

// withAgent appends the current agent name to the call chain stored in the context.
func withAgent(ctx context.Context, name string) context.Context {
	chain, _ := ctx.Value(callChainKey{}).([]string)
	newChain := append(append([]string{}, chain...), name) // copy, don't mutate!
	return context.WithValue(ctx, callChainKey{}, newChain)
}

// inChain checks whether an agent name is already present in the current call chain.
func inChain(ctx context.Context, name string) bool {
	chain, _ := ctx.Value(callChainKey{}).([]string)
	return slices.Contains(chain, name)
}
