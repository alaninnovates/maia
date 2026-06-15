// Package summarization implements conversation history summarization.
//
// When the conversation grows beyond a configured threshold (message count,
// token count, or fraction of model context), this middleware summarizes older
// messages and replaces them with a compact summary.  This prevents the context
// window from overflowing while preserving the most important information.
//
// This is a Go port of SummarizationMiddleware, adapted to the hook
// interface system.  Key design choices preserved from the Python version:
//   - Binary search for token-based cutoff
//   - Safe AI/Tool message pair preservation (never split a tool call from its result)
//   - LLM-based summarization with graceful error fallback
package summarization

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// ContextKind specifies the unit used for context size limits.
type ContextKind string

const (
	// ContextFraction specifies a fraction (0.0–1.0) of the model's max input tokens.
	ContextFraction ContextKind = "fraction"
	// ContextTokens specifies an absolute token count.
	ContextTokens ContextKind = "tokens"
	// ContextMessages specifies an absolute message count.
	ContextMessages ContextKind = "messages"
)

// ContextSize is a (kind, value) pair specifying a context size limit.
type ContextSize struct {
	Kind  ContextKind `json:"kind"`
	Value float64      `json:"value"`
}

// Default trigger and keep values.
const (
	DefaultMessagesToKeep      = 20
	DefaultTrimTokenLimit      = 4000
	DefaultFallbackMessageCount = 15
)

// DefaultSummaryPrompt is the prompt template used for summarization.
const DefaultSummaryPrompt = `<role>
Context Extraction Assistant
</role>

<primary_objective>
Your sole objective in this task is to extract the highest quality/most relevant context from the conversation history below.
</primary_objective>

<objective_information>
You're nearing the total number of input tokens you can accept, so you must extract the highest quality/most relevant pieces of information from your conversation history.
This context will then overwrite the conversation history presented below. Because of this, ensure the context you extract is only the most important information to continue working toward your overall goal.
</objective_information>

<instructions>
The conversation history below will be replaced with the context you extract in this step.
You want to ensure that you don't repeat any actions you've already completed, so the context you extract from the conversation history should be focused on the most important information to your overall goal.

You should structure your summary using the following sections:

## SESSION INTENT
What is the user's primary goal or request?

## SUMMARY
Extract and record all of the most important context from the conversation history. Include important choices, conclusions, or strategies determined during this conversation.

## ARTIFACTS
What artifacts, files, or resources were created, modified, or accessed during this conversation?

## NEXT STEPS
What specific tasks remain to be completed to achieve the session intent?

</instructions>

With all of this in mind, please carefully read over the entire conversation history, and extract the most important and relevant context to replace it so that you can free up space in the conversation history.
Respond ONLY with the extracted context. Do not include any additional information, or text before or after the extracted context.

<messages>
Messages to summarize:
{messages}
</messages>`

// TokenCounter estimates the token count for a slice of messages.
type TokenCounter func(msgs []message.Message) int

// Config controls the summarization behaviour.
type Config struct {
	// Trigger specifies when summarization should be activated.
	// Multiple conditions are OR-ed (any match triggers summarization).
	Trigger []ContextSize `json:"trigger,omitempty"`

	// Keep specifies how many messages/tokens to keep after summarization.
	Keep ContextSize `json:"keep"`

	// SummaryPrompt is the prompt template for the summarization LLM call.
	// It may contain a {messages} placeholder.
	SummaryPrompt string `json:"summary_prompt,omitempty"`

	// TrimTokensToSummarize limits how many tokens are sent to the
	// summarization model.  0 means no limit.
	TrimTokensToSummarize int `json:"trim_tokens_to_summarize,omitempty"`

	// MaxInputTokens is the model's maximum input token count.
	// Required when using ContextFraction triggers or keep.
	MaxInputTokens int `json:"max_input_tokens,omitempty"`
}

// DefaultConfig returns a sensible default configuration.
func DefaultConfig() Config {
	return Config{
		Trigger:               nil, // No trigger by default — must be explicitly configured.
		Keep:                  ContextSize{Kind: ContextMessages, Value: float64(DefaultMessagesToKeep)},
		SummaryPrompt:         DefaultSummaryPrompt,
		TrimTokensToSummarize: DefaultTrimTokenLimit,
	}
}

// Middleware summarizes conversation history when token limits are approached.
type Middleware struct {
	config       Config
	provider     model.Provider
	tokenCounter TokenCounter
}

// New creates a new summarization middleware.
func New(cfg Config, provider model.Provider, tokenCounter TokenCounter) *Middleware {
	if tokenCounter == nil {
		tokenCounter = ApproxTokenCounter
	}
	return &Middleware{
		config:       cfg,
		provider:     provider,
		tokenCounter: tokenCounter,
	}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "summarization" }

// BeforeModel implements hook.BeforeModel.
// It checks whether summarization is needed and, if so, summarizes older
// messages and returns modified messages.
func (m *Middleware) BeforeModel(ctx context.Context, s state.State, msgs []message.Message) ([]message.Message, error) {
	totalTokens := m.tokenCounter(msgs)
	if !m.shouldSummarize(msgs, totalTokens) {
		return msgs, nil
	}

	cutoffIndex := m.determineCutoffIndex(msgs)
	if cutoffIndex <= 0 {
		return msgs, nil
	}

	toSummarize, preserved := partitionMessages(msgs, cutoffIndex)

	summary, err := m.createSummary(ctx, toSummarize)
	if err != nil {
		slog.Error("summarization middleware: failed to create summary", "error", err)
		summary = fmt.Sprintf("Error generating summary: %s", err)
	}

	newMsgs := buildNewMessages(summary)
	return append(newMsgs, preserved...), nil
}

// shouldSummarize checks whether any trigger condition is met.
func (m *Middleware) shouldSummarize(msgs []message.Message, totalTokens int) bool {
	for _, condition := range m.config.Trigger {
		switch condition.Kind {
		case ContextMessages:
			if len(msgs) >= int(condition.Value) {
				return true
			}
		case ContextTokens:
			if totalTokens >= int(condition.Value) {
				return true
			}
		case ContextFraction:
			if m.config.MaxInputTokens > 0 {
				threshold := int(float64(m.config.MaxInputTokens) * condition.Value)
				if threshold <= 0 {
					threshold = 1
				}
				if totalTokens >= threshold {
					return true
				}
			}
		}
	}
	return false
}

// determineCutoffIndex chooses the cutoff point respecting the keep config.
func (m *Middleware) determineCutoffIndex(msgs []message.Message) int {
	kind := m.config.Keep.Kind
	switch kind {
	case ContextTokens, ContextFraction:
		if cutoff := m.findTokenBasedCutoff(msgs); cutoff != nil {
			return *cutoff
		}
		return m.findSafeCutoff(msgs, DefaultMessagesToKeep)
	case ContextMessages:
		return m.findSafeCutoff(msgs, int(m.config.Keep.Value))
	default:
		return m.findSafeCutoff(msgs, DefaultMessagesToKeep)
	}
}

// findTokenBasedCutoff uses binary search to find the earliest message index
// that keeps the suffix within the token budget.
func (m *Middleware) findTokenBasedCutoff(msgs []message.Message) *int {
	if len(msgs) == 0 {
		zero := 0
		return &zero
	}

	var targetTokenCount int
	switch m.config.Keep.Kind {
	case ContextFraction:
		if m.config.MaxInputTokens <= 0 {
			return nil
		}
		targetTokenCount = int(float64(m.config.MaxInputTokens) * m.config.Keep.Value)
	case ContextTokens:
		targetTokenCount = int(m.config.Keep.Value)
	default:
		return nil
	}

	if targetTokenCount <= 0 {
		targetTokenCount = 1
	}

	if m.tokenCounter(msgs) <= targetTokenCount {
		zero := 0
		return &zero
	}

	// Binary search.
	left, right := 0, len(msgs)
	cutoffCandidate := len(msgs)
	maxIter := len(msgs)/2 + 1
	for i := 0; i < maxIter; i++ {
		if left >= right {
			break
		}
		mid := (left + right) / 2
		suffixTokens := m.tokenCounter(msgs[mid:])
		if suffixTokens <= targetTokenCount {
			cutoffCandidate = mid
			right = mid
		} else {
			left = mid + 1
		}
	}

	if cutoffCandidate >= len(msgs) {
		cutoffCandidate = left
	}
	if cutoffCandidate >= len(msgs) {
		if len(msgs) == 1 {
			zero := 0
			return &zero
		}
		cutoffCandidate = len(msgs) - 1
	}

	// Advance past any tool messages to avoid splitting AI/Tool pairs.
	result := findSafeCutoffPoint(msgs, cutoffCandidate)
	return &result
}

// findSafeCutoff finds a safe cutoff that preserves at least messagesToKeep
// messages from the end, while respecting AI/Tool message pairs.
func (m *Middleware) findSafeCutoff(msgs []message.Message, messagesToKeep int) int {
	if len(msgs) <= messagesToKeep {
		return 0
	}
	targetCutoff := len(msgs) - messagesToKeep
	return findSafeCutoffPoint(msgs, targetCutoff)
}

// findSafeCutoffPoint advances the cutoff index past consecutive tool messages
// and ensures we don't split an AI message from its tool results.
func findSafeCutoffPoint(msgs []message.Message, cutoffIndex int) int {
	if cutoffIndex >= len(msgs) {
		return cutoffIndex
	}

	// If the message at the cutoff is not a tool message, it's already safe.
	if msgs[cutoffIndex].Role != "tool" {
		return cutoffIndex
	}

	// Collect tool_call_ids from consecutive tool messages at/after cutoff.
	toolCallIDs := make(map[string]bool)
	idx := cutoffIndex
	for idx < len(msgs) && msgs[idx].Role == "tool" {
		if msgs[idx].ToolCallID != "" {
			toolCallIDs[msgs[idx].ToolCallID] = true
		}
		idx++
	}

	// Search backward for an assistant message with matching tool calls.
	for i := cutoffIndex - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role == "assistant" {
			for _, tc := range m.ToolCalls() {
				if toolCallIDs[tc.ID] {
					return i
				}
			}
		}
	}

	// Fallback: no matching assistant found, advance past tool messages.
	return idx
}

// partitionMessages splits messages at the cutoff index.
func partitionMessages(msgs []message.Message, cutoffIndex int) (toSummarize, preserved []message.Message) {
	return msgs[:cutoffIndex], msgs[cutoffIndex:]
}

// buildNewMessages creates the summary injection message.
func buildNewMessages(summary string) []message.Message {
	content := fmt.Sprintf("Here is a summary of the conversation to date:\n\n%s", summary)
	return []message.Message{
		message.NewUserMessage(content).SetAdditional("lc_source", "summarization"),
	}
}

// createSummary generates a summary for the given messages using the LLM.
func (m *Middleware) createSummary(ctx context.Context, msgs []message.Message) (string, error) {
	if len(msgs) == 0 {
		return "No previous conversation history.", nil
	}

	// Trim messages if needed.
	trimmed := m.trimMessagesForSummary(msgs)
	if len(trimmed) == 0 {
		return "Previous conversation was too long to summarize.", nil
	}

	// Format messages as a string for the summarization prompt.
	formatted := formatMessagesForSummary(trimmed)

	prompt := strings.ReplaceAll(m.config.SummaryPrompt, "{messages}", formatted)

	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage(prompt)},
	}

	resp, err := m.provider.Invoke(ctx, req)
	if err != nil {
		return "", fmt.Errorf("summarization LLM invoke: %w", err)
	}

	return strings.TrimSpace(resp.Message.Text()), nil
}

// trimMessagesForSummary trims messages to fit within the summarization token limit.
func (m *Middleware) trimMessagesForSummary(msgs []message.Message) []message.Message {
	if m.config.TrimTokensToSummarize <= 0 {
		return msgs
	}

	// Simple trim: keep the last N messages that fit within the token budget.
	// A more sophisticated approach would use trim_messages-style logic,
	// but for MVP this is sufficient.
	total := m.tokenCounter(msgs)
	if total <= m.config.TrimTokensToSummarize {
		return msgs
	}

	// Walk backward from the end, accumulating messages until budget is met.
	var kept []message.Message
	budget := m.config.TrimTokensToSummarize
	for i := len(msgs) - 1; i >= 0; i-- {
		msgTokens := m.tokenCounter(msgs[i : i+1])
		if budget-msgTokens < 0 {
			break
		}
		budget -= msgTokens
		kept = append([]message.Message{msgs[i]}, kept...)
	}

	if len(kept) == 0 {
		// Fallback: take the last few messages.
		n := DefaultFallbackMessageCount
		if n > len(msgs) {
			n = len(msgs)
		}
		return msgs[len(msgs)-n:]
	}

	return kept
}

// formatMessagesForSummary renders messages as a string for the summarization prompt.
func formatMessagesForSummary(msgs []message.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		role := string(m.Role)
		text := m.Text()
		fmt.Fprintf(&b, "%s: %s\n\n", role, text)
	}
	return b.String()
}

// ApproxTokenCounter provides a rough estimate of token count.
// Uses the heuristic that 1 token ~ 4 characters (or 0.75 words).
// This is a reasonable approximation for English text with GPT-style tokenizers.
func ApproxTokenCounter(msgs []message.Message) int {
	totalChars := 0
	for _, m := range msgs {
		totalChars += utf8.RuneCountInString(m.Text())
	}
	// Rough estimate: 4 chars per token.
	if totalChars == 0 {
		return 0
	}
	return totalChars / 4
}

// Ensure Middleware implements the hook interfaces at compile time.
var (
	_ hook.Hook        = (*Middleware)(nil)
	_ hook.BeforeModel = (*Middleware)(nil)
)
