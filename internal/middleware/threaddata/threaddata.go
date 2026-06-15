// Package threaddata implements a middleware that attaches per-thread
// metadata to the agent state.  This allows downstream hooks and tools
// to access thread-level information (e.g. title, user preferences,
// custom metadata) without reaching into the store directly.
package threaddata

import (
	"context"
	"fmt"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
)

// Config controls the thread data middleware.
type Config struct {
	Enabled bool
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{Enabled: true}
}

// Middleware attaches per-thread metadata to the agent state.
type Middleware struct {
	cfg Config
}

// New creates a new thread data middleware.
func New(cfg Config) *Middleware {
	return &Middleware{cfg: cfg}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "thread_data" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// BeforeAgent injects thread metadata into the state's Private field.
// The following keys are set:
//   - thread_id: the thread's unique identifier
//   - thread_title: the thread's title (if set)
//   - thread_data: a formatted string with all thread metadata
func (m *Middleware) BeforeAgent(ctx context.Context, s state.State) (*state.StateUpdate, error) {
	threadID, _ := ctx.Value("thread_id").(string)
	if threadID == "" {
		return nil, nil
	}

	private := map[string]any{
		"thread_id": threadID,
	}

	// Include any existing metadata from state.
	var dataParts []string
	dataParts = append(dataParts, fmt.Sprintf("thread_id: %s", threadID))

	if s.Title != "" {
		private["thread_title"] = s.Title
		dataParts = append(dataParts, fmt.Sprintf("title: %s", s.Title))
	}

	// Format thread data as a string for easy injection into prompts.
	threadDataStr := ""
	for _, part := range dataParts {
		threadDataStr += part + "\n"
	}
	private["thread_data"] = threadDataStr

	return &state.StateUpdate{Private: private}, nil
}

// Compile-time interface checks.
var (
	_ hook.BeforeAgent = (*Middleware)(nil)
	_ hook.Hook        = (*Middleware)(nil)
	_ hook.HookEnabled = (*Middleware)(nil)
)
