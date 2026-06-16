// Package tokenusage tracks per-run token consumption and annotates AI
// messages with usage metadata and step attribution.
//
// This middleware implements AfterModel.  After each model response it:
//  1. Logs the token usage at info level.
//  2. Annotates the assistant message with token usage metadata in
//     AdditionalKV (so downstream consumers like the event journal can
//     extract it).
//  3. Records the usage to the Journal (if present in context).
package tokenusage

import (
	"context"
	"log/slog"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/journal"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// Config controls token usage tracking behaviour.
type Config struct {
	Enabled bool
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{Enabled: true}
}

// Middleware tracks per-run token usage and annotates AI messages.
type Middleware struct {
	cfg Config
}

// New creates a new token usage middleware.
func New(cfg Config) *Middleware {
	return &Middleware{cfg: cfg}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "token_usage" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// AfterModel processes token usage after each model response.
func (m *Middleware) AfterModel(ctx context.Context, s state.State, response message.Message) (*state.StateUpdate, error) {
	if !m.cfg.Enabled {
		return nil, nil
	}

	// Extract usage from the response's AdditionalKV.
	usage := extractUsage(response)
	modelName := extractModelName(response)

	if usage.InputTokens == 0 && usage.OutputTokens == 0 {
		return nil, nil
	}

	// Log the usage.
	slog.Info("LLM token usage",
		"input_tokens", usage.InputTokens,
		"output_tokens", usage.OutputTokens,
		"total_tokens", usage.InputTokens+usage.OutputTokens,
		"model", modelName,
	)

	// Record to journal if available.
	if j := journal.FromContext(ctx); j != nil {
		j.RecordLLMUsage(usage, modelName, "lead_agent")
		j.Record(journal.EventTypeLLMResponse, journal.CategoryMessage,
			response.Text(),
			map[string]any{
				"caller":              "lead_agent",
				"model":               modelName,
				"usage_input_tokens":  usage.InputTokens,
				"usage_output_tokens": usage.OutputTokens,
				"message_id":          response.ID,
			},
		)
	}

	// Annotate the assistant message with usage metadata.
	annotated := response.SetAdditional("usage_input_tokens", usage.InputTokens)
	annotated = annotated.SetAdditional("usage_output_tokens", usage.OutputTokens)
	annotated = annotated.SetAdditional("usage_total_tokens", usage.InputTokens+usage.OutputTokens)
	annotated = annotated.SetAdditional("usage_model", modelName)

	return &state.StateUpdate{
		Messages: []message.Message{annotated},
	}, nil
}

// extractUsage extracts token usage from a message's AdditionalKV.
func extractUsage(msg message.Message) model.Usage {
	usage := model.Usage{}
	if msg.AdditionalKV == nil {
		return usage
	}
	if v, ok := msg.AdditionalKV["usage_input_tokens"].(float64); ok {
		usage.InputTokens = int(v)
	}
	if v, ok := msg.AdditionalKV["usage_output_tokens"].(float64); ok {
		usage.OutputTokens = int(v)
	}
	// Also try int (in case set directly).
	if v, ok := msg.AdditionalKV["usage_input_tokens"].(int); ok {
		usage.InputTokens = v
	}
	if v, ok := msg.AdditionalKV["usage_output_tokens"].(int); ok {
		usage.OutputTokens = v
	}
	return usage
}

// extractModelName extracts the model name from a message's AdditionalKV.
func extractModelName(msg message.Message) string {
	if msg.AdditionalKV == nil {
		return ""
	}
	if v, ok := msg.AdditionalKV["model_name"].(string); ok {
		return v
	}
	if v, ok := msg.AdditionalKV["model"].(string); ok {
		return v
	}
	return ""
}

// Compile-time interface checks.
var (
	_ hook.AfterModel  = (*Middleware)(nil)
	_ hook.Hook        = (*Middleware)(nil)
	_ hook.HookEnabled = (*Middleware)(nil)
)
