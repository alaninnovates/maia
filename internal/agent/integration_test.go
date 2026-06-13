package agent

import (
	"context"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/middleware/dynamiccontext"
	mwtitle "github.com/alaninnovates/maia/internal/middleware/title"
	"github.com/alaninnovates/maia/internal/model/fake"
	"github.com/alaninnovates/maia/internal/tool"
)

// noopMemoryProvider returns empty memory.
type noopMemoryProvider struct{}

func (noopMemoryProvider) GetMemoryContext(_ context.Context, _, _ string) string { return "" }

func TestAgentWithDynamicContextAndTitle(t *testing.T) {
	// Fake provider returns a text response.
	provider := fake.NewProvider(
		fake.SimpleResponse("I can help with that!"),
	)

	// Set up tools and hooks.
	tools := tool.NewRegistry()

	dynamicCtx := dynamiccontext.New(dynamiccontext.DefaultConfig(), noopMemoryProvider{})
	titleMw := mwtitle.New(mwtitle.DefaultConfig(), nil) // nil provider = local fallback

	agent := New(provider, tools, hook.List{dynamicCtx, titleMw}, Config{})

	s := state.State{
		Messages: []message.Message{message.NewUserMessage("Hello")},
	}

	result, err := agent.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have: system-reminder + user + assistant.
	// The dynamic context middleware injects before the first user message.
	if len(result.Messages) < 2 {
		t.Fatalf("expected at least 2 messages, got %d", len(result.Messages))
	}

	// Title should be set by the title middleware.
	if result.Title == "" {
		t.Fatal("expected title to be set by title middleware")
	}
	if result.Title != "Hello" {
		t.Fatalf("expected fallback title 'Hello', got %q", result.Title)
	}

	// Check that the system-reminder was injected.
	hasSystemReminder := false
	for _, m := range result.Messages {
		if m.Role == "system" {
			v, _ := m.GetAdditional(dynamiccontext.ReminderKey, false).(bool)
			if v {
				hasSystemReminder = true
				break
			}
		}
	}
	if !hasSystemReminder {
		t.Fatal("expected system-reminder to be injected by dynamic context middleware")
	}
}

func TestAgentWithAllMiddlewareReActLoop(t *testing.T) {
	// Model first calls a tool, then responds with text.
	provider := fake.NewProvider(
		fake.ToolCallResponse("tc-1", "echo", map[string]any{"text": "hi"}),
		fake.SimpleResponse("Done!"),
	)

	tools := tool.NewRegistry()
	tools.Register(tool.Func{
		ToolName:   "echo",
		ToolDesc:   "Echoes back",
		Fn:         func(_ context.Context, _ state.State, _ any) (message.Message, error) { return message.NewToolMessage("", "echo: ok", false), nil },
	})

	dynamicCtx := dynamiccontext.New(dynamiccontext.DefaultConfig(), noopMemoryProvider{})
	titleMw := mwtitle.New(mwtitle.DefaultConfig(), nil)

	agent := New(provider, tools, hook.List{dynamicCtx, titleMw}, Config{})

	s := state.State{
		Messages: []message.Message{message.NewUserMessage("Use the echo tool")},
	}

	result, err := agent.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Title should be set.
	if result.Title == "" {
		t.Fatal("expected title to be set")
	}

	// Last message should be the final assistant response.
	last := result.LastMessage()
	if last == nil {
		t.Fatal("expected non-nil last message")
	}
	if last.Role != "assistant" {
		t.Fatalf("expected last message role 'assistant', got %q", last.Role)
	}
}
