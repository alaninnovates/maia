// Package toolbudget implements a middleware that enforces per-result
// budgets on tool outputs.  Oversized tool results are truncated to
// prevent context window overflow.
//
// This is a simplified Go port of ToolOutputBudgetMiddleware.
// The Python version also externalizes large outputs to disk and provides
// file references; this version uses inline head+tail truncation only.
package toolbudget

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
)

// Config controls tool output budget behaviour.
type Config struct {
	Enabled     bool
	MaxChars    int // Maximum characters per tool result (0 = unlimited)
	HeadChars   int // Characters to keep from the start
	TailChars   int // Characters to keep from the end
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		Enabled:   true,
		MaxChars:  30000, // ~7.5k tokens at 4 chars/token
		HeadChars: 15000,
		TailChars: 5000,
	}
}

// Middleware enforces per-result budgets on tool outputs.
type Middleware struct {
	cfg Config
}

// New creates a new tool output budget middleware.
func New(cfg Config) *Middleware {
	return &Middleware{cfg: cfg}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "tool_output_budget" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// WrapToolCall wraps tool execution to truncate oversized outputs.
func (m *Middleware) WrapToolCall(ctx context.Context, s state.State, call message.ToolUseBlock, next hook.ToolFunc) (message.Message, error) {
	result, err := next(ctx, s, call)
	if err != nil {
		return result, err
	}

	if !m.cfg.Enabled || m.cfg.MaxChars <= 0 {
		return result, nil
	}

	text := result.Text()
	if len(text) <= m.cfg.MaxChars {
		return result, nil
	}

	// Truncate.
	truncated := m.truncate(text, call.Name)
	slog.Info("tool output budget: truncated",
		"tool", call.Name, "original", len(text), "truncated", len(truncated))

	// Return a new message with truncated content.
	return message.NewToolMessage(result.ToolCallID, truncated, false), nil
}

// truncate performs head+tail truncation on oversized tool output.
func (m *Middleware) truncate(content, toolName string) string {
	total := len(content)
	headEnd := snapToLineBoundary(content, min(m.cfg.HeadChars, total))
	tailStart := max(headEnd, total-m.cfg.TailChars)
	tailStart = snapToLineBoundary(content, tailStart)

	head := content[:headEnd]
	tail := content[tailStart:]
	omitted := total - len(head) - len(tail)

	marker := fmt.Sprintf("\n\n[... %d chars omitted from %s output. Consider narrowing the query or using more specific parameters.]\n\n", omitted, toolName)

	var sb strings.Builder
	sb.WriteString(head)
	sb.WriteString(marker)
	sb.WriteString(tail)
	return sb.String()
}

// snapToLineBoundary snaps a position to the nearest preceding newline+1.
func snapToLineBoundary(text string, pos int) int {
	if pos <= 0 || pos >= len(text) {
		return pos
	}
	half := pos / 2
	nl := strings.LastIndex(text[half:pos], "\n")
	if nl >= 0 {
		return half + nl + 1
	}
	return pos
}

// Compile-time interface checks.
var (
	_ hook.WrapToolCall = (*Middleware)(nil)
	_ hook.Hook         = (*Middleware)(nil)
	_ hook.HookEnabled  = (*Middleware)(nil)
)
