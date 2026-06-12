package anthropic

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

func TestProviderInvoke(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Verify headers.
		if r.URL.Path != "/v1/messages" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if v := r.Header.Get("x-api-key"); v != "test-key" {
			t.Errorf("unexpected x-api-key: %s", v)
		}
		if v := r.Header.Get("anthropic-version"); v != anthropicAPIVersion {
			t.Errorf("unexpected anthropic-version: %s", v)
		}

		// Read the request.
		var req messagesRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if req.Model != "claude-3-sonnet" {
			t.Errorf("model = %q, want claude-3-sonnet", req.Model)
		}
		if len(req.System) != 1 || req.System[0].Text != "You are a helpful assistant." {
			t.Errorf("system = %v", req.System)
		}

		// Build response.
		resp := messagesResponse{
			ID:   "msg-test",
			Type: "message",
			Role: "assistant",
			Content: []contentBlock{
				{Type: "text", Text: "Hello, world!"},
			},
			Model:      "claude-3-sonnet",
			StopReason: "end_turn",
			Usage:      messagesUsage{InputTokens: 10, OutputTokens: 5},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "claude-3-sonnet")
	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("hello")},
		System:   "You are a helpful assistant.",
	}

	resp, err := provider.Invoke(context.Background(), req)
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}

	if resp.Message.Text() != "Hello, world!" {
		t.Fatalf("expected 'Hello, world!', got %q", resp.Message.Text())
	}
	if resp.FinishReason != "stop" {
		t.Fatalf("expected finish_reason 'stop', got %q", resp.FinishReason)
	}
	if resp.Usage.InputTokens != 10 {
		t.Fatalf("expected 10 input tokens, got %d", resp.Usage.InputTokens)
	}
}

func TestProviderInvokeWithToolCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := messagesResponse{
			ID:   "msg-tools",
			Type: "message",
			Role: "assistant",
			Content: []contentBlock{
				{Type: "tool_use", ID: "toolu-1", Name: "get_weather", Input: json.RawMessage(`{"city":"Tokyo"}`)},
			},
			Model:      "claude-3-sonnet",
			StopReason: "tool_use",
			Usage:      messagesUsage{InputTokens: 20, OutputTokens: 10},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "claude-3-sonnet")
	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("What's the weather?")},
	}

	resp, err := provider.Invoke(context.Background(), req)
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}

	calls := resp.Message.ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if calls[0].Name != "get_weather" {
		t.Fatalf("expected tool 'get_weather', got %q", calls[0].Name)
	}
	if calls[0].ID != "toolu-1" {
		t.Fatalf("expected tool call ID 'toolu-1', got %q", calls[0].ID)
	}
	if resp.FinishReason != "tool_calls" {
		t.Fatalf("expected finish_reason 'tool_calls', got %q", resp.FinishReason)
	}
}

func TestProviderStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")

		flusher, _ := w.(http.Flusher)

		// message_start
		startData, _ := json.Marshal(messageStartEvent{
			Type: "message_start",
			Message: messagesResponse{
				ID:    "msg-stream",
				Type:  "message",
				Role:  "assistant",
				Model: "claude-3-sonnet",
				Usage: messagesUsage{InputTokens: 10, OutputTokens: 0},
			},
		})
		fmt.Fprintf(w, "event: message_start\ndata: %s\n\n", startData)
		flusher.Flush()

		// Content block start
		blockStart, _ := json.Marshal(contentBlockStartEvent{
			Type:  "content_block_start",
			Index: 0,
			ContentBlock: contentBlock{Type: "text", Text: ""},
		})
		fmt.Fprintf(w, "event: content_block_start\ndata: %s\n\n", blockStart)
		flusher.Flush()

		// Text deltas
		for _, word := range []string{"Hello", ", ", "world", "!"} {
			delta, _ := json.Marshal(contentBlockDeltaEvent{
				Type:  "content_block_delta",
				Index: 0,
				Delta: deltaContent{Type: "text_delta", Text: word},
			})
			fmt.Fprintf(w, "event: content_block_delta\ndata: %s\n\n", delta)
			flusher.Flush()
		}

		// content_block_stop
		fmt.Fprintf(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
		flusher.Flush()

		// message_delta with stop reason
		deltaData, _ := json.Marshal(messageDeltaEvent{
			Type: "message_delta",
			Delta: deltaMessage{StopReason: "end_turn"},
			Usage: deltaUsage{OutputTokens: 5},
		})
		fmt.Fprintf(w, "event: message_delta\ndata: %s\n\n", deltaData)
		flusher.Flush()

		// message_stop
		fmt.Fprintf(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "claude-3-sonnet")
	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("hello")},
	}

	ch, err := provider.Stream(context.Background(), req)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}

	var content string
	var finishReason string
	for evt := range ch {
		if evt.Type == model.StreamEventContent {
			content += evt.Delta
		}
		if evt.Type == model.StreamEventDone {
			finishReason = evt.FinishReason
		}
		if evt.Type == model.StreamEventError {
			t.Fatalf("stream error: %v", evt.Err)
		}
	}

	if content != "Hello, world!" {
		t.Fatalf("expected 'Hello, world!', got %q", content)
	}
	if finishReason != "stop" {
		t.Fatalf("expected finish_reason 'stop', got %q", finishReason)
	}
}

func TestProviderStreamWithToolCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		// message_start
		startData, _ := json.Marshal(messageStartEvent{
			Type: "message_start",
			Message: messagesResponse{
				ID:    "msg-tool-stream",
				Type:  "message",
				Role:  "assistant",
				Usage: messagesUsage{InputTokens: 15, OutputTokens: 0},
			},
		})
		fmt.Fprintf(w, "event: message_start\ndata: %s\n\n", startData)
		flusher.Flush()

		// Text block
		blockStart, _ := json.Marshal(contentBlockStartEvent{
			Type:  "content_block_start",
			Index: 0,
			ContentBlock: contentBlock{Type: "text", Text: ""},
		})
		fmt.Fprintf(w, "event: content_block_start\ndata: %s\n\n", blockStart)
		flusher.Flush()

		delta1, _ := json.Marshal(contentBlockDeltaEvent{
			Type:  "content_block_delta",
			Index: 0,
			Delta: deltaContent{Type: "text_delta", Text: "Let me check"},
		})
		fmt.Fprintf(w, "event: content_block_delta\ndata: %s\n\n", delta1)
		flusher.Flush()

		fmt.Fprintf(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
		flusher.Flush()

		// Tool use block
		toolStart, _ := json.Marshal(contentBlockStartEvent{
			Type:  "content_block_start",
			Index: 1,
			ContentBlock: contentBlock{Type: "tool_use", ID: "toolu-1", Name: "get_weather"},
		})
		fmt.Fprintf(w, "event: content_block_start\ndata: %s\n\n", toolStart)
		flusher.Flush()

		// Partial JSON
		delta2, _ := json.Marshal(contentBlockDeltaEvent{
			Type:  "content_block_delta",
			Index: 1,
			Delta: deltaContent{Type: "input_json_delta", PartialJSON: json.RawMessage(`"city"`)},
		})
		fmt.Fprintf(w, "event: content_block_delta\ndata: %s\n\n", delta2)
		flusher.Flush()

		delta3, _ := json.Marshal(contentBlockDeltaEvent{
			Type:  "content_block_delta",
			Index: 1,
			Delta: deltaContent{Type: "input_json_delta", PartialJSON: json.RawMessage(`:"Tokyo"}`)},
		})
		fmt.Fprintf(w, "event: content_block_delta\ndata: %s\n\n", delta3)
		flusher.Flush()

		fmt.Fprintf(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":1}\n\n")
		flusher.Flush()

		// message_delta
		deltaData, _ := json.Marshal(messageDeltaEvent{
			Type: "message_delta",
			Delta: deltaMessage{StopReason: "tool_use"},
			Usage: deltaUsage{OutputTokens: 20},
		})
		fmt.Fprintf(w, "event: message_delta\ndata: %s\n\n", deltaData)
		flusher.Flush()

		fmt.Fprintf(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "claude-3-sonnet")
	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("Weather?")},
	}

	ch, err := provider.Stream(context.Background(), req)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}

	var content string
	var toolCalls []message.ToolUseBlock
	var finishReason string
	for evt := range ch {
		switch evt.Type {
		case model.StreamEventContent:
			content += evt.Delta
		case model.StreamEventToolUse:
			if evt.ToolCall != nil {
				toolCalls = append(toolCalls, *evt.ToolCall)
			}
		case model.StreamEventDone:
			finishReason = evt.FinishReason
		case model.StreamEventError:
			t.Fatalf("stream error: %v", evt.Err)
		}
	}

	if content != "Let me check" {
		t.Fatalf("expected 'Let me check', got %q", content)
	}
	if len(toolCalls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(toolCalls))
	}
	if toolCalls[0].Name != "get_weather" {
		t.Fatalf("expected tool 'get_weather', got %q", toolCalls[0].Name)
	}
	if finishReason != "tool_calls" {
		t.Fatalf("expected finish_reason 'tool_calls', got %q", finishReason)
	}
}

func TestProviderAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprintf(w, `{"type":"error","error":{"type":"rate_limit_error","message":"rate limit exceeded"}}`)
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "claude-3-sonnet")
	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("hello")},
	}

	_, err := provider.Invoke(context.Background(), req)
	if err == nil {
		t.Fatal("expected error for 429 response")
	}
}

func TestConvertMessagesToolResult(t *testing.T) {
	p := NewProvider("http://localhost", "key", "claude-3-sonnet")

	// Tool result message should be wrapped in a user message with tool_result.
	toolMsg := message.NewToolMessage("toolu-1", "file contents", false)
	msgs := p.convertMessages([]message.Message{
		message.NewUserMessage("read the file"),
		message.NewAssistantMessage(message.ToolUseContentBlock("toolu-1", "read_file", nil)),
		toolMsg,
	})

	if len(msgs) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(msgs))
	}
	// The tool result message should have role "user".
	if msgs[2].Role != "user" {
		t.Errorf("tool result message role = %q, want user", msgs[2].Role)
	}
	// Content should contain tool_result block.
	var content []map[string]any
	json.Unmarshal(msgs[2].Content, &content)
	if len(content) != 1 || content[0]["type"] != "tool_result" {
		t.Errorf("tool result content = %v", content)
	}
}

func TestConvertMessagesSystemSkipped(t *testing.T) {
	p := NewProvider("http://localhost", "key", "claude-3-sonnet")

	msgs := p.convertMessages([]message.Message{
		message.NewSystemMessage("system prompt"),
		message.NewUserMessage("hello"),
	})

	if len(msgs) != 1 {
		t.Fatalf("expected 1 message (system skipped), got %d", len(msgs))
	}
	if msgs[0].Role != "user" {
		t.Errorf("message role = %q, want user", msgs[0].Role)
	}
}

func TestStopReasonMapping(t *testing.T) {
	tests := []struct {
		input  string
		expect string
	}{
		{"end_turn", "stop"},
		{"tool_use", "tool_calls"},
		{"max_tokens", "length"},
		{"stop", "stop"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				resp := messagesResponse{
					Content:    []contentBlock{{Type: "text", Text: "ok"}},
					StopReason: tt.input,
				}
				json.NewEncoder(w).Encode(resp)
			}))
			defer srv.Close()

			p := NewProvider(srv.URL, "test-key", "claude-3-sonnet")
			resp, err := p.Invoke(context.Background(), &model.Request{
				Messages: []message.Message{message.NewUserMessage("hi")},
			})
			if err != nil {
				t.Fatalf("invoke: %v", err)
			}
			if resp.FinishReason != tt.expect {
				t.Errorf("stop_reason %q → finish_reason %q, want %q", tt.input, resp.FinishReason, tt.expect)
			}
		})
	}
}
