package task

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/alex0esc/ceres/internal/history"
)

// type of task that should be done
type TaskType int

const (
	TaskTypeAsk = iota
	TaskTypeClear
	TaskTypeCompress
	TaskTypeUndo
)

func (t TaskType) String() string {
	switch t {
	case TaskTypeAsk:
		return "ask"
	case TaskTypeClear:
		return "clear"
	case TaskTypeCompress:
		return "compress"
	case TaskTypeUndo:
		return "undo"
	default:
		return fmt.Sprintf("unknown(%d)", int(t))
	}
}

func ParseTaskType(s string) (TaskType, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "ask":
		return TaskTypeAsk, true
	case "clear":
		return TaskTypeClear, true
	case "compress":
		return TaskTypeCompress, true
	case "undo":
		return TaskTypeUndo, true
	default:
		return 0, false
	}
}

type ImageInput struct {
	Base64Image string
	MimeType    string
}

// FileInput describes an artifact that was stored for this prompt. Token is
// the on-disk filename and the id used in download links and file_download.
type FileInput struct {
	Token    string
	Filename string
	Size     int64
}

type Prompt struct {
	Text   string
	Images []ImageInput
	Files  []FileInput
}

// task represents a single queued unit of work
type Task struct {
	ParentCtx context.Context
	Timeout   time.Duration
	Prompts   []Prompt
	Tasktype  TaskType
	ResultCh  chan TaskResult
}

func TaskAskSimple(prompt string, timeout time.Duration) Task {
	return Task{Prompts: []Prompt{{Text: prompt, Images: nil}}, Timeout: timeout, ParentCtx: context.Background(), Tasktype: TaskTypeAsk}
}

func TaskAskSingle(promt Prompt, timeout time.Duration) Task {
	return Task{Prompts: []Prompt{promt}, Timeout: timeout, ParentCtx: context.Background(), Tasktype: TaskTypeAsk}
}

func TaskClearAskMultiple(promts []Prompt, timeout time.Duration) []Task {
	tasks := make([]Task, 0, len(promts)+1)
	tasks = append(tasks, TaskClear(timeout))
	for _, p := range promts {
		tasks = append(tasks, TaskAskSingle(p, timeout))
	}
	return tasks
}

func TaskClear(timeout time.Duration) Task {
	return Task{Timeout: timeout, ParentCtx: context.Background(), Tasktype: TaskTypeClear}
}

func TaskCompression(timeout time.Duration) Task {
	return Task{Timeout: timeout, ParentCtx: context.Background(), Tasktype: TaskTypeCompress}
}

func TaskUndo(timeout time.Duration) Task {
	return Task{Timeout: timeout, ParentCtx: context.Background(), Tasktype: TaskTypeUndo}
}

// result returned by submitTask
type TaskResult struct {
	Interrupted bool
	Response    *history.History
	Err         error
}
