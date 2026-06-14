// Package inputsanitization implements a guardrail middleware that escapes
// prompt-injection tags in user input.  Blocked tags (e.g. <system>,
// <instruction>) are HTML-escaped so they render as literal text, and
// genuine user messages are wrapped in boundary markers.
//
// This is the Go port of InputSanitizationMiddleware, using
// the same de-identify-don't-reject strategy.
package inputsanitization

import (
	"context"
	"log/slog"
	"regexp"
	"strings"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

var (
	// Blocked tag names: system-reserved + common injection patterns.
	blockedTagNames = []string{
		// System-reserved
		"system-reminder", "memory", "current_date", "think",
		"analysis", "subagent_system", "skill_system",
		"uploaded_files", "todo_list_system",
		// Common injection
		"system", "instruction", "role", "important",
		"override", "ignore", "prompt",
	}

	blockedTagPattern = buildBlockedTagPattern()

	// Boundary markers (OWASP structured-prompt guidance).
	userInputBegin = "--- BEGIN USER INPUT ---"
	userInputEnd   = "--- END USER INPUT ---"

	neutralizedBegin = "[BEGIN USER INPUT]"
	neutralizedEnd   = "[END USER INPUT]"

	boundaryTokenRe = regexp.MustCompile(
		regexp.QuoteMeta(userInputBegin) + "|" + regexp.QuoteMeta(userInputEnd),
	)
)

func buildBlockedTagPattern() *regexp.Regexp {
	var parts []string
	for _, t := range blockedTagNames {
		parts = append(parts, regexp.QuoteMeta(t))
	}
	pattern := `<\s*/?\s*(?:` + strings.Join(parts, "|") + `)\b[^>]*>?`
	return regexp.MustCompile("(?i)" + pattern)
}

// Config controls input sanitization behaviour.
type Config struct {
	Enabled bool
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{Enabled: true}
}

// Middleware sanitizes user input by escaping injection tags.
type Middleware struct {
	cfg Config
}

// New creates a new input sanitization middleware.
func New(cfg Config) *Middleware {
	return &Middleware{cfg: cfg}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "input_sanitization" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// WrapModelCall sanitizes the last genuine user message before sending to the model.
func (m *Middleware) WrapModelCall(ctx context.Context, s state.State, req *model.Request, next model.Func) (*model.Response, error) {
	if !m.cfg.Enabled {
		return next(ctx, req)
	}

	messages := req.Messages
	modified := false
	newMessages := make([]message.Message, len(messages))
	copy(newMessages, messages)

	// Find the last genuine user message and sanitize it.
	for i := len(newMessages) - 1; i >= 0; i-- {
		msg := newMessages[i]
		if !isGenuineUserMessage(msg) {
			continue
		}

		text := msg.Text()
		if strings.TrimSpace(text) == "" {
			continue
		}

		processed := checkUserContent(text)
		if processed == text {
			continue // No changes needed.
		}

		// Replace the message with sanitized content.
		newMsg := message.NewUserMessage(processed)
		newMsg = newMsg.SetAdditional("hide_from_ui", msg.GetAdditional("hide_from_ui", false))
		newMessages[i] = newMsg
		modified = true

		slog.Debug("input sanitization: sanitized user message",
			"pos", i, "original_len", len(text), "processed_len", len(processed))
		break // Only sanitize the last genuine user message.
	}

	if !modified {
		return next(ctx, req)
	}

	newReq := *req
	newReq.Messages = newMessages
	return next(ctx, &newReq)
}

// isGenuineUserMessage returns true for real user messages, excluding
// system-injected HumanMessages (e.g. loop warnings, dynamic context).
func isGenuineUserMessage(msg message.Message) bool {
	if msg.Role != "user" {
		return false
	}
	if msg.GetAdditional("hide_from_ui", false) == true {
		return false
	}
	if msg.GetAdditional("loop_warning", false) == true {
		return false
	}
	if msg.GetAdditional("dynamic_context_reminder", false) == true {
		return false
	}
	return true
}

// checkUserContent sanitizes user content: escape blocked tags, wrap in markers.
func checkUserContent(text string) string {
	if strings.TrimSpace(text) == "" {
		return text
	}

	// Escape blocked tags.
	text = blockedTagPattern.ReplaceAllStringFunc(text, func(match string) string {
		return strings.ReplaceAll(strings.ReplaceAll(match, "<", "&lt;"), ">", "&gt;")
	})

	// Idempotency: if already wrapped, just neutralize inner boundary tokens.
	if strings.HasPrefix(text, userInputBegin) && strings.HasSuffix(text, userInputEnd) {
		inner := text[len(userInputBegin) : len(text)-len(userInputEnd)]
		neutralizedInner := neutralizeBoundaryTokens(inner)
		if neutralizedInner == inner {
			return text
		}
		return userInputBegin + neutralizedInner + userInputEnd
	}

	// Neutralize boundary tokens in user text.
	text = neutralizeBoundaryTokens(text)

	// Wrap in boundary markers.
	return userInputBegin + "\n" + text + "\n" + userInputEnd
}

func neutralizeBoundaryTokens(text string) string {
	return boundaryTokenRe.ReplaceAllStringFunc(text, func(match string) string {
		if match == userInputBegin {
			return neutralizedBegin
		}
		return neutralizedEnd
	})
}

// Compile-time interface checks.
var (
	_ hook.WrapModelCall = (*Middleware)(nil)
	_ hook.Hook          = (*Middleware)(nil)
	_ hook.HookEnabled   = (*Middleware)(nil)
)
