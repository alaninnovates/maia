// Package clarification intercepts the ask_clarification tool call and
// presents the question to the user instead of executing it.
//
// When the model calls the ask_clarification tool, this middleware:
//  1. Intercepts the tool call before execution (via WrapToolCall).
//  2. Extracts the clarification question and metadata.
//  3. Formats a user-friendly message.
//  4. Returns a tool result with the formatted question, stopping further
//     tool execution so the agent can present the question to the user.
package clarification

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

const toolName = "ask_clarification"

// Config controls clarification middleware behaviour.
type Config struct {
	Enabled bool
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{Enabled: true}
}

// Middleware intercepts clarification tool calls and presents questions to users.
type Middleware struct {
	cfg Config
}

// New creates a new clarification middleware.
func New(cfg Config) *Middleware {
	return &Middleware{cfg: cfg}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "clarification" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// WrapToolCall intercepts ask_clarification tool calls and formats them.
func (m *Middleware) WrapToolCall(ctx context.Context, s state.State, call message.ToolUseBlock, next hook.ToolFunc) (message.Message, error) {
	if call.Name != toolName {
		return next(ctx, s, call)
	}

	// Extract clarification arguments.
	args, ok := call.Input.(map[string]any)
	if !ok {
		result := message.NewToolMessage(call.ID, "Error: invalid clarification arguments", true)
	result.Name = call.Name
	return result, nil
	}

	question, _ := args["question"].(string)
	clarificationType, _ := args["clarification_type"].(string)
	contextStr, _ := args["context"].(string)

	if question == "" {
		result := message.NewToolMessage(call.ID, "Error: 'question' is required for clarification", true)
	result.Name = call.Name
	return result, nil
	}

	// Format the clarification message.
	formatted := formatClarificationMessage(question, clarificationType, contextStr, args)

	slog.Info("intercepted clarification request",
		"tool_call_id", call.ID,
		"question", question,
		"type", clarificationType,
	)

	result := message.NewToolMessage(call.ID, formatted, false)
	result.Name = call.Name
	return result, nil
}

// formatClarificationMessage builds a user-friendly message from the
// clarification arguments.
func formatClarificationMessage(question, clarificationType, contextStr string, args map[string]any) string {
	typeIcons := map[string]string{
		"missing_info":          "❓",
		"ambiguous_requirement": "🤔",
		"approach_choice":       "🔀",
		"risk_confirmation":     "⚠️",
		"suggestion":            "💡",
	}

	icon, ok := typeIcons[clarificationType]
	if !ok {
		icon = "❓"
	}

	parts := []string{}

	if contextStr != "" {
		parts = append(parts, fmt.Sprintf("%s %s", icon, contextStr))
		parts = append(parts, question)
	} else {
		parts = append(parts, fmt.Sprintf("%s %s", icon, question))
	}

	// Add options if present.
	options, _ := args["options"].([]any)
	if len(options) > 0 {
		parts = append(parts, "")
		for i, opt := range options {
			if s, ok := opt.(string); ok {
				parts = append(parts, fmt.Sprintf("  %d. %s", i+1, s))
			}
		}
	}

	result := ""
	for i, p := range parts {
		if i > 0 {
			result += "\n"
		}
		result += p
	}
	return result
}

// AskClarificationToolDef returns the tool definition for the ask_clarification tool.
// This must be included in the model request's tool list so the model can call it.
func AskClarificationToolDef() model.ToolDef {
	return model.ToolDef{
		Name:        toolName,
		Description: "Ask the user a clarifying question when the request is ambiguous or missing information. Use this before taking action on unclear requests.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"question": map[string]any{
					"type":        "string",
					"description": "The clarifying question to ask the user",
				},
				"clarification_type": map[string]any{
					"type":        "string",
					"enum":        []string{"missing_info", "ambiguous_requirement", "approach_choice", "risk_confirmation", "suggestion"},
					"description": "The type of clarification needed",
				},
				"context": map[string]any{
					"type":        "string",
					"description": "Background context for why clarification is needed",
				},
				"options": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Suggested options for the user to choose from (optional)",
				},
			},
			"required": []string{"question"},
		},
	}
}

// Compile-time interface checks.
var (
	_ hook.WrapToolCall = (*Middleware)(nil)
	_ hook.Hook         = (*Middleware)(nil)
	_ hook.HookEnabled  = (*Middleware)(nil)
)
