// Package subagentlimit implements a middleware that caps the number of
// subagent (delegate_task) invocations per agent run.  Once the limit is
// reached, further delegate_task calls are rejected with an error message
// so the lead agent can continue with a different strategy.
package subagentlimit

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
)

// Config controls subagent limit behaviour.
type Config struct {
	Enabled bool
	// MaxInvocations is the maximum number of delegate_task calls per agent run.
	MaxInvocations int
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		Enabled:        true,
		MaxInvocations: 5,
	}
}

// Middleware caps the number of subagent invocations per run.
type Middleware struct {
	cfg Config
}

// New creates a new subagent limit middleware.
func New(cfg Config) *Middleware {
	return &Middleware{cfg: cfg}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "subagent_limit" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// BeforeAgent resets the per-run counter.
func (m *Middleware) BeforeAgent(ctx context.Context, s state.State) (*state.StateUpdate, error) {
	counter := new(atomic.Int64)
	counter.Store(0)
	update := &state.StateUpdate{
		Private: map[string]any{
			"subagent_count": counter,
		},
	}
	return update, nil
}

// BeforeTool checks the counter before delegate_task and rejects if over limit.
func (m *Middleware) BeforeTool(ctx context.Context, s state.State, call message.ToolUseBlock) error {
	if call.Name != "delegate_task" {
		return nil
	}

	counter, ok := getCounter(s)
	if !ok {
		return nil
	}

	current := counter.Add(1)
	if current > int64(m.cfg.MaxInvocations) {
		return fmt.Errorf("subagent invocation limit reached (%d max). Use a different approach", m.cfg.MaxInvocations)
	}
	return nil
}

// AfterTool is a no-op for this middleware (counter already incremented in BeforeTool).
func (m *Middleware) AfterTool(ctx context.Context, s state.State, result message.Message) (*state.StateUpdate, error) {
	return nil, nil
}

func getCounter(s state.State) (*atomic.Int64, bool) {
	if s.Private == nil {
		return nil, false
	}
	c, ok := s.Private["subagent_count"].(*atomic.Int64)
	return c, ok
}

// Compile-time interface checks.
var (
	_ hook.BeforeAgent = (*Middleware)(nil)
	_ hook.BeforeTool  = (*Middleware)(nil)
	_ hook.AfterTool   = (*Middleware)(nil)
	_ hook.Hook        = (*Middleware)(nil)
	_ hook.HookEnabled = (*Middleware)(nil)
)
