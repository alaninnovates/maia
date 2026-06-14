// Package guardrails implements a content safety middleware that inspects
// model responses for blocked patterns and either strips or rejects them.
//
// It checks assistant messages for configured blocked words/patterns and
// can operate in two modes:
//   - warning_only: inject a warning but let the response through
//   - blocking: replace the response with a safety refusal
package guardrails

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// Config controls guardrails behaviour.
type Config struct {
	Enabled bool

	// BlockedWords is a list of case-insensitive words/patterns that trigger the guardrail.
	BlockedWords []string

	// WarningOnly means the guardrail injects a warning but doesn't block the response.
	WarningOnly bool
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		Enabled:      true,
		WarningOnly:  false,
		BlockedWords: []string{},
	}
}

// Middleware inspects model responses for blocked content.
type Middleware struct {
	cfg Config
}

// New creates a new guardrails middleware.
func New(cfg Config) *Middleware {
	return &Middleware{cfg: cfg}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "guardrails" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// WrapModelCall inspects the model response after it returns.
func (m *Middleware) WrapModelCall(ctx context.Context, s state.State, req *model.Request, next model.Func) (*model.Response, error) {
	resp, err := next(ctx, req)
	if err != nil {
		return resp, err
	}

	if len(m.cfg.BlockedWords) == 0 {
		return resp, nil
	}

	text := resp.Message.Text()
	violations := m.findViolations(text)
	if len(violations) == 0 {
		return resp, nil
	}

	slog.Warn("guardrails: content violation detected",
		"violations", strings.Join(violations, ", "),
		"warning_only", m.cfg.WarningOnly,
	)

	if m.cfg.WarningOnly {
		// Inject a warning at the start of the message.
		warning := fmt.Sprintf("[GUARDRAILS WARNING: content may violate safety policy (%s)] ", strings.Join(violations, ", "))
		newText := warning + text
		blocks := []message.ContentBlock{message.TextBlock(newText)}
		// Preserve tool calls if any.
		for _, tc := range resp.Message.ToolCalls() {
			blocks = append(blocks, message.ToolUseContentBlock(tc.ID, tc.Name, tc.Input))
		}
		resp.Message = message.NewAssistantMessage(blocks...)
		return resp, nil
	}

	// Blocking mode: replace the response with a safety refusal.
	refusal := "I'm unable to provide that response as it may violate safety guidelines. Please rephrase your request."
	originalID := resp.Message.ID
	resp.Message = message.NewAssistantMessage(message.TextBlock(refusal))
	resp.Message.ID = originalID // preserve original ID
	return resp, nil
}

// findViolations checks text against blocked words.
func (m *Middleware) findViolations(text string) []string {
	lower := strings.ToLower(text)
	var violations []string
	for _, word := range m.cfg.BlockedWords {
		if strings.Contains(lower, strings.ToLower(word)) {
			violations = append(violations, word)
		}
	}
	return violations
}

// Compile-time interface checks.
var (
	_ hook.WrapModelCall = (*Middleware)(nil)
	_ hook.Hook          = (*Middleware)(nil)
	_ hook.HookEnabled   = (*Middleware)(nil)
)
