// Package sandboxaudit implements a middleware that logs sandbox file
// operations for audit purposes.  It wraps tool calls that interact with the
// sandbox (shell, read_file, write_file) and records the operation details
// in structured log entries.
package sandboxaudit

import (
	"context"
	"log/slog"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
)

// Config controls the sandbox audit middleware.
type Config struct {
	Enabled bool `yaml:"enabled"`
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{Enabled: true}
}

// Middleware logs sandbox tool calls for audit.
type Middleware struct {
	cfg Config
}

// New creates a new sandbox audit middleware.
func New(cfg Config) *Middleware {
	return &Middleware{cfg: cfg}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "sandbox_audit" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// WrapToolCall wraps tool execution to log sandbox operations.
func (m *Middleware) WrapToolCall(ctx context.Context, s state.State, call message.ToolUseBlock, next hook.ToolFunc) (message.Message, error) {
	// Only audit sandbox-related tools.
	if !isSandboxTool(call.Name) {
		return next(ctx, s, call)
	}

	// Log before execution.
	slog.Info("sandbox_audit: tool call",
		"tool", call.Name,
		"call_id", call.ID,
		"input_keys", inputKeys(call.Input),
	)

	result, err := next(ctx, s, call)

	// Log after execution.
	if err != nil {
		slog.Warn("sandbox_audit: tool error",
			"tool", call.Name,
			"call_id", call.ID,
			"error", err,
		)
	} else {
		slog.Info("sandbox_audit: tool result",
			"tool", call.Name,
			"call_id", call.ID,
			"result_len", len(result.Text()),
			"is_error", isError(result),
		)
	}

	return result, err
}

// isSandboxTool returns true for tools that interact with the sandbox.
func isSandboxTool(name string) bool {
	switch name {
	case "shell", "read_file", "write_file", "list_files", "present_files":
		return true
	}
	return false
}

// inputKeys returns the keys from a tool call input map.
func inputKeys(input any) []string {
	m, ok := input.(map[string]any)
	if !ok {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// isError checks if a tool result message indicates an error.
func isError(msg message.Message) bool {
	if msg.AdditionalKV != nil {
		if v, ok := msg.AdditionalKV["is_error"].(bool); ok {
			return v
		}
	}
	return false
}

// Compile-time interface checks.
var (
	_ hook.WrapToolCall = (*Middleware)(nil)
	_ hook.Hook         = (*Middleware)(nil)
	_ hook.HookEnabled  = (*Middleware)(nil)
)
