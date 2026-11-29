package tools


import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/alex0esc/ceres/pkg/appconfig"
	"github.com/alex0esc/ceres/pkg/config"
	"github.com/alex0esc/ceres/pkg/handles"
	"github.com/alex0esc/ceres/pkg/tool"
)

// GetTimeTool returns the current time, optionally for a given IANA
// timezone (e.g. "Europe/Berlin", "UTC"). Falls back to a configurable
// default timezone if no timezone is given or if the given timezone is
// invalid.
type GetTimeTool struct {
	defaultLocation *time.Location
	defaultTzName   string
}

// NewGetTimeTool constructs a GetTimeTool, reading the default timezone
// from the tool config once up front. Falls back to UTC if the configured
// value is empty or invalid.
func NewGetTimeTool() GetTimeTool {
	tzName := config.ReadEntry(appconfig.Get(), "timezone", "Local")

	loc, err := time.LoadLocation(tzName)
	if err != nil {
		log.Fatalf("get_time: invalid timezone %q in app config: %v", tzName, err)
	}

	return GetTimeTool{
		defaultLocation: loc,
		defaultTzName:   tzName,
	}
}

func (GetTimeTool) Name() string {
	return "get_time"
}

func (t GetTimeTool) Description() string {
	return fmt.Sprintf(
		"Returns the current date and time. Optionally accepts an IANA timezone name (e.g. 'Europe/Berlin', 'America/New_York', 'UTC'); defaults to %s if omitted. "+
			"ALWAYS use this tool if you do any time dependent task, you cant expect that the returned time you got in you last response is still correct! " +
			"If the user does not explicitly mention a time zone expect you have to work with the default timezone %s.",
		t.defaultTzName, t.defaultTzName,
	)
}

func (GetTimeTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"timezone": map[string]any{
				"type":        []string{"string", "null"},
				"description": "IANA timezone name, e.g. 'Europe/Berlin'. Defaults to the default timezone if omitted.",
			},
		},
		"required":             []string{"timezone"},
		"additionalProperties": false,
	}
}

func (t GetTimeTool) Handler() tool.ToolHandler {
	return func(ctx context.Context, argumentsJSON string, handle handles.AgentHandle) (string, error) {
		var args struct {
			Timezone string `json:"timezone"`
		}
		// argumentsJSON may legitimately be empty ("" or "{}") since
		// "timezone" is optional.
		if argumentsJSON != "" {
			if err := json.Unmarshal([]byte(argumentsJSON), &args); err != nil {
				return "", fmt.Errorf("get_time: invalid arguments: %w", err)
			}
		}

		loc := t.defaultLocation
		tzName := t.defaultTzName
		if args.Timezone != "" && args.Timezone != "null" {
			l, err := time.LoadLocation(args.Timezone)
			if err != nil {
				return "", fmt.Errorf("get_time: unknown timezone %q: %w", args.Timezone, err)
			}
			loc = l
			tzName = args.Timezone
		}

		now := time.Now().In(loc)
		out := struct {
			Timezone  string `json:"timezone"`
			RFC3339   string `json:"rfc3339"`
			Unix      int64  `json:"unix"`
			Formatted string `json:"formatted"`
		}{
			Timezone:  tzName,
			RFC3339:   now.Format(time.RFC3339),
			Unix:      now.Unix(),
			Formatted: now.Format("Monday, 02 January 2006 15:04:05 MST"),
		}

		return marshalResult("get_time", out)
	}
}
