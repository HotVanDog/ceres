package commands

import (
	"log/slog"
	"time"

	"github.com/alex0esc/ceres/internal/agent"
	"github.com/alex0esc/ceres/internal/task"
	"github.com/alex0esc/ceres/pkg/command"
	"github.com/alex0esc/ceres/pkg/handles"
)

func NewUndoCommand() command.Command {
	return command.Command{
		Name:        "undo",
		Description: "Remove the most recent user prompt and everything after it from the chat history.",
		Handler:     handleUndo,
	}
}

func handleUndo(agnt handles.AgentHandle, args []string) string {
	if len(args) > 0 {
		return command.NoArgs("undo")
	}

	tsk := task.TaskUndo(time.Minute)
	results := agnt.(*agent.Agent).SubmitTasks([]task.Task{tsk})
	go func() {
		res := <-results[0]
		if res.Err != nil {
			slog.Error("error after submitting undo", "agent", agnt.Name(), "error", res.Err)
		}
	}()
	return "*Undo task has been submitted to the agents queue.*"
}
