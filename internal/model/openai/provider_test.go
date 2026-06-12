package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

func TestProviderInvoke(t *testing.T) {
	// Create a fake OpenAI server.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}

		// Verify auth header.
		if auth := r.Header.Get("Authorization"); auth != "Bearer test-key" {
			t.Errorf("unexpected auth: %s", auth)
		}

		// Read and echo back the request for verification.
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}

		// Build a simple text response.
		resp := chatResponse{
			ID: "chatcmpl-test",
			Choices: []chatChoice{{
				Index: 0,
				Message: chatMessage{
					Role:    "assistant",
					Content: json.RawMessage(`"Hello, world!"`),
				},
				FinishReason: "stop",
			}},
			Usage: chatUsage{PromptTokens: 10, CompletionTokens: 5},
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "gpt-4o")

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
		resp := chatResponse{
			ID: "chatcmpl-tools",
			Choices: []chatChoice{{
				Index: 0,
				Message: chatMessage{
					Role:    "assistant",
					Content: json.RawMessage("null"),
					ToolCalls: []chatToolCall{{
						ID:   "call-1",
						Type: "function",
						Function: chatToolCallFn{
							Name:      "get_weather",
							Arguments: json.RawMessage(`{"city":"Tokyo"}`),
						},
					}},
				},
				FinishReason: "tool_calls",
			}},
			Usage: chatUsage{PromptTokens: 20, CompletionTokens: 10},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "gpt-4o")
	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("What's the weather in Tokyo?")},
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
	if resp.FinishReason != "tool_calls" {
		t.Fatalf("expected finish_reason 'tool_calls', got %q", resp.FinishReason)
	}
}

func TestProviderStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")

		flusher, _ := w.(http.Flusher)

		// Send content deltas.
		for _, word := range []string{"Hello", ", ", "world", "!"} {
			chunk := streamChunk{
				Choices: []streamChoice{{
					Delta: streamDelta{Content: word},
				}},
			}
			data, _ := json.Marshal(chunk)
			fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		}

		// Send done event.
		fmt.Fprintf(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "gpt-4o")
	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("hello")},
	}

	ch, err := provider.Stream(context.Background(), req)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}

	var content string
	for evt := range ch {
		if evt.Type == model.StreamEventContent {
			content += evt.Delta
		}
		if evt.Type == model.StreamEventError {
			t.Fatalf("stream error: %v", evt.Err)
		}
	}

	if content != "Hello, world!" {
		t.Fatalf("expected 'Hello, world!', got %q", content)
	}
}

func TestProviderStreamWithToolCalls(t *testing.T) {
	// Simulate the OpenAI streaming protocol for tool calls:
	// chunk 1: tool_call id + name + start of arguments
	// chunk 2..N: argument fragments
	// final chunk: finish_reason
	//
	// In the real protocol, each "arguments" value is a JSON string whose
	// content is a fragment of the final JSON object.  We use jsonString()
	// to properly encode each fragment as a json.RawMessage.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		flusher, _ := w.(http.Flusher)

		// Chunk 1: id + name + first argument fragment
		// Fragment string value: {"   → builds toward {"command":"ls -la"}
		chunk1 := streamChunk{
			Choices: []streamChoice{{
				Delta: streamDelta{
					ToolCalls: []deltaToolCall{{
						Index: 0,
						ID:    "call-abc",
						Type:  "function",
						Function: deltaToolCallFn{
							Name:      "run_command",
							Arguments: jsonString(`{"`),
						},
					}},
				},
			}},
		}
		data1, _ := json.Marshal(chunk1)
		fmt.Fprintf(w, "data: %s\n\n", data1)
		flusher.Flush()

		// Chunk 2: remaining argument fragment
		// Fragment string value: command":"ls -la"}
		chunk2 := streamChunk{
			Choices: []streamChoice{{
				Delta: streamDelta{
					ToolCalls: []deltaToolCall{{
						Index: 0,
						Function: deltaToolCallFn{
							Arguments: jsonString(`command":"ls -la"}`),
						},
					}},
				},
			}},
		}
		data2, _ := json.Marshal(chunk2)
		fmt.Fprintf(w, "data: %s\n\n", data2)
		flusher.Flush()

		// Chunk 3: finish_reason
		reason := "tool_calls"
		chunk3 := streamChunk{
			Choices: []streamChoice{{
				Delta:        streamDelta{},
				FinishReason: &reason,
			}},
		}
		data3, _ := json.Marshal(chunk3)
		fmt.Fprintf(w, "data: %s\n\n", data3)
		flusher.Flush()

		fmt.Fprintf(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "gpt-4o")
	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("run ls")},
	}

	ch, err := provider.Stream(context.Background(), req)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}

	var toolCalls []*message.ToolUseBlock
	var finishReason string
	for evt := range ch {
		if evt.Type == model.StreamEventToolUse && evt.ToolCall != nil {
			toolCalls = append(toolCalls, evt.ToolCall)
		}
		if evt.Type == model.StreamEventDone {
			finishReason = evt.FinishReason
		}
		if evt.Type == model.StreamEventError {
			t.Fatalf("stream error: %v", evt.Err)
		}
	}

	if len(toolCalls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(toolCalls))
	}
	tc := toolCalls[0]
	if tc.ID != "call-abc" {
		t.Errorf("expected id 'call-abc', got %q", tc.ID)
	}
	if tc.Name != "run_command" {
		t.Errorf("expected name 'run_command', got %q", tc.Name)
	}
	// The arguments should be correctly unescaped to {"command":"ls -la"}
	m, ok := tc.Input.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any, got %T", tc.Input)
	}
	if m["command"] != "ls -la" {
		t.Errorf("expected command='ls -la', got %v", m["command"])
	}
	if finishReason != "tool_calls" {
		t.Errorf("expected finish_reason 'tool_calls', got %q", finishReason)
	}
}

func TestProviderStreamWithMultipleToolCalls(t *testing.T) {
	// Simulate streaming with two tool calls delivered in separate chunks.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		flusher, _ := w.(http.Flusher)

		// Chunk 1: first tool call (complete arguments)
		chunk1 := streamChunk{
			Choices: []streamChoice{{
				Delta: streamDelta{
					ToolCalls: []deltaToolCall{
						{
							Index: 0,
							ID:    "call-1",
							Type:  "function",
							Function: deltaToolCallFn{
								Name:      "read_file",
								Arguments: jsonString(`{"path":"/tmp/test.txt"}`),
							},
						},
					},
				},
			}},
		}
		data1, _ := json.Marshal(chunk1)
		fmt.Fprintf(w, "data: %s\n\n", data1)
		flusher.Flush()

		// Chunk 2: second tool call (complete arguments)
		chunk2 := streamChunk{
			Choices: []streamChoice{{
				Delta: streamDelta{
					ToolCalls: []deltaToolCall{
						{
							Index: 1,
							ID:    "call-2",
							Type:  "function",
							Function: deltaToolCallFn{
								Name:      "list_dir",
								Arguments: jsonString(`{"dir":"/home"}`),
							},
						},
					},
				},
			}},
		}
		data2, _ := json.Marshal(chunk2)
		fmt.Fprintf(w, "data: %s\n\n", data2)
		flusher.Flush()

		// Chunk 3: finish_reason
		reason := "tool_calls"
		chunk3 := streamChunk{
			Choices: []streamChoice{{
				Delta:        streamDelta{},
				FinishReason: &reason,
			}},
		}
		data3, _ := json.Marshal(chunk3)
		fmt.Fprintf(w, "data: %s\n\n", data3)
		flusher.Flush()

		fmt.Fprintf(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "gpt-4o")
	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("read and list")},
	}

	ch, err := provider.Stream(context.Background(), req)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}

	var toolCalls []*message.ToolUseBlock
	for evt := range ch {
		if evt.Type == model.StreamEventToolUse && evt.ToolCall != nil {
			toolCalls = append(toolCalls, evt.ToolCall)
		}
		if evt.Type == model.StreamEventError {
			t.Fatalf("stream error: %v", evt.Err)
		}
	}

	if len(toolCalls) != 2 {
		t.Fatalf("expected 2 tool calls, got %d", len(toolCalls))
	}

	// Build a map of tool call names to inputs so we don't depend on
	// map iteration order from the streaming handler.
	byName := make(map[string]map[string]any, len(toolCalls))
	for _, tc := range toolCalls {
		m, ok := tc.Input.(map[string]any)
		if !ok {
			t.Fatalf("tool call %s: expected map, got %T", tc.Name, tc.Input)
		}
		byName[tc.Name] = m
	}

	if m, ok := byName["read_file"]; !ok {
		t.Error("missing read_file tool call")
	} else if m["path"] != "/tmp/test.txt" {
		t.Errorf("read_file: expected path='/tmp/test.txt', got %v", m["path"])
	}

	if m, ok := byName["list_dir"]; !ok {
		t.Error("missing list_dir tool call")
	} else if m["dir"] != "/home" {
		t.Errorf("list_dir: expected dir='/home', got %v", m["dir"])
	}
}

// jsonString encodes a Go string as a json.RawMessage containing a valid JSON
// string.  This is the correct way to set the Arguments field in streaming
// test chunks — each arguments value in the OpenAI SSE protocol is a JSON
// string whose content is a fragment of the final tool-call arguments object.
func jsonString(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}

func TestProviderAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprintf(w, `{"error": {"message": "rate limit exceeded"}}`)
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "gpt-4o")
	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("hello")},
	}

	_, err := provider.Invoke(context.Background(), req)
	if err == nil {
		t.Fatal("expected error for 429 response")
	}
}

// ---------------------------------------------------------------------------
// Codex Responses API tests
// ---------------------------------------------------------------------------

func TestCodexProviderInvoke(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Verify it's hitting the Codex endpoint.
		if r.URL.Path != "/codex/responses" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}

		// Verify originator header.
		if originator := r.Header.Get("originator"); originator != "codex_cli_rs" {
			t.Errorf("expected originator header, got %q", originator)
		}

		// Return a simulated Responses API SSE stream.
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		flusher, _ := w.(http.Flusher)

		// response.completed event with inline output.
		completedData := map[string]any{
			"type": "response.completed",
			"response": map[string]any{
				"id":    "resp-test",
				"model": "gpt-5.4",
				"output": []map[string]any{
					{
						"type": "message",
						"content": []map[string]any{
							{"type": "output_text", "text": "Hello from Codex!"},
						},
					},
				},
				"usage": map[string]any{
					"input_tokens":  15,
					"output_tokens": 8,
					"total_tokens":  23,
				},
			},
		}
		data, _ := json.Marshal(completedData)
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "gpt-5.4",
		WithQuirks(QuirkCodex),
	)

	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("hello")},
		System:   "You are a helpful assistant.",
	}

	resp, err := provider.Invoke(context.Background(), req)
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}

	if resp.Message.Text() != "Hello from Codex!" {
		t.Fatalf("expected 'Hello from Codex!', got %q", resp.Message.Text())
	}
	if resp.Usage.InputTokens != 15 {
		t.Fatalf("expected 15 input tokens, got %d", resp.Usage.InputTokens)
	}
}

func TestCodexProviderInvokeWithToolCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		completedData := map[string]any{
			"type": "response.completed",
			"response": map[string]any{
				"id":    "resp-tools",
				"model": "gpt-5.4",
				"output": []map[string]any{
					{
						"type":      "function_call",
						"name":      "get_weather",
						"call_id":   "call-1",
						"arguments": `{"city":"Tokyo"}`,
					},
				},
				"usage": map[string]any{
					"input_tokens":  20,
					"output_tokens": 10,
				},
			},
		}
		data, _ := json.Marshal(completedData)
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "gpt-5.4",
		WithQuirks(QuirkCodex),
	)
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
	m, ok := calls[0].Input.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any, got %T", calls[0].Input)
	}
	if m["city"] != "Tokyo" {
		t.Errorf("expected city='Tokyo', got %v", m["city"])
	}
}

func TestCodexProviderStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		// Stream text deltas.
		delta1 := map[string]any{
			"type":  "response.output_text.delta",
			"delta": "Hello",
		}
		data1, _ := json.Marshal(delta1)
		fmt.Fprintf(w, "data: %s\n\n", data1)
		flusher.Flush()

		delta2 := map[string]any{
			"type":  "response.output_text.delta",
			"delta": " from Codex!",
		}
		data2, _ := json.Marshal(delta2)
		fmt.Fprintf(w, "data: %s\n\n", data2)
		flusher.Flush()

		// response.completed.
		completed := map[string]any{
			"type": "response.completed",
			"response": map[string]any{
				"id":     "resp-stream",
				"model":  "gpt-5.4",
				"output": []any{},
				"usage":  map[string]any{"input_tokens": 10, "output_tokens": 5},
			},
		}
		data3, _ := json.Marshal(completed)
		fmt.Fprintf(w, "data: %s\n\n", data3)
		flusher.Flush()
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "gpt-5.4",
		WithQuirks(QuirkCodex),
	)
	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("hello")},
	}

	ch, err := provider.Stream(context.Background(), req)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}

	var content string
	for evt := range ch {
		if evt.Type == model.StreamEventContent {
			content += evt.Delta
		}
		if evt.Type == model.StreamEventError {
			t.Fatalf("stream error: %v", evt.Err)
		}
	}

	if content != "Hello from Codex!" {
		t.Fatalf("expected 'Hello from Codex!', got %q", content)
	}
}

func TestCodexProviderStreamWithToolCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		// function_call output item done.
		itemDone := map[string]any{
			"type":         "response.output_item.done",
			"output_index": 0,
			"item": map[string]any{
				"type":      "function_call",
				"name":      "run_command",
				"call_id":   "call-abc",
				"arguments": `{"command":"ls -la"}`,
			},
		}
		data1, _ := json.Marshal(itemDone)
		fmt.Fprintf(w, "data: %s\n\n", data1)
		flusher.Flush()

		// response.completed.
		completed := map[string]any{
			"type": "response.completed",
			"response": map[string]any{
				"id":     "resp-tools-stream",
				"model":  "gpt-5.4",
				"output": []any{},
				"usage":  map[string]any{"input_tokens": 20, "output_tokens": 10},
			},
		}
		data2, _ := json.Marshal(completed)
		fmt.Fprintf(w, "data: %s\n\n", data2)
		flusher.Flush()
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "gpt-5.4",
		WithQuirks(QuirkCodex),
	)
	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("run ls")},
	}

	ch, err := provider.Stream(context.Background(), req)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}

	var toolCalls []*message.ToolUseBlock
	for evt := range ch {
		if evt.Type == model.StreamEventToolUse && evt.ToolCall != nil {
			toolCalls = append(toolCalls, evt.ToolCall)
		}
		if evt.Type == model.StreamEventError {
			t.Fatalf("stream error: %v", evt.Err)
		}
	}

	if len(toolCalls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(toolCalls))
	}
	tc := toolCalls[0]
	if tc.ID != "call-abc" {
		t.Errorf("expected id 'call-abc', got %q", tc.ID)
	}
	if tc.Name != "run_command" {
		t.Errorf("expected name 'run_command', got %q", tc.Name)
	}
	m, ok := tc.Input.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any, got %T", tc.Input)
	}
	if m["command"] != "ls -la" {
		t.Errorf("expected command='ls -la', got %v", m["command"])
	}
}

func TestCodexProviderAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprintf(w, `{"error": {"message": "rate limit exceeded"}}`)
	}))
	defer srv.Close()

	provider := NewProvider(srv.URL, "test-key", "gpt-5.4",
		WithQuirks(QuirkCodex),
	)
	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("hello")},
	}

	_, err := provider.Invoke(context.Background(), req)
	if err == nil {
		t.Fatal("expected error for 429 response")
	}
}

func TestCodexBuildResponsesRequest(t *testing.T) {
	provider := NewProvider("https://example.com", "test-key", "gpt-5.4",
		WithQuirks(Quirks{UseResponsesAPI: true, ReasoningEffort: "high"}),
	)

	req := &model.Request{
		System:   "You are helpful.",
		Messages: []message.Message{
			message.NewUserMessage("hello"),
			message.NewAssistantMessage(message.TextBlock("hi")),
			message.NewUserMessage("what is 2+2?"),
		},
	}

	respReq := provider.buildResponsesRequest(req, false)

	if respReq.Instructions != "You are helpful." {
		t.Errorf("Instructions = %q", respReq.Instructions)
	}
	if respReq.Model != "gpt-5.4" {
		t.Errorf("Model = %q", respReq.Model)
	}
	if respReq.Stream {
		t.Error("Stream should be false")
	}
	if len(respReq.Input) != 3 {
		t.Fatalf("expected 3 input items, got %d", len(respReq.Input))
	}
	if respReq.Input[0].Role != "user" || respReq.Input[0].Content != "hello" {
		t.Errorf("input[0] = %+v", respReq.Input[0])
	}
	if respReq.Input[1].Role != "assistant" || respReq.Input[1].Content != "hi" {
		t.Errorf("input[1] = %+v", respReq.Input[1])
	}
	if respReq.Input[2].Role != "user" || respReq.Input[2].Content != "what is 2+2?" {
		t.Errorf("input[2] = %+v", respReq.Input[2])
	}
	if respReq.Reasoning == nil || respReq.Reasoning.Effort != "high" {
		t.Error("expected reasoning effort 'high'")
	}
}

func TestLoadCodexCredentials(t *testing.T) {
	// Test with a temp auth file.
	tmpDir := t.TempDir()
	authPath := tmpDir + "/auth.json"
	authData := `{
		"access_token": "test-token-123",
		"account_id": "acct-456",
		"tokens": {}
	}`
	os.WriteFile(authPath, []byte(authData), 0o644)

	// Set env var to point to our temp file.
	os.Setenv("CODEX_AUTH_PATH", authPath)
	defer os.Unsetenv("CODEX_AUTH_PATH")

	token, accountID := LoadCodexCredentials()
	if token != "test-token-123" {
		t.Errorf("token = %q, want test-token-123", token)
	}
	if accountID != "acct-456" {
		t.Errorf("accountID = %q, want acct-456", accountID)
	}
}

func TestLoadCodexCredentialsNested(t *testing.T) {
	// Test with nested tokens format.
	tmpDir := t.TempDir()
	authPath := tmpDir + "/auth.json"
	authData := `{
		"tokens": {
			"access_token": "nested-token",
			"account_id": "nested-acct"
		}
	}`
	os.WriteFile(authPath, []byte(authData), 0o644)

	os.Setenv("CODEX_AUTH_PATH", authPath)
	defer os.Unsetenv("CODEX_AUTH_PATH")

	token, accountID := LoadCodexCredentials()
	if token != "nested-token" {
		t.Errorf("token = %q, want nested-token", token)
	}
	if accountID != "nested-acct" {
		t.Errorf("accountID = %q, want nested-acct", accountID)
	}
}

func TestLoadCodexCredentialsNotFound(t *testing.T) {
	os.Setenv("CODEX_AUTH_PATH", "/nonexistent/path/auth.json")
	defer os.Unsetenv("CODEX_AUTH_PATH")

	token, accountID := LoadCodexCredentials()
	if token != "" || accountID != "" {
		t.Errorf("expected empty credentials, got token=%q accountID=%q", token, accountID)
	}
}
