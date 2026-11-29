package app

import (
	"github.com/alex0esc/ceres/internal/agent"
	"github.com/alex0esc/ceres/internal/inference"
	"github.com/alex0esc/ceres/pkg/handles"
	"github.com/robfig/cron/v3"
)

var endpoints map[string]inference.Endpoint
var agents map[string]*agent.Agent
var cronLib *cron.Cron

func GetHandleMap() map[string]handles.AgentHandle {
	agentHandles := map[string]handles.AgentHandle{}

	for name, agent := range agents {
		agentHandles[name] = agent
	}

	return agentHandles
}
