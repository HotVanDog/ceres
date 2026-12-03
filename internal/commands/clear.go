package commands

import (
	"log/slog"
	"time"

	"github.com/alex0esc/ceres/internal/agent"
	"github.com/alex0esc/ceres/internal/task"
	"github.com/alex0esc/ceres/pkg/command"
	"github.com/alex0esc/ceres/pkg/handles"
)

func NewClearCommand() command.Command {
	return command.Command{
		Name:        "clear",
		Description: "Clear the chat history of the selected agent.",
		Handler:     handleClear,
	}
}

func handleClear(agnt handles.AgentHandle, args []string) string {
	if len(args) > 0 {
		return command.NoArgs("clear")
	}

	tsk := task.TaskClear(time.Minute)
	results := agnt.(*agent.Agent).SubmitTasks([]task.Task{tsk})
	go func() {
		res := <-results[0]
		if res.Err != nil {
			slog.Error("error after submitting clear", "agent", agnt.Name(), "error", res.Err)
		}
	}()
	return "*Clear task has been submitted to the agents queue.*"
}
