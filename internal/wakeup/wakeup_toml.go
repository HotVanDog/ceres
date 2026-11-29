package wakeup

import (
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/alex0esc/ceres/internal/constants"
	"github.com/alex0esc/ceres/internal/task"
	"github.com/alex0esc/ceres/pkg/config"
)

// userWakeupEntry represents a single entry in the TOML file.
type userWakeupEntry struct {
	AgentName   string     `toml:"agent_name"`
	Name        string     `toml:"name"`
	Description string     `toml:"description"`
	FireAt      time.Time  `toml:"fire_at"`   // Zero value (time.Time{}) if not set
	CronSpec    string     `toml:"cron_spec"` // Empty string ("") if not set
	Steps       [][]string `toml:"steps"`
	Timeout     string     `toml:"timeout"` // e.g. "5s", "2m"
}

// LoadWakeupsFromFile loads the user wakeups from the TOML config file.
// It returns a map indexed by agent name (map[agentName][]*WakeUp).
// Expired one-shot wakeups are automatically skipped and not loaded.
func LoadWakeupsFromFile() (map[string][]*WakeUp, error) {
	cfg, err := config.New(constants.WakeupConfigPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load wakeup config %q: %w", constants.WakeupConfigPath, err)
	}

	// The example entry is an expired one-shot, so it documents the format in
	// the config file but is never executed.
	defaults := []userWakeupEntry{
		{
			AgentName:   "Ceres",
			Name:        "example_wakeup",
			Description: "This is an example wakeup. Edit this file to add your own wakeups. This example is already expired and will be ignored.",
			FireAt:      time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC),
			Steps:       [][]string{{"clear"}, {"ask", "This is an example prompt. Replace it with your own task."}},
			Timeout:     "30s",
		},
	}

	result := make(map[string][]*WakeUp)
	now := time.Now()

	for i, entry := range config.ReadEntry(cfg, "wakeups", defaults) {
		wu, err := parseUserWakeupEntry(entry, now)
		if err != nil {
			return nil, fmt.Errorf("invalid wakeup entry %d (%s): %w", i, entry.Name, err)
		}
		// wu is nil if it is an expired one-shot wakeup.
		if wu == nil {
			continue
		}
		result[entry.AgentName] = append(result[entry.AgentName], wu)
	}
	return result, nil
}

// parseUserWakeupEntry validates a config entry and converts it into a WakeUp object.
func parseUserWakeupEntry(entry userWakeupEntry, now time.Time) (*WakeUp, error) {
	if strings.TrimSpace(entry.AgentName) == "" {
		return nil, fmt.Errorf("missing agent_name")
	}
	if strings.TrimSpace(entry.Name) == "" {
		return nil, fmt.Errorf("missing name")
	}

	hasFireAt := !entry.FireAt.IsZero()
	hasCronSpec := entry.CronSpec != ""

	// Exactly one of these must be set.
	if hasFireAt == hasCronSpec {
		return nil, fmt.Errorf("exactly one of fire_at or cron_spec must be set")
	}

	// IMPORTANT: Expired one-shot wakeups are not loaded at all.
	if hasFireAt && entry.FireAt.Before(now) {
		return nil, nil
	}

	timeout, err := time.ParseDuration(entry.Timeout)
	if err != nil {
		return nil, fmt.Errorf("invalid timeout %q: %w", entry.Timeout, err)
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("timeout must be positive")
	}
	if len(entry.Steps) == 0 {
		return nil, fmt.Errorf("steps must not be empty")
	}

	tasks := make([]task.Task, 0, len(entry.Steps))
	for i, step := range entry.Steps {
		if len(step) == 0 {
			log.Fatalf("invalid wakeup config %q: step %d is empty", entry.Name, i)
		}
		taskType, ok := task.ParseTaskType(step[0])
		if !ok {
			log.Fatalf("invalid wakeup config %q: unknown task type %q in step %d", entry.Name, step[0], i)
		}

		switch taskType {
		case task.TaskTypeAsk:
			if len(step) != 2 || strings.TrimSpace(step[1]) == "" {
				log.Fatalf("invalid wakeup config %q: ask step %d must be [\"ask\", \"prompt\"]", entry.Name, i)
			}
			tasks = append(tasks, task.TaskAskSingle(task.Prompt{Text: step[1]}, timeout))
		case task.TaskTypeClear:
			if len(step) != 1 {
				log.Fatalf("invalid wakeup config %q: clear step %d must be [\"clear\"]", entry.Name, i)
			}
			tasks = append(tasks, task.TaskClear(timeout))
		case task.TaskTypeCompress:
			if len(step) != 1 {
				log.Fatalf("invalid wakeup config %q: compress step %d must be [\"compress\"]", entry.Name, i)
			}
			tasks = append(tasks, task.TaskCompression(timeout))
		case task.TaskTypeUndo:
			if len(step) != 1 {
				log.Fatalf("invalid wakeup config %q: undo step %d must be [\"undo\"]", entry.Name, i)
			}
			tasks = append(tasks, task.TaskUndo(timeout))
		default:
			log.Fatalf("invalid wakeup config %q: unsupported task type %q in step %d", entry.Name, taskType.String(), i)
		}
	}

	// We use the NewWakeUp constructor from the wakeup class.
	// entry.FireAt and entry.CronSpec are passed directly, as their zero values
	// (time.Time{} and "") perfectly match the expectations of NewWakeUp.
	wu := NewWakeUp(entry.Name, entry.Description, entry.FireAt, entry.CronSpec, tasks)
	return wu, nil
}
