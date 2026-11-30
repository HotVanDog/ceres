package history

import (
	"iter"
	"slices"
	"strings"
	"time"
)

type History struct {
	Entries     []Entry `json:"entries"`
	TotalTokens int64   `json:"total_tokens"`
}

func (history *History) Push(entry Entry) {
	if entry.Timestamp <= 0 {
		entry.Timestamp = time.Now().UnixMilli()
	}
	history.Entries = append(history.Entries, entry)
}

func (history *History) Append(other History) {
	history.Entries = append(history.Entries, other.Entries...)
}

func (history *History) All() iter.Seq[Entry] {
	return func(yield func(Entry) bool) {
		for _, entry := range history.Entries {
			if !yield(entry) {
				return
			}
		}
	}
}

func (history *History) String() string {
	var builder strings.Builder
	for _, entry := range history.Entries {
		if builder.Len() > 0 {
			builder.WriteString("\n\n")
		}
		builder.WriteString(entry.String())
	}
	return builder.String()
}

func (history *History) Filter(types ...EntryType) History {
	filtered := History{}

	for _, entry := range history.Entries {
		keep := slices.Contains(types, entry.Type)

		if keep {
			filtered.Push(entry)
		}
	}

	return filtered
}

func (history *History) LastEntry() (bool, Entry) {
	if len(history.Entries) == 0 {
		return false, Entry{}
	}
	return true, history.Entries[len(history.Entries)-1]
}

// Copy returns a deep copy of the history, so it can be read or stored safely
// while the original keeps changing.
func (history *History) Copy() History {
	c := History{TotalTokens: history.TotalTokens}
	if history.Entries != nil {
		c.Entries = make([]Entry, 0, len(history.Entries))
		for _, entry := range history.Entries {
			c.Entries = append(c.Entries, entry.Copy())
		}
	}
	return c
}

// Undo returns a copy of the history with entries removed from the end up to
// and including the most recent real user prompt. If no user prompt exists, an
// empty history is returned.
//
// Some tools (for example view_image and file_attach) append images/files as
// EntryTypeUser entries so the model can see them. These are tool-output
// artifacts, not real user turns. When such an entry is immediately followed by
// an EntryTypeToolCall, undo skips it and continues searching for the real user
// prompt.
func (history *History) Undo() History {
	idx := -1
	for i := len(history.Entries) - 1; i >= 0; i-- {
		if history.Entries[i].Type != EntryTypeUser {
			continue
		}
		// Tool-generated user entries (e.g. view_image/file_attach) can be
		// followed by another tool call in the same turn; skip them.
		if i+1 < len(history.Entries) && history.Entries[i+1].Type == EntryTypeToolCall {
			continue
		}
		idx = i
		break
	}
	if idx < 0 {
		return History{}
	}

	out := History{}
	if idx > 0 {
		out.Entries = make([]Entry, 0, idx)
		for _, entry := range history.Entries[:idx] {
			out.Entries = append(out.Entries, entry.Copy())
		}
	}
	return out
}
