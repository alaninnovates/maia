package toolerror

import (
	"context"
	"fmt"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
)

func TestWrapToolCallSuccess(t *testing.T) {
	m := New(DefaultConfig())
	call := message.ToolUseBlock{ID: "tc-1", Name: "read_file", Input: map[string]any{"path": "/tmp/test"}}

	next := hook.ToolFunc(func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error) {
		return message.NewToolMessage(call.ID, "file contents here", false), nil
	})

	result, err := m.WrapToolCall(context.Background(), state.State{}, call, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Text() != "file contents here" {
		t.Errorf("result = %q", result.Text())
	}
}

func TestWrapToolCallError(t *testing.T) {
	m := New(DefaultConfig())
	call := message.ToolUseBlock{ID: "tc-1", Name: "shell", Input: map[string]any{"command": "bad"}}

	next := hook.ToolFunc(func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error) {
		return message.Message{}, fmt.Errorf("command not found")
	})

	result, err := m.WrapToolCall(context.Background(), state.State{}, call, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Should return an error tool message, not propagate the error.
	if result.Text() == "" {
		t.Error("expected error message")
	}
	if !contains(result.Text(), "Error:") {
		t.Errorf("expected error prefix, got %q", result.Text())
	}
	if !contains(result.Text(), "shell") {
		t.Errorf("expected tool name in message, got %q", result.Text())
	}
}

func TestWrapToolCallPanic(t *testing.T) {
	m := New(DefaultConfig())
	call := message.ToolUseBlock{ID: "tc-1", Name: "crashy_tool", Input: nil}

	next := hook.ToolFunc(func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error) {
		panic("unexpected panic!")
	})

	result, err := m.WrapToolCall(context.Background(), state.State{}, call, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !contains(result.Text(), "panic") {
		t.Errorf("expected panic message, got %q", result.Text())
	}
}

func TestWrapToolCallLongErrorTruncated(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxDetailLen = 50
	m := New(cfg)
	call := message.ToolUseBlock{ID: "tc-1", Name: "tool", Input: nil}

	longErr := fmt.Errorf("%s", makeLongString(1000))

	next := hook.ToolFunc(func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error) {
		return message.Message{}, longErr
	})

	result, _ := m.WrapToolCall(context.Background(), state.State{}, call, next)
	// The error detail should be truncated.
	if len(result.Text()) > 200 {
		t.Errorf("error message too long: %d chars", len(result.Text()))
	}
}

func TestDisabled(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = false
	m := New(cfg)
	if m.Enabled(context.Background()) {
		t.Error("should be disabled")
	}
}

func TestHookName(t *testing.T) {
	m := New(DefaultConfig())
	if m.HookName() != "tool_error_handling" {
		t.Errorf("HookName() = %q", m.HookName())
	}
}

func makeLongString(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = 'a' + byte(i%26)
	}
	return string(b)
}

func contains(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
