// Package syscoal coalesces multiple system messages into a single leading
// one before each model call.
//
// Strict OpenAI-compatible backends (vLLM, SGLang, Qwen) and Anthropic reject
// non-leading system messages with errors like "System message must be at the
// beginning" or "Received multiple non-consecutive system messages".
//
// dynamic context middleware injects system messages as reminders
// (date/metadata) throughout the conversation.  On midnight crossings a second
// system message is injected.  Without coalescing, strict backends reject
// these requests.
//
// This middleware implements WrapModelCall.  It merges the request's system
// prompt field plus all system-role messages in the conversation into a single
// system prompt, preserving the original message list for checkpoint integrity.
package syscoal

import (
	"context"
	"strings"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// Config controls system message coalescing behaviour.
type Config struct {
	Enabled bool
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{Enabled: true}
}

// Middleware coalesces multiple system messages into one before model calls.
type Middleware struct {
	cfg Config
}

// New creates a new system message coalescing middleware.
func New(cfg Config) *Middleware {
	return &Middleware{cfg: cfg}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "system_message_coalescing" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// WrapModelCall merges system messages before the model invocation.
func (m *Middleware) WrapModelCall(ctx context.Context, s state.State, req *model.Request, next model.Func) (*model.Response, error) {
	coalescedReq := coalesceRequest(req)
	return next(ctx, coalescedReq)
}

// coalesceRequest merges the system prompt and all system-role messages in
// the request into a single system prompt.  Non-system messages are preserved
// in order.
func coalesceRequest(req *model.Request) *model.Request {
	// Collect all system messages from the conversation.
	var systemParts []string
	var nonSystem []message.Message

	for _, msg := range req.Messages {
		if msg.Role == "system" {
			systemParts = append(systemParts, msg.Text())
		} else {
			nonSystem = append(nonSystem, msg)
		}
	}

	// No system messages in the conversation — nothing to coalesce.
	if len(systemParts) == 0 {
		return req
	}

	// Build the merged system prompt.
	var mergedSystem string
	if req.System != "" {
		mergedSystem = req.System + "\n\n" + strings.Join(systemParts, "\n\n")
	} else {
		mergedSystem = strings.Join(systemParts, "\n\n")
	}

	// Return a new request with coalesced system prompt and no system messages.
	newReq := *req
	newReq.System = mergedSystem
	newReq.Messages = nonSystem
	return &newReq
}

// Compile-time interface checks.
var (
	_ hook.WrapModelCall = (*Middleware)(nil)
	_ hook.Hook          = (*Middleware)(nil)
	_ hook.HookEnabled   = (*Middleware)(nil)
)
