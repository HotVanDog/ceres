package commands

import (
	"github.com/alex0esc/ceres/pkg/command"
	"github.com/alex0esc/ceres/pkg/handles"
)

// NewImageModeCommand controls how images sent to an agent are handled.
// "on" (the default) appends them to the chat history; "off" stores them as
// artifacts so they can be downloaded like any other file. The setting lives
// on the agent and is shared by all platforms talking to it.
func NewImageModeCommand() command.Command {
	return command.Command{
		Name:        "imagemode",
		Description: "Set how images you send are handled (on = chat, off = file).",
		Subcommands: []command.Command{
			{
				Name:        "on",
				Description: "Show images directly in the chat (default).",
				Handler:     setImageMode(true),
			},
			{
				Name:        "off",
				Description: "Attach images as downloadable files.",
				Handler:     setImageMode(false),
			},
		},
	}
}

func setImageMode(on bool) command.CommandHandler {
	return func(agnt handles.AgentHandle, _ []string) string {
		agnt.SetImageMode(on)
		if on {
			return "Image mode is on — images are shown directly in the chat."
		}
		return "Image mode is off — images are attached as files."
	}
}
