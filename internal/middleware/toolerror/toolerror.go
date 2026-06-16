// Package toolerror implements a middleware that catches tool execution
// panics and errors, converting them into error ToolMessages so the
// agent run can continue instead of aborting.
//
// This is the WrapToolCall counterpart to the agent's built-in error
// handling.  By wrapping at the hook level, tools registered by
// external packages (MCP, community) also get the safety net.
package toolerror

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
)

// Config controls tool error handling behaviour.
type Config struct {
	Enabled      bool
	MaxDetailLen int // Truncate error details longer than this
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		Enabled:      true,
		MaxDetailLen: 500,
	}
}

// Middleware catches tool execution errors and converts them to error ToolMessages.
type Middleware struct {
	cfg Config
}

// New creates a new tool error handling middleware.
func New(cfg Config) *Middleware {
	return &Middleware{cfg: cfg}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "tool_error_handling" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// WrapToolCall wraps tool execution with error recovery.
func (m *Middleware) WrapToolCall(ctx context.Context, s state.State, call message.ToolUseBlock, next hook.ToolFunc) (message.Message, error) {
	// Recover from panics.
	var result message.Message
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("tool execution panicked",
					"tool", call.Name, "id", call.ID, "panic", r)
				err = fmt.Errorf("panic: %v", r)
			}
		}()
		result, err = next(ctx, s, call)
	}()

	if err != nil {
		detail := err.Error()
		if detail == "" {
			detail = fmt.Sprintf("%T", err)
		}
		if len(detail) > m.cfg.MaxDetailLen {
			detail = detail[:m.cfg.MaxDetailLen-3] + "..."
		}
		errContent := fmt.Sprintf("Error: Tool '%s' failed: %s. Continue with available context, or choose an alternative tool.", call.Name, detail)
		result := message.NewToolMessage(call.ID, errContent, true)
	result.Name = call.Name
	return result, nil
	}

	return result, nil
}

// Compile-time interface checks.
var (
	_ hook.WrapToolCall = (*Middleware)(nil)
	_ hook.Hook         = (*Middleware)(nil)
	_ hook.HookEnabled  = (*Middleware)(nil)
)
