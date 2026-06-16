// Package tokenbudget enforces per-run token budget limits.
//
// It tracks cumulative token usage (input, output, total) across model calls
// within a single agent run and enforces configurable soft-warning and
// hard-stop thresholds.
//
// Detection strategy:
//   1. After each model response, accumulate usage from the response.
//   2. If the highest fraction (total, input, or output) >= warn_threshold,
//      queue a warning for injection at the next model call.
//   3. If the highest fraction >= hard_stop_threshold, strip tool calls
//      from the assistant message so the agent stops.
//
// Warning injection uses the deferred pattern:
//   - AfterModel queues the warning (does NOT mutate state).
//   - WrapModelCall injects it as a user message at the next model call.
//
// This preserves assistant(tool_calls) → tool_result pairing.
package tokenbudget

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

const (
	budgetWarningMsg = "[TOKEN BUDGET WARNING] You have used %d of your %d %s token budget (%.0f%%). Wrap up your current work and produce a final answer. Avoid starting new tool calls unless absolutely necessary."
	budgetExceededMsg = "[TOKEN BUDGET EXCEEDED] The %s token usage (%d) has exceeded the safety limit (%d). Producing final answer with results collected so far."
)

// tokenUsage tracks cumulative token consumption for a run.
type tokenUsage struct {
	input  int
	output int
	total  int
}

// Config controls token budget behaviour.
type Config struct {
	Enabled         bool
	MaxTokens       int     // Total token budget per run (0 = no budget)
	MaxInputTokens  int     // Input token budget (0 = no separate budget)
	MaxOutputTokens int     // Output token budget (0 = no separate budget)
	WarnThreshold   float64 // Fraction (0-1) at which to warn (default 0.7)
	HardStopThreshold float64 // Fraction (0-1) at which to hard-stop (default 0.9)
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		Enabled:           true,
		MaxTokens:         500000,
		WarnThreshold:     0.7,
		HardStopThreshold: 0.9,
	}
}

// Middleware enforces per-run token budget limits.
type Middleware struct {
	cfg Config

	mu              sync.Mutex
	cumulative      tokenUsage
	pendingWarnings []string
	warned          bool
}

// New creates a new token budget middleware.
func New(cfg Config) *Middleware {
	if cfg.WarnThreshold == 0 {
		cfg.WarnThreshold = 0.7
	}
	if cfg.HardStopThreshold == 0 {
		cfg.HardStopThreshold = 0.9
	}
	return &Middleware{cfg: cfg}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "token_budget" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool {
	return m.cfg.Enabled && (m.cfg.MaxTokens > 0 || m.cfg.MaxInputTokens > 0 || m.cfg.MaxOutputTokens > 0)
}

// BeforeAgent resets per-run tracking at the start of each agent run.
func (m *Middleware) BeforeAgent(ctx context.Context, s state.State) (*state.StateUpdate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cumulative = tokenUsage{}
	m.pendingWarnings = nil
	m.warned = false
	return nil, nil
}

// AfterModel checks token usage after each model response and may queue
// a warning or hard-stop.
func (m *Middleware) AfterModel(ctx context.Context, s state.State, response message.Message) (*state.StateUpdate, error) {
	if !m.cfg.Enabled {
		return nil, nil
	}

	// Extract usage from the response's additional_kwargs.
	// The model response carries usage in its AdditionalKV.
	usage := extractUsage(response)

	m.mu.Lock()
	defer m.mu.Unlock()

	m.cumulative.input += usage.InputTokens
	m.cumulative.output += usage.OutputTokens
	m.cumulative.total += usage.InputTokens + usage.OutputTokens

	if m.cumulative.total <= 0 {
		return nil, nil
	}

	// Compute the highest fraction across configured budgets.
	type fraction struct {
		reason string
		used   int
		budget int
		frac   float64
	}

	var fractions []fraction
	if m.cfg.MaxTokens > 0 {
		fractions = append(fractions, fraction{
			reason: "total", used: m.cumulative.total, budget: m.cfg.MaxTokens,
			frac: float64(m.cumulative.total) / float64(m.cfg.MaxTokens),
		})
	}
	if m.cfg.MaxInputTokens > 0 {
		fractions = append(fractions, fraction{
			reason: "input", used: m.cumulative.input, budget: m.cfg.MaxInputTokens,
			frac: float64(m.cumulative.input) / float64(m.cfg.MaxInputTokens),
		})
	}
	if m.cfg.MaxOutputTokens > 0 {
		fractions = append(fractions, fraction{
			reason: "output", used: m.cumulative.output, budget: m.cfg.MaxOutputTokens,
			frac: float64(m.cumulative.output) / float64(m.cfg.MaxOutputTokens),
		})
	}

	if len(fractions) == 0 {
		return nil, nil
	}

	// Find the highest fraction.
	highest := fractions[0]
	for _, f := range fractions[1:] {
		if f.frac > highest.frac {
			highest = f
		}
	}

	// Hard stop: strip tool calls.
	if highest.frac >= m.cfg.HardStopThreshold {
		slog.Warn("token budget hard stop triggered",
			"reason", highest.reason,
			"used", highest.used,
			"budget", highest.budget,
		)
		stopText := fmt.Sprintf(budgetExceededMsg, highest.reason, highest.used, highest.budget)
		return m.buildHardStopUpdate(response, stopText), nil
	}

	// Soft warning: queue for injection at next model call.
	if highest.frac >= m.cfg.WarnThreshold && !m.warned {
		m.warned = true
		percent := highest.frac * 100
		warnText := fmt.Sprintf(budgetWarningMsg, highest.used, highest.budget, highest.reason, percent)
		slog.Info("token budget warning",
			"reason", highest.reason,
			"used", highest.used,
			"budget", highest.budget,
			"percent", fmt.Sprintf("%.1f%%", percent),
		)
		m.pendingWarnings = append(m.pendingWarnings, warnText)
	}

	return nil, nil
}

// WrapModelCall injects any pending budget warnings as user messages.
func (m *Middleware) WrapModelCall(ctx context.Context, s state.State, req *model.Request, next model.Func) (*model.Response, error) {
	m.mu.Lock()
	warnings := m.pendingWarnings
	m.pendingWarnings = nil
	m.mu.Unlock()

	if len(warnings) == 0 {
		return next(ctx, req)
	}

	// Inject warnings as a user message at the end of the conversation.
	mergedText := ""
	for i, w := range warnings {
		if i > 0 {
			mergedText += "\n\n"
		}
		mergedText += w
	}
	warningMsg := message.NewUserMessage(mergedText)
	warningMsg = warningMsg.SetAdditional("budget_warning", true)

	newReq := *req
	newReq.Messages = append(append([]message.Message{}, req.Messages...), warningMsg)
	return next(ctx, &newReq)
}

// buildHardStopUpdate creates a state update that strips tool calls from the
// assistant message and appends a budget-exceeded notice.
func (m *Middleware) buildHardStopUpdate(msg message.Message, stopText string) *state.StateUpdate {
	// Build a new assistant message with only text content (no tool calls).
	newText := msg.Text()
	if newText != "" {
		newText += "\n\n"
	}
	newText += stopText

	replacement := message.NewAssistantTextMessage(newText)
	replacement.ID = msg.ID // Preserve the ID so it patches the original.
	replacement.AdditionalKV = make(map[string]any, len(msg.AdditionalKV))
	for k, v := range msg.AdditionalKV {
		replacement.AdditionalKV[k] = v
	}
	replacement.AdditionalKV["token_budget_exceeded"] = true

	return &state.StateUpdate{
		Messages: []message.Message{replacement},
	}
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
	return usage
}

// Compile-time interface checks.
var (
	_ hook.BeforeAgent   = (*Middleware)(nil)
	_ hook.AfterModel    = (*Middleware)(nil)
	_ hook.WrapModelCall = (*Middleware)(nil)
	_ hook.Hook          = (*Middleware)(nil)
	_ hook.HookEnabled   = (*Middleware)(nil)
)
