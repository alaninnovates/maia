// Package title implements automatic thread title generation.
//
// After the first complete user→assistant exchange, this middleware generates
// a concise title for the thread.  It first attempts to use an LLM call to
// generate a high-quality title; if that fails, it falls back to truncating
// the user's first message.
//
// This is a Go port of TitleMiddleware, adapted to the hook
// interface system.
package title

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// Config controls the title generation behaviour.
type Config struct {
	// Enabled turns automatic title generation on or off.
	Enabled bool `yaml:"enabled" json:"enabled"`

	// MaxWords is the target maximum number of words for the generated title.
	MaxWords int `yaml:"max_words" json:"max_words"`

	// MaxChars is the hard character limit for the title.
	MaxChars int `yaml:"max_chars" json:"max_chars"`

	// ModelName overrides the model used for title generation.  Empty string
	// means use the same model as the agent.
	ModelName string `yaml:"model_name" json:"model_name"`

	// PromptTemplate is the prompt sent to the LLM for title generation.
	// It may contain {max_words}, {user_msg}, and {assistant_msg} placeholders.
	PromptTemplate string `yaml:"prompt_template" json:"prompt_template"`
}

// DefaultConfig returns a sensible default configuration.
func DefaultConfig() Config {
	return Config{
		Enabled:   true,
		MaxWords:  6,
		MaxChars:  60,
		ModelName: "",
		PromptTemplate: "Generate a concise title (max {max_words} words) for this conversation.\n" +
			"User: {user_msg}\n" +
			"Assistant: {assistant_msg}\n\n" +
			"Return ONLY the title, no quotes, no explanation.",
	}
}

// Middleware generates thread titles after the first exchange.
type Middleware struct {
	config   Config
	provider model.Provider
}

// New creates a new title middleware.
// If provider is nil, the middleware will only use the local fallback.
func New(cfg Config, provider model.Provider) *Middleware {
	return &Middleware{config: cfg, provider: provider}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "title" }

// AfterModel implements hook.AfterModel.
// After each model response, it checks whether a title should be generated.
func (m *Middleware) AfterModel(ctx context.Context, s state.State, _ message.Message) (*state.StateUpdate, error) {
	if !m.shouldGenerateTitle(s) {
		return nil, nil
	}

	title := m.generateTitle(ctx, s)
	if title == "" {
		return nil, nil
	}

	return &state.StateUpdate{Title: title}, nil
}

// shouldGenerateTitle reports whether the conditions for title generation are met:
//  1. Title generation is enabled
//  2. The thread does not already have a title
//  3. There is exactly one complete user→assistant exchange
func (m *Middleware) shouldGenerateTitle(s state.State) bool {
	if !m.config.Enabled {
		return false
	}

	if s.Title != "" {
		return false
	}

	return s.IsFirstExchange()
}

// generateTitle attempts LLM-based title generation and falls back to a
// local truncation of the user's first message on failure.
func (m *Middleware) generateTitle(ctx context.Context, s state.State) string {
	prompt, userMsg := m.buildTitlePrompt(s)

	// Try LLM-based generation if a provider is available.
	if m.provider != nil {
		title, err := m.generateWithLLM(ctx, prompt)
		if err != nil {
			slog.Debug("title middleware: LLM generation failed, using fallback", "error", err)
		} else if title != "" {
			return title
		}
	}

	// Local fallback.
	return m.fallbackTitle(userMsg)
}

// buildTitlePrompt extracts user/assistant messages and builds the title prompt.
// Returns (prompt, userMsg) so callers can use userMsg as fallback.
func (m *Middleware) buildTitlePrompt(s state.State) (string, string) {
	var userMsg, assistantMsg string

	for _, m := range s.Messages {
		if m.Role == "user" && !state.IsDynamicContextReminder(m) {
			userMsg = normalizeContent(m)
			break
		}
	}

	for _, m := range s.Messages {
		if m.Role == "assistant" {
			assistantMsg = stripThinkTags(normalizeContent(m))
			break
		}
	}

	// Truncate long messages for the prompt.
	const maxPromptChars = 500
	if len(userMsg) > maxPromptChars {
		userMsg = userMsg[:maxPromptChars]
	}
	if len(assistantMsg) > maxPromptChars {
		assistantMsg = assistantMsg[:maxPromptChars]
	}

	prompt := strings.ReplaceAll(m.config.PromptTemplate, "{max_words}", fmt.Sprintf("%d", m.config.MaxWords))
	prompt = strings.ReplaceAll(prompt, "{user_msg}", userMsg)
	prompt = strings.ReplaceAll(prompt, "{assistant_msg}", assistantMsg)

	return prompt, userMsg
}

// generateWithLLM calls the model provider to generate a title from the prompt.
func (m *Middleware) generateWithLLM(ctx context.Context, prompt string) (string, error) {
	modelName := m.config.ModelName

	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage(prompt)},
	}
	if modelName != "" {
		req.Model = modelName
	}

	resp, err := m.provider.Invoke(ctx, req)
	if err != nil {
		return "", fmt.Errorf("title LLM invoke: %w", err)
	}

	title := m.parseTitle(resp.Message.Text())
	return title, nil
}

// parseTitle normalizes the model output into a clean title string.
func (m *Middleware) parseTitle(raw string) string {
	title := stripThinkTags(raw)
	title = strings.TrimSpace(title)
	title = strings.Trim(title, `"'`)

	if utf8.RuneCountInString(title) > m.config.MaxChars {
		return string([]rune(title)[:m.config.MaxChars])
	}
	return title
}

// fallbackTitle generates a title by truncating the user's message.
func (m *Middleware) fallbackTitle(userMsg string) string {
	fallbackChars := m.config.MaxChars
	if fallbackChars > 50 {
		fallbackChars = 50
	}

	if utf8.RuneCountInString(userMsg) > fallbackChars {
		runes := []rune(userMsg)
		return strings.TrimSpace(string(runes[:fallbackChars])) + "..."
	}

	if userMsg == "" {
		return "New Conversation"
	}
	return userMsg
}

// normalizeContent extracts the text content from a message, handling both
// simple string content and structured content blocks.
func normalizeContent(m message.Message) string {
	return m.Text()
}

// thinkTagRe matches  forState.godynamicContextReminder blocks emitted by reasoning models.
var thinkTagRe = regexp.MustCompile(`(?is)<think>.*?</think>`)

// stripThinkTags removes  forState.godynamicContextReminder blocks from text.
func stripThinkTags(text string) string {
	return strings.TrimSpace(thinkTagRe.ReplaceAllString(text, ""))
}

// Ensure Middleware implements the hook interfaces at compile time.
var (
	_ hook.Hook       = (*Middleware)(nil)
	_ hook.AfterModel = (*Middleware)(nil)
)
