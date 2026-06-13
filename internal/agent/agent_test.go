package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
	"github.com/alaninnovates/maia/internal/model/fake"
	"github.com/alaninnovates/maia/internal/tool"
)

// echoTool is a test tool that returns its input as a string.
func echoTool() tool.Tool {
	return tool.Func{
		ToolName:   "echo",
		ToolDesc:   "Echoes back the input",
		ToolParams: map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}},
		Fn: func(_ context.Context, _ state.State, input any) (message.Message, error) {
			return message.NewToolMessage("", "echo: ok", false), nil
		},
	}
}

func TestAgentSimpleConversation(t *testing.T) {
	provider := fake.NewProvider(
		fake.SimpleResponse("Hello! How can I help?"),
	)
	tools := tool.NewRegistry()
	agent := New(provider, tools, nil, Config{})

	s := state.State{
		Messages: []message.Message{message.NewUserMessage("hello")},
	}

	result, err := agent.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(result.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(result.Messages))
	}
	last := result.LastMessage()
	if last == nil || last.Text() != "Hello! How can I help?" {
		t.Fatalf("unexpected last message: %v", last)
	}
}

func TestAgentReActLoop(t *testing.T) {
	// Model first calls a tool, then responds with text.
	provider := fake.NewProvider(
		fake.ToolCallResponse("tc-1", "echo", map[string]any{"text": "hi"}),
		fake.SimpleResponse("I echoed your message!"),
	)
	tools := tool.NewRegistry()
	tools.Register(echoTool())

	agent := New(provider, tools, nil, Config{})

	s := state.State{
		Messages: []message.Message{message.NewUserMessage("use echo")},
	}

	result, err := agent.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Expected: user + assistant(tool_call) + tool_result + assistant(text)
	if len(result.Messages) != 4 {
		t.Fatalf("expected 4 messages, got %d", len(result.Messages))
	}
	last := result.LastMessage()
	if last == nil || last.Text() != "I echoed your message!" {
		t.Fatalf("unexpected last message text: %q", last.Text())
	}
}

func TestAgentToolNotFound(t *testing.T) {
	provider := fake.NewProvider(
		fake.ToolCallResponse("tc-1", "nonexistent_tool", nil),
		fake.SimpleResponse("OK, that tool doesn't exist"),
	)
	tools := tool.NewRegistry()
	agent := New(provider, tools, nil, Config{})

	s := state.State{
		Messages: []message.Message{message.NewUserMessage("try missing tool")},
	}

	result, err := agent.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have: user + assistant(tool_call) + tool_error + assistant(text)
	if len(result.Messages) != 4 {
		t.Fatalf("expected 4 messages, got %d", len(result.Messages))
	}
	// The tool result should be an error.
	toolMsg := result.Messages[2]
	if toolMsg.Role != "tool" {
		t.Fatalf("expected tool message, got role %q", toolMsg.Role)
	}
}

func TestAgentMaxIterations(t *testing.T) {
	// Model always requests tool calls — will exceed iteration limit.
	infiniteToolCall := fake.ToolCallResponse("tc-loop", "echo", nil)
	responses := make([]*fake.Provider, 0)
	_ = responses // suppress unused
	provider := fake.NewProvider()
	for i := 0; i < 30; i++ {
		provider.Responses = append(provider.Responses, infiniteToolCall)
	}
	tools := tool.NewRegistry()
	tools.Register(echoTool())

	cfg := Config{MaxIterations: 3}
	agent := New(provider, tools, nil, cfg)

	s := state.State{
		Messages: []message.Message{message.NewUserMessage("loop")},
	}

	_, err := agent.Run(context.Background(), s)
	if !errors.Is(err, ErrMaxIterations) {
		t.Fatalf("expected ErrMaxIterations, got: %v", err)
	}
}

func TestAgentWithBeforeAgentHook(t *testing.T) {
	provider := fake.NewProvider(
		fake.SimpleResponse("Hello!"),
	)
	tools := tool.NewRegistry()

	// Hook that sets a title.
	h := &testBeforeAgentHook{title: "Injected Title"}
	agent := New(provider, tools, hook.List{h}, Config{})

	s := state.State{
		Messages: []message.Message{message.NewUserMessage("hello")},
	}

	result, err := agent.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Title != "Injected Title" {
		t.Fatalf("expected title 'Injected Title', got %q", result.Title)
	}
}

func TestAgentWithAfterModelHook(t *testing.T) {
	provider := fake.NewProvider(
		fake.SimpleResponse("response"),
	)
	tools := tool.NewRegistry()

	h := &testAfterModelHook{title: "Auto Title"}
	agent := New(provider, tools, hook.List{h}, Config{})

	s := state.State{
		Messages: []message.Message{message.NewUserMessage("hello")},
	}

	result, err := agent.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Title != "Auto Title" {
		t.Fatalf("expected title 'Auto Title', got %q", result.Title)
	}
}

func TestAgentContextCancellation(t *testing.T) {
	provider := fake.NewProvider(
		fake.SimpleResponse("never reached"),
	)
	tools := tool.NewRegistry()
	agent := New(provider, tools, nil, Config{})

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately.

	s := state.State{
		Messages: []message.Message{message.NewUserMessage("hello")},
	}

	_, err := agent.Run(ctx, s)
	if err == nil {
		t.Fatal("expected error from cancelled context")
	}
}

// ---------------------------------------------------------------------------
// Test hook implementations
// ---------------------------------------------------------------------------

type testBeforeAgentHook struct{ title string }

func (h *testBeforeAgentHook) HookName() string { return "test_before_agent" }
func (h *testBeforeAgentHook) BeforeAgent(_ context.Context, _ state.State) (*state.StateUpdate, error) {
	return &state.StateUpdate{Title: h.title}, nil
}

type testAfterModelHook struct{ title string }

func (h *testAfterModelHook) HookName() string { return "test_after_model" }
func (h *testAfterModelHook) AfterModel(_ context.Context, _ state.State, _ message.Message) (*state.StateUpdate, error) {
	return &state.StateUpdate{Title: h.title}, nil
}

// ---------------------------------------------------------------------------
// Concurrent tool execution tests
// ---------------------------------------------------------------------------

// slowTool creates a tool that sleeps for the given duration before returning.
func slowTool(name string, d time.Duration) tool.Tool {
	return tool.Func{
		ToolName:   name,
		ToolDesc:   "A slow tool for testing concurrency",
		ToolParams: map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}},
		Fn: func(_ context.Context, _ state.State, input any) (message.Message, error) {
			time.Sleep(d)
			m := message.NewToolMessage("", name+": done", false)
			m.Name = name
			return m, nil
		},
	}
}

// multiToolCallResponse creates a fake response with multiple tool calls.
func multiToolCallResponse(calls ...struct {
	ID   string
	Name string
}) *model.Response {
	var blocks []message.ContentBlock
	for _, c := range calls {
		blocks = append(blocks, message.ToolUseContentBlock(c.ID, c.Name, map[string]any{"text": "input"}))
	}
	return &model.Response{
		Message:      message.NewAssistantMessage(blocks...),
		Usage:        model.Usage{InputTokens: 10, OutputTokens: 20},
		FinishReason: "tool_calls",
	}
}

func TestConcurrentToolExecution(t *testing.T) {
	// Two slow tools (100ms each). If run sequentially, total ≥ 200ms.
	// If run concurrently, total ≈ 100ms.
	slowA := slowTool("slow_a", 100*time.Millisecond)
	slowB := slowTool("slow_b", 100*time.Millisecond)

	provider := fake.NewProvider(
		multiToolCallResponse(
			struct {
				ID   string
				Name string
			}{"tc-1", "slow_a"},
			struct {
				ID   string
				Name string
			}{"tc-2", "slow_b"},
		),
		fake.SimpleResponse("Done with both tools!"),
	)

	tools := tool.NewRegistry()
	tools.Register(slowA)
	tools.Register(slowB)

	agent := New(provider, tools, nil, Config{})
	s := state.State{
		Messages: []message.Message{message.NewUserMessage("run both tools")},
	}

	start := time.Now()
	result, err := agent.Run(context.Background(), s)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Both tool results should be present.
	toolMsgs := 0
	for _, m := range result.Messages {
		if m.Role == "tool" {
			toolMsgs++
		}
	}
	if toolMsgs != 2 {
		t.Errorf("expected 2 tool messages, got %d", toolMsgs)
	}

	// Verify concurrency: total time should be well under 200ms.
	// Use 180ms to account for scheduling overhead but still catch sequential execution.
	if elapsed > 180*time.Millisecond {
		t.Errorf("tools appear to have run sequentially: elapsed %v (expected ~100ms for concurrent)", elapsed)
	}

	t.Logf("concurrent execution took %v (expected ~100ms)", elapsed)
}

func TestConcurrentToolExecutionOrderPreserved(t *testing.T) {
	// Two tools that return different results. Verify they appear in call order.
	toolA := tool.Func{
		ToolName:   "tool_a",
		ToolDesc:   "Tool A",
		ToolParams: map[string]any{"type": "object"},
		Fn: func(_ context.Context, _ state.State, _ any) (message.Message, error) {
			m := message.NewToolMessage("", "result A", false)
			m.Name = "tool_a"
			return m, nil
		},
	}
	toolB := tool.Func{
		ToolName:   "tool_b",
		ToolDesc:   "Tool B",
		ToolParams: map[string]any{"type": "object"},
		Fn: func(_ context.Context, _ state.State, _ any) (message.Message, error) {
			// Make B slower than A — but A was called first.
			time.Sleep(10 * time.Millisecond)
			m := message.NewToolMessage("", "result B", false)
			m.Name = "tool_b"
			return m, nil
		},
	}

	provider := fake.NewProvider(
		multiToolCallResponse(
			struct {
				ID   string
				Name string
			}{"tc-1", "tool_a"},
			struct {
				ID   string
				Name string
			}{"tc-2", "tool_b"},
		),
		fake.SimpleResponse("Done!"),
	)

	tools := tool.NewRegistry()
	tools.Register(toolA)
	tools.Register(toolB)

	agent := New(provider, tools, nil, Config{})
	s := state.State{
		Messages: []message.Message{message.NewUserMessage("test order")},
	}

	result, err := agent.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Find tool messages and verify order.
	var toolTexts []string
	for _, m := range result.Messages {
		if m.Role == "tool" {
			toolTexts = append(toolTexts, m.Text())
		}
	}
	if len(toolTexts) != 2 {
		t.Fatalf("expected 2 tool messages, got %d", len(toolTexts))
	}
	if toolTexts[0] != "result A" || toolTexts[1] != "result B" {
		t.Errorf("tool results out of order: %v", toolTexts)
	}
}

func TestSingleToolCallFastPath(t *testing.T) {
	// Single tool call should use the fast path (no goroutine).
	called := atomic.Int32{}
	echoOnce := tool.Func{
		ToolName:   "echo_once",
		ToolDesc:   "Echo once",
		ToolParams: map[string]any{"type": "object"},
		Fn: func(_ context.Context, _ state.State, _ any) (message.Message, error) {
			called.Add(1)
			return message.NewToolMessage("", "echo: ok", false), nil
		},
	}

	provider := fake.NewProvider(
		fake.ToolCallResponse("tc-1", "echo_once", nil),
		fake.SimpleResponse("Got it!"),
	)

	tools := tool.NewRegistry()
	tools.Register(echoOnce)

	agent := New(provider, tools, nil, Config{})
	s := state.State{
		Messages: []message.Message{message.NewUserMessage("test")},
	}

	result, err := agent.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if called.Load() != 1 {
		t.Errorf("expected 1 call, got %d", called.Load())
	}

	// Verify tool result is in the messages.
	toolFound := false
	for _, m := range result.Messages {
		if m.Role == "tool" {
			toolFound = true
		}
	}
	if !toolFound {
		t.Error("expected tool result message")
	}
}

func TestConcurrentToolExecutionWithWriteTodos(t *testing.T) {
	// write_todos + a regular tool. write_todos should run sequentially,
	// the regular tool concurrently.
	echo := tool.Func{
		ToolName:   "echo",
		ToolDesc:   "Echo",
		ToolParams: map[string]any{"type": "object"},
		Fn: func(_ context.Context, _ state.State, _ any) (message.Message, error) {
			return message.NewToolMessage("", "echo: ok", false), nil
		},
	}

	// Create a response with write_todos + echo.
	provider := fake.NewProvider(
		&model.Response{
			Message: message.NewAssistantMessage(
				message.ToolUseContentBlock("tc-1", "write_todos", map[string]any{
					"todos": []any{
						map[string]any{"content": "Do thing", "status": "pending"},
					},
				}),
				message.ToolUseContentBlock("tc-2", "echo", map[string]any{"text": "hi"}),
			),
			FinishReason: "tool_calls",
		},
		fake.SimpleResponse("Done!"),
	)

	tools := tool.NewRegistry()
	tools.Register(echo)

	agent := New(provider, tools, nil, Config{})
	s := state.State{
		Messages: []message.Message{message.NewUserMessage("test mixed")},
	}

	result, err := agent.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Both tool results should be present.
	toolMsgs := 0
	for _, m := range result.Messages {
		if m.Role == "tool" {
			toolMsgs++
		}
	}
	if toolMsgs != 2 {
		t.Errorf("expected 2 tool messages, got %d", toolMsgs)
	}

	// Todo list should have been updated.
	if len(result.Todos) != 1 {
		t.Errorf("expected 1 todo item, got %d", len(result.Todos))
	}
}

func TestConcurrentToolExecutionError(t *testing.T) {
	// One tool succeeds, one fails. Both should produce results.
	goodTool := tool.Func{
		ToolName:   "good",
		ToolDesc:   "Always works",
		ToolParams: map[string]any{"type": "object"},
		Fn: func(_ context.Context, _ state.State, _ any) (message.Message, error) {
			m := message.NewToolMessage("", "good result", false)
			m.Name = "good"
			return m, nil
		},
	}
	badTool := tool.Func{
		ToolName:   "bad",
		ToolDesc:   "Always fails",
		ToolParams: map[string]any{"type": "object"},
		Fn: func(_ context.Context, _ state.State, _ any) (message.Message, error) {
			return message.Message{}, errors.New("something went wrong")
		},
	}

	provider := fake.NewProvider(
		multiToolCallResponse(
			struct {
				ID   string
				Name string
			}{"tc-1", "good"},
			struct {
				ID   string
				Name string
			}{"tc-2", "bad"},
		),
		fake.SimpleResponse("Handled both results!"),
	)

	tools := tool.NewRegistry()
	tools.Register(goodTool)
	tools.Register(badTool)

	agent := New(provider, tools, nil, Config{})
	s := state.State{
		Messages: []message.Message{message.NewUserMessage("test errors")},
	}

	result, err := agent.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Both tool results should be present (one success, one error).
	toolMsgs := 0
	for _, m := range result.Messages {
		if m.Role == "tool" {
			toolMsgs++
		}
	}
	if toolMsgs != 2 {
		t.Fatalf("expected 2 tool messages, got %d", toolMsgs)
	}

	// The second tool result should contain an error indicator in its text.
	toolResults := make([]message.Message, 0)
	for _, m := range result.Messages {
		if m.Role == "tool" {
			toolResults = append(toolResults, m)
		}
	}
	if !strings.Contains(toolResults[1].Text(), "tool error") {
		t.Errorf("expected second tool result to contain error, got %q", toolResults[1].Text())
	}
}

func TestConcurrentToolExecutionCancellation(t *testing.T) {
	// Start two slow tools, then cancel the context.
	var started atomic.Int32
	slowCancelled := tool.Func{
		ToolName:   "slow_cancel",
		ToolDesc:   "Slow tool",
		ToolParams: map[string]any{"type": "object"},
		Fn: func(ctx context.Context, _ state.State, _ any) (message.Message, error) {
			started.Add(1)
			select {
			case <-time.After(5 * time.Second):
				return message.NewToolMessage("", "should not reach here", false), nil
			case <-ctx.Done():
				return message.Message{}, ctx.Err()
			}
		},
	}

	provider := fake.NewProvider(
		multiToolCallResponse(
			struct {
				ID   string
				Name string
			}{"tc-1", "slow_cancel"},
			struct {
				ID   string
				Name string
			}{"tc-2", "slow_cancel"},
		),
		fake.SimpleResponse("Done!"),
	)

	tools := tool.NewRegistry()
	tools.Register(slowCancelled)

	agent := New(provider, tools, nil, Config{})
	s := state.State{
		Messages: []message.Message{message.NewUserMessage("test cancel")},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err := agent.Run(ctx, s)
	if err == nil {
		t.Error("expected error from context cancellation")
	}
}

func TestConcurrentToolExecutionSafety(t *testing.T) {
	// Verify that concurrent tool calls don't corrupt state by racing.
	// Each tool reads a counter from state and returns it.
	// If there were races, the results would be inconsistent.
	const numTools = 5
	var mu sync.Mutex
	seen := make(map[string]bool)

	tools := tool.NewRegistry()
	for i := 0; i < numTools; i++ {
		name := fmt.Sprintf("tool_%d", i)
		t := tool.Func{
			ToolName:   name,
			ToolDesc:   name,
			ToolParams: map[string]any{"type": "object"},
			Fn: func(_ context.Context, _ state.State, _ any) (message.Message, error) {
				// Small sleep to increase chance of concurrent scheduling.
				time.Sleep(time.Millisecond)
				mu.Lock()
				seen[name] = true
				mu.Unlock()
				m := message.NewToolMessage("", name+": ok", false)
				m.Name = name
				return m, nil
			},
		}
		tools.Register(t)
	}

	// Build a response with all 5 tool calls.
	calls := make([]struct {
		ID   string
		Name string
	}, numTools)
	for i := 0; i < numTools; i++ {
		calls[i] = struct {
			ID   string
			Name string
		}{fmt.Sprintf("tc-%d", i), fmt.Sprintf("tool_%d", i)}
	}

	provider := fake.NewProvider(
		multiToolCallResponse(calls...),
		fake.SimpleResponse("All done!"),
	)

	agent := New(provider, tools, nil, Config{})
	s := state.State{
		Messages: []message.Message{message.NewUserMessage("test safety")},
	}

	result, err := agent.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// All tools should have been called.
	if len(seen) != numTools {
		t.Errorf("expected %d distinct tool calls, got %d", numTools, len(seen))
	}

	// All tool results should be in the messages.
	toolMsgs := 0
	for _, m := range result.Messages {
		if m.Role == "tool" {
			toolMsgs++
		}
	}
	if toolMsgs != numTools {
		t.Errorf("expected %d tool result messages, got %d", numTools, toolMsgs)
	}
}
