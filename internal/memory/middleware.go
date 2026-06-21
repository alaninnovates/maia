package memory

import (
	"context"
	"log/slog"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
)

// Middleware is an AfterAgent hook that queues conversations for memory update.
type Middleware struct {
	updater *Updater
	enabled bool
}

// NewMiddleware creates a new memory middleware.
func NewMiddleware(updater *Updater, enabled bool) *Middleware {
	return &Middleware{
		updater: updater,
		enabled: enabled,
	}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "memory" }

// AfterAgent implements hook.AfterAgent.
// It queues the conversation for asynchronous memory update.
func (m *Middleware) AfterAgent(ctx context.Context, s state.State) (*state.StateUpdate, error) {
	if !m.enabled || m.updater == nil {
		return nil, nil
	}

	msgs := s.Messages
	if len(msgs) == 0 {
		return nil, nil
	}

	// Extract thread ID from context (set by gateway).
	threadID, _ := ctx.Value("thread_id").(string)
	userID, _ := ctx.Value("user_id").(string)
	if userID == "" {
		userID = "default"
	}

	// Filter messages.
	filtered := filterMessagesForMemory(msgs)
	if len(filtered) == 0 {
		return nil, nil
	}

	// Detect signals.
	correction := DetectCorrection(msgs)
	reinforcement := !correction && DetectReinforcement(msgs)

	m.updater.Queue(UpdateRequest{
		ThreadID:      threadID,
		UserID:        userID,
		Messages:      filtered,
		Correction:    correction,
		Reinforcement: reinforcement,
	})

	slog.Debug("memory: queued conversation for update",
		"thread_id", threadID,
		"user_id", userID,
		"correction", correction,
		"reinforcement", reinforcement,
	)

	return nil, nil
}

// Compile-time interface checks.
var (
	_ hook.Hook       = (*Middleware)(nil)
	_ hook.AfterAgent = (*Middleware)(nil)
)

// FilterMessagesForMemory exports filterMessagesForMemory for testing.
func FilterMessagesForMemory(msgs []message.Message) []message.Message {
	return filterMessagesForMemory(msgs)
}
