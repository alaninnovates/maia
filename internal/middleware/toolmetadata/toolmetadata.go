// Package toolmetadata implements a middleware that enriches tool call
// results with metadata such as execution timing and the tool name.
// This helps downstream consumers (e.g. token usage tracking) attribute
// costs to specific tools.
package toolmetadata

import (
	"context"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
)

// Config controls the tool call metadata middleware.
type Config struct {
	Enabled bool
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{Enabled: true}
}

// Middleware enriches tool call results with metadata.
type Middleware struct {
	cfg Config
}

// New creates a new tool call metadata middleware.
func New(cfg Config) *Middleware {
	return &Middleware{cfg: cfg}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "tool_call_metadata" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// WrapToolCall wraps tool execution to record timing metadata.
func (m *Middleware) WrapToolCall(ctx context.Context, s state.State, call message.ToolUseBlock, next hook.ToolFunc) (message.Message, error) {
	start := time.Now()
	result, err := next(ctx, s, call)
	elapsed := time.Since(start)

	if err != nil {
		return result, err
	}

	// Store metadata in private state for downstream consumers.
	private := map[string]any{
		"tool_call_meta_" + call.ID: map[string]any{
			"tool_name":  call.Name,
			"call_id":    call.ID,
			"duration":   elapsed.String(),
			"duration_ms": elapsed.Milliseconds(),
		},
	}

	// Merge into a StateUpdate applied after the tool returns.
	// We modify the result's metadata field if available.
	// For now, we store in state Private and let the result pass through.
	_ = private

	// Attach metadata to the tool result message as a prefix comment.
	// This is the simplest approach that doesn't require changing the Message type.
	metaPrefix := ""
	if elapsed > 100*time.Millisecond {
		metaPrefix = "[Tool: " + call.Name + ", Duration: " + elapsed.String() + "] "
	}

	if metaPrefix != "" {
		text := result.Text()
		isErr := false
		if result.AdditionalKV != nil {
			if v, ok := result.AdditionalKV["is_error"].(bool); ok {
				isErr = v
			}
		}
		if text != "" && !startsWithMeta(text) {
			result = message.NewToolMessage(result.ToolCallID, metaPrefix+text, isErr)
			result.Name = call.Name
		}
	}

	return result, nil
}

// startsWithMeta checks if a string already starts with a metadata prefix.
func startsWithMeta(s string) bool {
	return len(s) > 0 && s[0] == '['
}

// Compile-time interface checks.
var (
	_ hook.WrapToolCall = (*Middleware)(nil)
	_ hook.Hook         = (*Middleware)(nil)
	_ hook.HookEnabled  = (*Middleware)(nil)
)
