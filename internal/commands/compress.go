package commands

import (
	"log"
	"time"

	"github.com/alex0esc/ceres/internal/agent"
	"github.com/alex0esc/ceres/internal/task"
	"github.com/alex0esc/ceres/pkg/command"
	"github.com/alex0esc/ceres/pkg/handles"
)

func NewCompressCommand() command.Command {
	return command.Command{
		Name:        "compress",
		Description: "Compress the chat history of the selected agent.",
		Handler:     handleCompress,
	}
}

func handleCompress(agnt handles.AgentHandle, args []string) string {
	if len(args) > 0 {
		return command.NoArgs("compress")
	}

	tsk := task.TaskCompression(30 * time.Minute)
	results := agnt.(*agent.Agent).SubmitTasks([]task.Task{tsk})
	go func() {
		res := <-results[0]
		if res.Err != nil {
			log.Printf("Error while after submitting compress: %v", res.Err)
		}
	}()

	return "*Compress task has been submitted to agent queue.*"
}
