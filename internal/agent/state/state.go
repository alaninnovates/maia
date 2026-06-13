// Package state defines the immutable agent state model and the update
// semantics used by the ReAct loop and middleware hooks.
//
// State is a value type — every transition produces a new State, and the
// original is never mutated.  This makes it safe to pass state to hooks
// concurrently and to store checkpoints without defensive copies.
package state

import (
	"github.com/alaninnovates/maia/internal/message"
)

// State is the immutable snapshot of an agent conversation turn.
type State struct {
	// Messages is the conversation history.  Updates follow add_messages
	// semantics (append, patch-by-ID, remove-by-ID) — see message.Merge.
	Messages []message.Message `json:"messages"`

	// Title is an optional thread title (may be set by a hook).
	Title string `json:"title,omitempty"`

	// Artifacts is a list of virtual paths to presented files.
	Artifacts []string `json:"artifacts,omitempty"`

	// Todos is the current todo list for task tracking.  Updated via the
	// write_todos tool; the todo middleware injects reminders when the list
	// leaves the context window.
	Todos []TodoItem `json:"todos,omitempty"`

	// Private holds internal state that should not be sent to the model
	// (e.g. summarisation metadata, dynamic-context reminders).
	Private map[string]any `json:"private,omitempty"`
}

// TodoItem is a single todo list item with content and status.
type TodoItem struct {
	Content string `json:"content"`
	Status  string `json:"status"` // "pending", "in_progress", "completed"
}

// StateUpdate represents a set of changes to apply to a State.  Zero-valued
// fields mean "no change"; this avoids the need for pointer wrappers.
type StateUpdate struct {
	// Messages to merge into the existing conversation (add_messages semantics).
	Messages []message.Message `json:"messages,omitempty"`

	// Title, if non-empty, replaces the existing title.
	Title string `json:"title,omitempty"`

	// Artifacts are appended (not replaced).
	Artifacts []string `json:"artifacts,omitempty"`

	// Todos, if non-nil, replaces the entire todo list.
	Todos []TodoItem `json:"todos,omitempty"`

	// Private entries are merged into the existing map.
	Private map[string]any `json:"private,omitempty"`
}

// Apply returns a new State with the update applied.
// The receiver is not mutated.
func (s State) Apply(u StateUpdate) State {
	next := s

	if len(u.Messages) > 0 {
		next.Messages = message.Merge(s.Messages, u.Messages)
	}

	if u.Title != "" {
		next.Title = u.Title
	}

	if len(u.Artifacts) > 0 {
		next.Artifacts = append(append([]string{}, s.Artifacts...), u.Artifacts...)
	}

	if u.Todos != nil {
		next.Todos = u.Todos
	}

	if len(u.Private) > 0 {
		next.Private = MergePrivate(s.Private, u.Private)
	}

	return next
}

// UserMessages returns only the user-role messages.
func (s State) UserMessages() []message.Message {
	return FilterByRole(s.Messages, "user")
}

// AssistantMessages returns only the assistant-role messages.
func (s State) AssistantMessages() []message.Message {
	return FilterByRole(s.Messages, "assistant")
}

// LastMessage returns the last message in the conversation, or nil if empty.
func (s State) LastMessage() *message.Message {
	if len(s.Messages) == 0 {
		return nil
	}
	return &s.Messages[len(s.Messages)-1]
}

// IsFirstExchange reports whether the conversation has exactly one complete
// user→assistant exchange (1 user + 1 assistant message, possibly preceded
// by a dynamic-context-reminder user message).
func (s State) IsFirstExchange() bool {
	userCount := 0
	hasAssistant := false
	for _, m := range s.Messages {
		if m.Role == "user" {
			// Dynamic-context-reminder messages are synthetic and don't
			// count as a real user turn.
			if IsDynamicContextReminder(m) {
				continue
			}
			userCount++
		}
		if m.Role == "assistant" {
			hasAssistant = true
		}
	}
	return userCount == 1 && hasAssistant
}

// FilterByRole returns messages matching the given role.
func FilterByRole(msgs []message.Message, role string) []message.Message {
	var out []message.Message
	for _, m := range msgs {
		if string(m.Role) == role {
			out = append(out, m)
		}
	}
	return out
}

// IsDynamicContextReminder reports whether the message is a synthetic
// dynamic-context-reminder injected by middleware (not a real user turn).
func IsDynamicContextReminder(m message.Message) bool {
	v, _ := m.GetAdditional("dynamic_context_reminder", nil).(bool)
	return v
}

// MergePrivate merges src into dst.  dst is not mutated; a new map is returned.
func MergePrivate(dst, src map[string]any) map[string]any {
	result := make(map[string]any, len(dst)+len(src))
	for k, v := range dst {
		result[k] = v
	}
	for k, v := range src {
		result[k] = v
	}
	return result
}
