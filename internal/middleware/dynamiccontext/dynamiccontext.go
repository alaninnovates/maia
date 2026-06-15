// Package dynamiccontext injects dynamic context (current date, memory) as
// system-reminder messages into the conversation.
//
// The system prompt is kept fully static for maximum prefix-cache reuse across
// users and sessions.  The current date is always injected on the first turn.
// Per-user memory is also injected when configured.  Both are delivered once
// per conversation as a dedicated <system-reminder> message inserted before
// the first user message (frozen-snapshot pattern).
//
// When a conversation spans midnight, the middleware detects the date change
// and injects a lightweight date-update reminder before the current turn.
//
// This is a Go port of DynamicContextMiddleware.
package dynamiccontext

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
)

// ReminderKey is the additional_kwargs key that marks a message as a
// dynamic-context-reminder (hidden from the model's view in some contexts).
const ReminderKey = "dynamic_context_reminder"

// ReminderDateKey is the additional_kwargs key that stores the injected date
// in a system-reminder message, so we can detect midnight crossings without
// parsing message content.
const ReminderDateKey = "reminder_date"

var dateRe = regexp.MustCompile(`<current_date>([^<]+)</current_date>`)

// MemoryProvider is the interface for loading user-specific memory context.
// For MVP, implementations can load from a file or return empty string.
type MemoryProvider interface {
	// GetMemoryContext returns memory content for the given agent and user.
	// Returns empty string if no memory is available.
	GetMemoryContext(ctx context.Context, agentName, userID string) string
}

// Config controls the dynamic context middleware behaviour.
type Config struct {
	// Enabled turns dynamic context injection on or off.
	Enabled bool `yaml:"enabled" json:"enabled"`

	// MemoryEnabled turns memory injection on or off.
	MemoryEnabled bool `yaml:"memory_enabled" json:"memory_enabled"`

	// AgentName scopes memory lookups per-agent.  Empty = global memory.
	AgentName string `yaml:"agent_name" json:"agent_name"`
}

// DefaultConfig returns a sensible default configuration.
func DefaultConfig() Config {
	return Config{
		Enabled:       true,
		MemoryEnabled: true,
	}
}

// Middleware injects dynamic context (date, memory) into conversations.
type Middleware struct {
	config         Config
	memoryProvider MemoryProvider
}

// New creates a new dynamic context middleware.
func New(cfg Config, memoryProvider MemoryProvider) *Middleware {
	return &Middleware{
		config:         cfg,
		memoryProvider: memoryProvider,
	}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "dynamic_context" }

// BeforeAgent implements hook.BeforeAgent.
// It injects the dynamic context reminder before the agent starts processing.
func (m *Middleware) BeforeAgent(ctx context.Context, s state.State) (*state.StateUpdate, error) {
	if !m.config.Enabled {
		return nil, nil
	}

	msgs := s.Messages
	if len(msgs) == 0 {
		return nil, nil
	}

	currentDate := formatDate(time.Now())
	lastDate := lastInjectedDate(msgs)

	if lastDate == "" {
		// First turn: inject full reminder.
		return m.injectFullReminder(ctx, msgs, currentDate)
	}

	if lastDate == currentDate {
		// Same day: nothing to do.
		return nil, nil
	}

	// Midnight crossed: inject date-update reminder.
	return m.injectDateUpdate(msgs, currentDate)
}

// injectFullReminder injects a system-reminder with date and optional memory
// before the first real user message.
func (m *Middleware) injectFullReminder(ctx context.Context, msgs []message.Message, currentDate string) (*state.StateUpdate, error) {
	firstUserIdx := findFirstUserInjectionTarget(msgs)
	if firstUserIdx < 0 {
		return nil, nil
	}

	dateReminder := buildDateReminder(currentDate)

	var memoryContent string
	if m.config.MemoryEnabled && m.memoryProvider != nil {
		memoryContent = m.memoryProvider.GetMemoryContext(ctx, m.config.AgentName, "")
	}

	slog.Debug("dynamic context: injecting full reminder",
		"has_memory", memoryContent != "",
		"date", currentDate,
	)

	// Build the replacement messages using the ID-swap technique:
	// The reminder takes the original user message's ID (so add_messages
	// replaces it in-place), followed by the memory (if any), then the
	// actual user message with a new ID.
	original := msgs[firstUserIdx]
	stableID := original.ID

	resultMsgs := make([]message.Message, 0, 3)

	// 1. System-reminder message (takes the original ID).
	reminderContent := dateReminder
	if memoryContent != "" {
		reminderContent = dateReminder + "\n" + memoryContent
	}
	reminderMsg := message.Message{
		ID:      stableID,
		Role:    "system",
		Content: []message.ContentBlock{message.TextBlock(reminderContent)},
		AdditionalKV: map[string]any{
			"hide_from_ui":       true,
			ReminderKey:          true,
			ReminderDateKey:      currentDate,
		},
	}
	resultMsgs = append(resultMsgs, reminderMsg)

	// 2. Actual user message (new ID).
	userMsg := original
	userMsg.ID = stableID + "__user"
	// Remove the dynamic_context_reminder flag if it was set.
	delete(userMsg.AdditionalKV, ReminderKey)
	resultMsgs = append(resultMsgs, userMsg)

	return &state.StateUpdate{Messages: resultMsgs}, nil
}

// injectDateUpdate injects a lightweight date-update reminder before the
// last user message when a midnight crossing is detected.
func (m *Middleware) injectDateUpdate(msgs []message.Message, currentDate string) (*state.StateUpdate, error) {
	lastUserIdx := findLastUserInjectionTarget(msgs)
	if lastUserIdx < 0 {
		return nil, nil
	}

	original := msgs[lastUserIdx]
	stableID := original.ID

	dateUpdate := buildDateReminder(currentDate)

	resultMsgs := make([]message.Message, 0, 2)

	// 1. System-reminder message (takes the original ID).
	reminderMsg := message.Message{
		ID:      stableID,
		Role:    "system",
		Content: []message.ContentBlock{message.TextBlock(dateUpdate)},
		AdditionalKV: map[string]any{
			"hide_from_ui":  true,
			ReminderKey:     true,
			ReminderDateKey: currentDate,
		},
	}
	resultMsgs = append(resultMsgs, reminderMsg)

	// 2. Actual user message (new ID).
	userMsg := original
	userMsg.ID = stableID + "__user"
	delete(userMsg.AdditionalKV, ReminderKey)
	resultMsgs = append(resultMsgs, userMsg)

	slog.Info("dynamic context: midnight crossing detected, injected date update", "date", currentDate)

	return &state.StateUpdate{Messages: resultMsgs}, nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// formatDate returns the current date in the standard format.
func formatDate(t time.Time) string {
	return t.Format("2006-01-02, Monday")
}

// buildDateReminder builds the system-reminder XML with the current date.
func buildDateReminder(date string) string {
	return fmt.Sprintf("<system-reminder>\n<current_date>%s</current_date>\n</system-reminder>", date)
}

// lastInjectedDate scans messages in reverse and returns the most recently
// injected date.  It checks the ReminderDateKey in additional_kwargs first,
// then falls back to parsing content.
func lastInjectedDate(msgs []message.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if !isDynamicContextReminder(m) {
			continue
		}
		// Check the authoritative date in additional_kwargs.
		if dateVal, ok := m.AdditionalKV[ReminderDateKey]; ok {
			if dateStr, ok := dateVal.(string); ok && dateStr != "" {
				return dateStr
			}
		}
		// Backward-compat: parse content for the date.
		if m.Role == "system" {
			if date := extractDate(m.Text()); date != "" {
				return date
			}
		}
	}
	return ""
}

// extractDate extracts the <current_date> value from content.
func extractDate(content string) string {
	m := dateRe.FindStringSubmatch(content)
	if len(m) >= 2 {
		return m[1]
	}
	return ""
}

// isDynamicContextReminder reports whether the message is a dynamic-context reminder.
func isDynamicContextReminder(m message.Message) bool {
	v, ok := m.GetAdditional(ReminderKey, false).(bool)
	return ok && v
}

// findFirstUserInjectionTarget returns the index of the first user message
// that is a valid injection target (not a reminder, not a summary, etc.).
func findFirstUserInjectionTarget(msgs []message.Message) int {
	for i, m := range msgs {
		if m.Role != "user" {
			continue
		}
		if isDynamicContextReminder(m) {
			continue
		}
		// Skip summary messages from summarization middleware.
		if v, ok := m.GetAdditional("lc_source", nil).(string); ok && v == "summarization" {
			continue
		}
		// Skip messages produced by prior injection (ID ends with __user).
		if strings.HasSuffix(m.ID, "__user") {
			continue
		}
		return i
	}
	return -1
}

// findLastUserInjectionTarget returns the index of the last user message
// that is a valid injection target.
func findLastUserInjectionTarget(msgs []message.Message) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role != "user" {
			continue
		}
		if isDynamicContextReminder(m) {
			continue
		}
		if v, ok := m.GetAdditional("lc_source", nil).(string); ok && v == "summarization" {
			continue
		}
		if strings.HasSuffix(m.ID, "__user") {
			continue
		}
		return i
	}
	return -1
}

// Ensure Middleware implements the hook interfaces at compile time.
var (
	_ hook.Hook        = (*Middleware)(nil)
	_ hook.BeforeAgent = (*Middleware)(nil)
)
