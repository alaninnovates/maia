// Package safetyfinish suppresses tool execution when the model provider
// safety-terminated the response.
//
// Some providers (OpenAI finish_reason="content_filter", Anthropic
// stop_reason="refusal", Gemini finish_reason="SAFETY") can stop generation
// mid-stream while still returning partially-formed tool_calls. The agent
// would then try to execute truncated tool arguments, which may be unsafe.
//
// This middleware implements AfterModel and checks the model response for
// safety-related finish reasons. When detected AND the assistant message
// contains tool calls, it strips the tool calls and appends an explanation,
// preventing unsafe execution.
package safetyfinish

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
)

// safetyFinishReasons lists finish reasons that indicate safety termination.
var safetyFinishReasons = map[string]bool{
	"content_filter": true,
	"SAFETY":         true,
	"refusal":        true,
}

// userFacingMessage is appended when tool calls are suppressed.
const userFacingMessage = "The model provider stopped this response with a safety-related signal (finish_reason=%q). Any tool calls produced in this turn were suppressed because their arguments may be truncated and unsafe to execute. Please rephrase the request or ask for a narrower output."

// Config controls safety finish reason handling behaviour.
type Config struct {
	Enabled         bool
	FinishReasons   []string // Extra finish reasons to treat as safety terminations
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{Enabled: true}
}

// Middleware suppresses tool execution when the model provider safety-terminated.
type Middleware struct {
	cfg           Config
	safetyReasons map[string]bool
}

// New creates a new safety finish reason middleware.
func New(cfg Config) *Middleware {
	reasons := make(map[string]bool, len(safetyFinishReasons)+len(cfg.FinishReasons))
	for k, v := range safetyFinishReasons {
		reasons[k] = v
	}
	for _, r := range cfg.FinishReasons {
		reasons[r] = true
	}
	return &Middleware{cfg: cfg, safetyReasons: reasons}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "safety_finish_reason" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// AfterModel checks the assistant message for safety finish reasons.
// If the model was safety-terminated and the message contains tool calls,
// it strips the tool calls and appends an explanation.
func (m *Middleware) AfterModel(ctx context.Context, s state.State, response message.Message) (*state.StateUpdate, error) {
	if !m.cfg.Enabled {
		return nil, nil
	}

	// Only intervene when there are tool calls to suppress.
	if !response.HasToolCalls() {
		return nil, nil
	}

	// Check for safety finish reason.
	finishReason, _ := response.GetAdditional("finish_reason", "").(string)
	if finishReason == "" {
		return nil, nil
	}

	if !m.safetyReasons[finishReason] {
		return nil, nil
	}

	// Build the suppressed message.
	suppressedNames := make([]string, 0)
	for _, tc := range response.ToolCalls() {
		suppressedNames = append(suppressedNames, tc.Name)
	}

	explanation := fmt.Sprintf(userFacingMessage, finishReason)
	newText := response.Text() + "\n\n" + explanation

	// Build a replacement message with only text content (no tool calls).
	replacement := message.NewAssistantTextMessage(newText)
	replacement.ID = response.ID // Preserve the ID so it patches the original.
	replacement.AdditionalKV = make(map[string]any, len(response.AdditionalKV)+1)
	for k, v := range response.AdditionalKV {
		replacement.AdditionalKV[k] = v
	}
	replacement.AdditionalKV["safety_termination"] = map[string]any{
		"reason_field":               "finish_reason",
		"reason_value":               finishReason,
		"suppressed_tool_call_count": len(suppressedNames),
		"suppressed_tool_call_names": suppressedNames,
	}

	slog.Warn("provider safety termination detected — suppressed tool calls",
		"finish_reason", finishReason,
		"suppressed_count", len(suppressedNames),
		"suppressed_names", suppressedNames,
	)

	return &state.StateUpdate{
		Messages: []message.Message{replacement},
	}, nil
}

// Compile-time interface checks.
var (
	_ hook.AfterModel = (*Middleware)(nil)
	_ hook.Hook       = (*Middleware)(nil)
	_ hook.HookEnabled = (*Middleware)(nil)
)
