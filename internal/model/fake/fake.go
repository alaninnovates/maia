// Package fake provides a deterministic fake Provider for unit tests.
//
// Fakes are preferred over mocks because they have real behaviour and are
// easier to compose in tests.  FakeProvider can be configured to return
// specific responses or to simulate tool calls.
package fake

import (
	"context"
	"fmt"
	"sync"

	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// Provider is a deterministic fake that returns pre-configured responses.
type Provider struct {
	mu          sync.Mutex
	Responses   []*model.Response
	index       int
	invocations []*model.Request
}

// NewProvider creates a fake that returns the given responses in order.
// If the responses list is exhausted, subsequent calls return an error.
func NewProvider(responses ...*model.Response) *Provider {
	return &Provider{Responses: responses}
}

// SimpleResponse creates a text-only response for the common case.
func SimpleResponse(text string) *model.Response {
	return &model.Response{
		Message:      message.NewAssistantTextMessage(text),
		Usage:        model.Usage{InputTokens: 10, OutputTokens: len(text)},
		FinishReason: "stop",
	}
}

// ToolCallResponse creates a response with a single tool call.
func ToolCallResponse(id, name string, input any) *model.Response {
	return &model.Response{
		Message: message.NewAssistantMessage(
			message.TextBlock("calling "+name),
			message.ToolUseContentBlock(id, name, input),
		),
		FinishReason: "tool_calls",
	}
}

// Invoke implements model.Provider.
func (p *Provider) Invoke(_ context.Context, req *model.Request) (*model.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.invocations = append(p.invocations, req)
	if p.index >= len(p.Responses) {
		return nil, &ErrExhausted{Index: p.index}
	}
	resp := p.Responses[p.index]
	p.index++
	return resp, nil
}

// Stream implements model.Provider.  It emits the response as a single
// content event followed by a done event.
func (p *Provider) Stream(ctx context.Context, req *model.Request) (<-chan model.StreamEvent, error) {
	resp, err := p.Invoke(ctx, req)
	if err != nil {
		return nil, err
	}
	ch := make(chan model.StreamEvent, 2+len(resp.Message.ToolCalls()))
	// Emit content delta.
	if text := resp.Message.Text(); text != "" {
		ch <- model.StreamEvent{Type: model.StreamEventContent, Delta: text}
	}
	// Emit tool call events.
	for _, tc := range resp.Message.ToolCalls() {
		ch <- model.StreamEvent{Type: model.StreamEventToolUse, ToolCall: &message.ToolUseBlock{
			ID: tc.ID, Name: tc.Name, Input: tc.Input,
		}}
	}
	// Emit done event.
	ch <- model.StreamEvent{
		Type:         model.StreamEventDone,
		Usage:        &resp.Usage,
		FinishReason: resp.FinishReason,
	}
	close(ch)
	return ch, nil
}

// Invocations returns a copy of all requests received by Invoke.
func (p *Provider) Invocations() []*model.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]*model.Request, len(p.invocations))
	copy(out, p.invocations)
	return out
}

// Reset resets the call index so responses can be replayed.
func (p *Provider) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.index = 0
	p.invocations = nil
}

// ErrExhausted is returned when the fake has no more configured responses.
type ErrExhausted struct {
	Index int
}

func (e *ErrExhausted) Error() string {
	return fmt.Sprintf("fake provider: responses exhausted at index %d", e.Index)
}
