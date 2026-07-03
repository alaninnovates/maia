// Package anthropic implements the model.Provider interface for the
// Anthropic Messages API.
//
// This provider speaks the Anthropic Messages protocol:
//   - POST /v1/messages for invoke
//   - POST /v1/messages with stream=true for streaming
//
// Key differences from the OpenAI provider:
//   - Auth header: x-api-key instead of Bearer
//   - System prompt is a top-level field (array of content blocks)
//   - Tool calls are content blocks of type "tool_use"
//   - Tool results are content blocks of type "tool_result" inside user messages
//   - Streaming uses SSE event types (message_start, content_block_start,
//     content_block_delta, content_block_stop, message_delta, message_stop)
package anthropic

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// anthropicAPIVersion is the required Anthropic API version header.
const anthropicAPIVersion = "2023-06-01"

// Provider implements model.Provider for the Anthropic Messages API.
type Provider struct {
	client         *http.Client
	baseURL        string
	apiKey         string
	model          string
	defaultHeaders map[string]string
}

// Option configures a Provider.
type Option func(*Provider)

// WithHTTPClient sets a custom HTTP client (useful for testing).
func WithHTTPClient(client *http.Client) Option {
	return func(p *Provider) { p.client = client }
}

// WithDefaultHeaders sets extra HTTP headers sent with every request.
func WithDefaultHeaders(headers map[string]string) Option {
	return func(p *Provider) { p.defaultHeaders = headers }
}

// NewProvider creates a new Anthropic provider.
// baseURL must be a valid URL (e.g. https://api.anthropic.com); if empty,
// all requests will fail with "unsupported protocol scheme".
func NewProvider(baseURL, apiKey, modelName string, opts ...Option) *Provider {
	p := &Provider{
		client:  http.DefaultClient,
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		model:   modelName,
	}
	for _, opt := range opts {
		opt(p)
	}
	if p.baseURL == "" {
		slog.Warn("anthropic provider created with empty base_url — set model.base_url in config.yaml or BASE_URL in .env")
	}
	return p
}

// ---------------------------------------------------------------------------
// Anthropic Messages API types
// ---------------------------------------------------------------------------

// messagesRequest is the Anthropic Messages API request format.
type messagesRequest struct {
	Model       string              `json:"model"`
	MaxTokens   int                 `json:"max_tokens"`
	System      []systemBlock       `json:"system,omitempty"`
	Messages    []messagesMessage   `json:"messages"`
	Tools       []messagesTool      `json:"tools,omitempty"`
	Temperature *float64            `json:"temperature,omitempty"`
	Stream      bool                `json:"stream,omitempty"`
	Metadata    map[string]any      `json:"metadata,omitempty"`
}

type systemBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type messagesMessage struct {
	Role    string              `json:"role"`
	Content json.RawMessage     `json:"content"`
}

type messagesTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
}

// messagesResponse is the Anthropic Messages API response format.
type messagesResponse struct {
	ID           string              `json:"id"`
	Type         string              `json:"type"`
	Role         string              `json:"role"`
	Content      []contentBlock      `json:"content"`
	Model        string              `json:"model"`
	StopReason   string              `json:"stop_reason"`
	Usage        messagesUsage       `json:"usage"`
}

type contentBlock struct {
	Type  string          `json:"type"`
	Text  string          `json:"text,omitempty"`
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
}

type messagesUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// ---------------------------------------------------------------------------
// SSE streaming event types
// ---------------------------------------------------------------------------

type sseEvent struct {
	EventType string          `json:"-"`
	Data      json.RawMessage `json:"-"`
}

type messageStartEvent struct {
	Type    string           `json:"type"`
	Message messagesResponse `json:"message"`
}

type contentBlockStartEvent struct {
	Type         string        `json:"type"`
	Index        int           `json:"index"`
	ContentBlock contentBlock  `json:"content_block"`
}

type contentBlockDeltaEvent struct {
	Type  string       `json:"type"`
	Index int          `json:"index"`
	Delta deltaContent `json:"delta"`
}

type deltaContent struct {
	Type       string          `json:"type"`
	Text       string          `json:"text,omitempty"`
	PartialJSON json.RawMessage `json:"partial_json,omitempty"`
}

type messageDeltaEvent struct {
	Type  string       `json:"type"`
	Delta deltaMessage `json:"delta"`
	Usage deltaUsage   `json:"usage"`
}

type deltaMessage struct {
	StopReason string `json:"stop_reason"`
}

type deltaUsage struct {
	OutputTokens int `json:"output_tokens"`
}

// ---------------------------------------------------------------------------
// Provider implementation
// ---------------------------------------------------------------------------

// Invoke implements model.Provider.
func (p *Provider) Invoke(ctx context.Context, req *model.Request) (*model.Response, error) {
	msgReq := p.buildMessagesRequest(req, false)

	body, err := json.Marshal(msgReq)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	p.setHeaders(httpReq)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		if p.baseURL == "" {
			return nil, fmt.Errorf("http request: model.base_url is empty — set model.base_url in config.yaml or BASE_URL in .env: %w", err)
		}
		return nil, fmt.Errorf("http request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("anthropic api error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var msgResp messagesResponse
	if err := json.NewDecoder(resp.Body).Decode(&msgResp); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	return p.parseResponse(&msgResp)
}

// Stream implements model.Provider.
func (p *Provider) Stream(ctx context.Context, req *model.Request) (<-chan model.StreamEvent, error) {
	msgReq := p.buildMessagesRequest(req, true)

	body, err := json.Marshal(msgReq)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	p.setHeaders(httpReq)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		if p.baseURL == "" {
			return nil, fmt.Errorf("http request: model.base_url is empty — set model.base_url in config.yaml or BASE_URL in .env: %w", err)
		}
		return nil, fmt.Errorf("http request: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("anthropic api error (status %d): %s", resp.StatusCode, string(respBody))
	}

	ch := make(chan model.StreamEvent, 64)
	go p.drainStream(resp.Body, ch)
	return ch, nil
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

func (p *Provider) setHeaders(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-version", anthropicAPIVersion)
	if p.apiKey != "" {
		req.Header.Set("x-api-key", p.apiKey)
	}
	for k, v := range p.defaultHeaders {
		req.Header.Set(k, v)
	}
}

func (p *Provider) buildMessagesRequest(req *model.Request, stream bool) *messagesRequest {
	mr := &messagesRequest{
		Model:     p.model,
		MaxTokens: 4096,
		Stream:    stream,
	}

	if req.MaxTokens > 0 {
		mr.MaxTokens = req.MaxTokens
	}

	// System prompt as top-level system blocks.
	if req.System != "" {
		mr.System = []systemBlock{{Type: "text", Text: req.System}}
	}

	// Convert messages.
	mr.Messages = p.convertMessages(req.Messages)

	// Convert tools.
	if len(req.Tools) > 0 {
		mr.Tools = make([]messagesTool, len(req.Tools))
		for i, td := range req.Tools {
			params, _ := json.Marshal(td.Parameters)
			mr.Tools[i] = messagesTool{
				Name:        td.Name,
				Description: td.Description,
				InputSchema: params,
			}
		}
	}

	if req.Temperature != nil {
		mr.Temperature = req.Temperature
	}

	// Override model name if specified in request.
	if req.Model != "" {
		mr.Model = req.Model
	}

	return mr
}

// convertMessages converts Gaia messages to Anthropic format.
// Anthropic requires alternating user/assistant messages. Tool results
// must be wrapped in user messages with tool_result content blocks.
func (p *Provider) convertMessages(msgs []message.Message) []messagesMessage {
	var result []messagesMessage

	for _, m := range msgs {
		switch m.Role {
		case "system":
			// System messages are handled separately via the top-level
			// system field. Skip them here.
			continue

		case "tool":
			// Tool result messages (role=tool in Gaia) map to user
			// messages with tool_result content blocks in Anthropic.
			content, _ := json.Marshal([]map[string]any{
				{
					"type":        "tool_result",
					"tool_use_id": m.ToolCallID,
					"content":     m.Text(),
				},
			})
			result = append(result, messagesMessage{
				Role:    "user",
				Content: content,
			})

		case "user":
			// Regular user message.
			content, _ := json.Marshal(m.Text())
			result = append(result, messagesMessage{
				Role:    "user",
				Content: content,
			})

		case "assistant":
			// Build content blocks for the assistant message.
			var blocks []map[string]any
			if text := m.Text(); text != "" {
				blocks = append(blocks, map[string]any{
					"type": "text",
					"text": text,
				})
			}
			for _, tc := range m.ToolCalls() {
				blocks = append(blocks, map[string]any{
					"type":  "tool_use",
					"id":    tc.ID,
					"name":  tc.Name,
					"input": tc.Input,
				})
			}

			if len(blocks) == 0 {
				// Anthropic requires at least one content block.
				blocks = append(blocks, map[string]any{
					"type": "text",
					"text": "",
				})
			}

			content, _ := json.Marshal(blocks)
			result = append(result, messagesMessage{
				Role:    "assistant",
				Content: content,
			})
		}
	}

	// Ensure messages start with a user message (Anthropic requirement).
	if len(result) > 0 && result[0].Role != "user" {
		result = append([]messagesMessage{{Role: "user", Content: json.RawMessage(`""`)}}, result...)
	}

	return result
}

func (p *Provider) parseResponse(resp *messagesResponse) (*model.Response, error) {
	var blocks []message.ContentBlock
	var toolCalls []message.ToolUseBlock

	for _, block := range resp.Content {
		switch block.Type {
		case "text":
			if block.Text != "" {
				blocks = append(blocks, message.TextBlock(block.Text))
			}
		case "tool_use":
			var input any
			if len(block.Input) > 0 {
				json.Unmarshal(block.Input, &input)
			}
			if input == nil {
				input = map[string]any{}
			}
			toolCalls = append(toolCalls, message.ToolUseBlock{
				ID:    block.ID,
				Name:  block.Name,
				Input: input,
			})
		}
	}

	// Add tool_use blocks to content.
	for _, tc := range toolCalls {
		blocks = append(blocks, message.ToolUseContentBlock(tc.ID, tc.Name, tc.Input))
	}

	// Map Anthropic stop_reason to OpenAI-compatible finish_reason.
	finishReason := resp.StopReason
	switch finishReason {
	case "end_turn":
		finishReason = "stop"
	case "tool_use":
		finishReason = "tool_calls"
	case "max_tokens":
		finishReason = "length"
	}

	return &model.Response{
		Message:      message.NewAssistantMessage(blocks...),
		Usage:        model.Usage{InputTokens: resp.Usage.InputTokens, OutputTokens: resp.Usage.OutputTokens},
		FinishReason: finishReason,
	}, nil
}

// drainStream reads the SSE stream from Anthropic and converts events to
// model.StreamEvent values.
func (p *Provider) drainStream(body io.ReadCloser, ch chan<- model.StreamEvent) {
	defer close(ch)
	defer body.Close()

	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var (
		inputTokens     int
		outputTokens    int
		toolCallIndex   int
		toolCallBuffers map[int]*toolCallBuffer // index → accumulating buffer
	)
	toolCallBuffers = make(map[int]*toolCallBuffer)

	for scanner.Scan() {
		line := scanner.Text()

		// SSE format: "event: <type>" followed by "data: <json>"
		if strings.HasPrefix(line, "event: ") {
			eventType := strings.TrimPrefix(line, "event: ")
			// Read the next line (data).
			if !scanner.Scan() {
				break
			}
			dataLine := scanner.Text()
			if !strings.HasPrefix(dataLine, "data: ") {
				continue
			}
			data := strings.TrimPrefix(dataLine, "data: ")

			switch eventType {
			case "message_start":
				var evt messageStartEvent
				if err := json.Unmarshal([]byte(data), &evt); err != nil {
					continue
				}
				inputTokens = evt.Message.Usage.InputTokens

			case "content_block_start":
				var evt contentBlockStartEvent
				if err := json.Unmarshal([]byte(data), &evt); err != nil {
					continue
				}
				if evt.ContentBlock.Type == "tool_use" {
					toolCallBuffers[evt.Index] = &toolCallBuffer{
						id:   evt.ContentBlock.ID,
						name: evt.ContentBlock.Name,
					}
					toolCallIndex = evt.Index
					_ = toolCallIndex
				}

			case "content_block_delta":
				var evt contentBlockDeltaEvent
				if err := json.Unmarshal([]byte(data), &evt); err != nil {
					continue
				}
				switch evt.Delta.Type {
				case "text_delta":
					ch <- model.StreamEvent{Type: model.StreamEventContent, Delta: evt.Delta.Text}
				case "input_json_delta":
					// Accumulate partial JSON for tool calls.
					if buf, ok := toolCallBuffers[evt.Index]; ok {
						buf.json += string(evt.Delta.PartialJSON)
					}
				}

			case "content_block_stop":
				// Parse the event to get the index.
				var stopEvt struct {
					Type  string `json:"type"`
					Index int    `json:"index"`
				}
				if err := json.Unmarshal([]byte(data), &stopEvt); err != nil {
					continue
				}
				// Finalize any tool call at this index.
				if buf, ok := toolCallBuffers[stopEvt.Index]; ok {
					var input any
					if buf.json != "" {
						json.Unmarshal([]byte(buf.json), &input)
					}
					if input == nil {
						input = map[string]any{}
					}
					ch <- model.StreamEvent{
						Type: model.StreamEventToolUse,
						ToolCall: &message.ToolUseBlock{
							ID:    buf.id,
							Name:  buf.name,
							Input: input,
						},
					}
					delete(toolCallBuffers, stopEvt.Index)
				}

			case "message_delta":
				var evt messageDeltaEvent
				if err := json.Unmarshal([]byte(data), &evt); err != nil {
					continue
				}
				outputTokens += evt.Usage.OutputTokens

				finishReason := evt.Delta.StopReason
				switch finishReason {
				case "end_turn":
					finishReason = "stop"
				case "tool_use":
					finishReason = "tool_calls"
				case "max_tokens":
					finishReason = "length"
				}

				ch <- model.StreamEvent{
					Type:         model.StreamEventDone,
					Usage:        &model.Usage{InputTokens: inputTokens, OutputTokens: outputTokens},
					FinishReason: finishReason,
				}

			case "message_stop":
				// Stream complete.

			case "ping":
				// Keep-alive, ignore.

			case "error":
				ch <- model.StreamEvent{
					Type: model.StreamEventError,
					Err:  fmt.Errorf("anthropic stream error: %s", data),
				}
				return
			}
		}
	}
}

// toolCallBuffer accumulates partial JSON for a streaming tool call.
type toolCallBuffer struct {
	id   string
	name string
	json string
}

// Ensure interface compliance.
var _ model.Provider = (*Provider)(nil)
