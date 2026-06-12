// Package model defines the Provider interface for LLM backends and the
// request/response types that cross the provider boundary.
//
// The Provider interface is intentionally minimal — two methods (Invoke and
// Stream) — so that new backends (OpenAI, Anthropic, local) can be
// added by implementing a single struct.  All provider-specific HTTP/JSON
// mapping lives in sub-packages (e.g. model/openai).
package model

import (
	"context"

	"github.com/alaninnovates/maia/internal/message"
)

// Request is the input to a model invocation.
type Request struct {
	// Messages is the conversation history to send to the model.
	Messages []message.Message `json:"messages"`

	// Model overrides the provider's default model name (optional).
	Model string `json:"model,omitempty"`

	// System is an optional system prompt prepended to messages.
	System string `json:"system,omitempty"`

	// Tools is the list of tools the model may call.
	Tools []ToolDef `json:"tools,omitempty"`

	// Temperature controls randomness. 0 = deterministic. Nil = provider default.
	Temperature *float64 `json:"temperature,omitempty"`

	// MaxTokens limits the response length. 0 = provider default.
	MaxTokens int `json:"max_tokens,omitempty"`

	// StopSequences are sequences that cause the model to stop generating.
	StopSequences []string `json:"stop,omitempty"`

	// Metadata carries provider-specific options (e.g. thinking mode, tracing).
	Metadata map[string]any `json:"metadata,omitempty"`
}

// ToolDef describes a tool that the model can invoke.
type ToolDef struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Parameters is a JSON Schema object describing the tool's input.
	Parameters any `json:"parameters,omitempty"`
}

// Response is the output of a model invocation.
type Response struct {
	// Message is the assistant message produced by the model.
	Message message.Message `json:"message"`

	// Usage reports token counts for the invocation.
	Usage Usage `json:"usage"`

	// FinishReason is the provider's stop reason (e.g. "stop", "tool_calls").
	FinishReason string `json:"finish_reason,omitempty"`
}

// Usage reports token consumption.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// StreamEvent represents one chunk of a streaming response.
type StreamEvent struct {
	// Type distinguishes content, tool-call, and done events.
	Type StreamEventType `json:"type"`

	// Delta is the partial content for content events.
	Delta string `json:"delta,omitempty"`

	// ToolCall is a partial or complete tool call for tool_use events.
	ToolCall *message.ToolUseBlock `json:"tool_call,omitempty"`

	// Usage is populated on the final (done) event.
	Usage *Usage `json:"usage,omitempty"`

	// FinishReason is populated on the final (done) event.
	FinishReason string `json:"finish_reason,omitempty"`

	// Err is set when the stream encounters an error.
	Err error `json:"-"`
}

// StreamEventType enumerates the kinds of streaming events.
type StreamEventType string

const (
	StreamEventContent  StreamEventType = "content"
	StreamEventToolUse  StreamEventType = "tool_use"
	StreamEventDone     StreamEventType = "done"
	StreamEventError    StreamEventType = "error"
)

// Provider is the interface that LLM backends implement.
type Provider interface {
	// Invoke sends a request and returns the complete response.
	Invoke(ctx context.Context, req *Request) (*Response, error)

	// Stream sends a request and returns a channel of streaming events.
	// The channel is closed when the response is complete.  The caller must
	// drain the channel to avoid goroutine leaks.
	Stream(ctx context.Context, req *Request) (<-chan StreamEvent, error)
}

// Func is the functional signature for a model call, used by WrapModelCall hooks.
type Func func(ctx context.Context, req *Request) (*Response, error)

// ---------------------------------------------------------------------------
// ReadAll is a helper that drains a stream channel into a single Response.
// This is useful for non-streaming callers that need the full result.
// ---------------------------------------------------------------------------

// ReadAll drains the stream channel and assembles a single Response.
// It returns the assembled response or the first error encountered.
func ReadAll(ch <-chan StreamEvent) (*Response, error) {
	var (
		content   string
		toolCalls []message.ToolUseBlock
		usage     Usage
		finish    string
	)
	for evt := range ch {
		switch evt.Type {
		case StreamEventContent:
			content += evt.Delta
		case StreamEventToolUse:
			if evt.ToolCall != nil {
				toolCalls = append(toolCalls, *evt.ToolCall)
			}
		case StreamEventDone:
			if evt.Usage != nil {
				usage = *evt.Usage
			}
			finish = evt.FinishReason
		case StreamEventError:
			if evt.Err != nil {
				return nil, evt.Err
			}
		}
	}

	// Assemble the final message.
	blocks := make([]message.ContentBlock, 0, 1+len(toolCalls))
	if content != "" {
		blocks = append(blocks, message.TextBlock(content))
	}
	for _, tc := range toolCalls {
		blocks = append(blocks, message.ToolUseContentBlock(tc.ID, tc.Name, tc.Input))
	}

	return &Response{
		Message:      message.NewAssistantMessage(blocks...),
		Usage:        usage,
		FinishReason: finish,
	}, nil
}

// ReadAllDiscard drains the stream channel, discarding all content.
// This is useful for cleanup when the caller doesn't need the result.
func ReadAllDiscard(ch <-chan StreamEvent) {
	for range ch {
	}
}
