package toolbudget

import (
	"context"
	"strings"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
)

func TestWrapToolCallSmallOutput(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxChars = 100
	m := New(cfg)
	call := message.ToolUseBlock{ID: "tc-1", Name: "shell", Input: map[string]any{"command": "echo hi"}}

	next := hook.ToolFunc(func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error) {
		return message.NewToolMessage(call.ID, "hi", false), nil
	})

	result, err := m.WrapToolCall(context.Background(), state.State{}, call, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Text() != "hi" {
		t.Errorf("result = %q, want %q", result.Text(), "hi")
	}
}

func TestWrapToolCallLargeOutput(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxChars = 500
	cfg.HeadChars = 200
	cfg.TailChars = 100
	m := New(cfg)
	call := message.ToolUseBlock{ID: "tc-1", Name: "shell", Input: map[string]any{"command": "cat bigfile"}}

	bigOutput := makeLongString(2000)

	next := hook.ToolFunc(func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error) {
		return message.NewToolMessage(call.ID, bigOutput, false), nil
	})

	result, err := m.WrapToolCall(context.Background(), state.State{}, call, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Result should be truncated.
	if len(result.Text()) >= len(bigOutput) {
		t.Errorf("expected truncated output, got %d chars (original: %d)", len(result.Text()), len(bigOutput))
	}
	// Should contain the omission marker.
	if !strings.Contains(result.Text(), "omitted") {
		t.Error("expected omission marker in truncated output")
	}
	// Should start with the head.
	if !strings.HasPrefix(result.Text(), bigOutput[:100]) {
		t.Error("expected head to be preserved")
	}
}

func TestWrapToolCallDisabled(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = false
	cfg.MaxChars = 10
	m := New(cfg)
	call := message.ToolUseBlock{ID: "tc-1", Name: "shell", Input: nil}

	bigOutput := makeLongString(1000)

	next := hook.ToolFunc(func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error) {
		return message.NewToolMessage(call.ID, bigOutput, false), nil
	})

	result, err := m.WrapToolCall(context.Background(), state.State{}, call, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Should not truncate when disabled.
	if result.Text() != bigOutput {
		t.Error("expected no truncation when disabled")
	}
}

func TestWrapToolCallZeroMaxChars(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxChars = 0
	m := New(cfg)
	call := message.ToolUseBlock{ID: "tc-1", Name: "shell", Input: nil}

	bigOutput := makeLongString(1000)

	next := hook.ToolFunc(func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error) {
		return message.NewToolMessage(call.ID, bigOutput, false), nil
	})

	result, err := m.WrapToolCall(context.Background(), state.State{}, call, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Text() != bigOutput {
		t.Error("expected no truncation with MaxChars=0")
	}
}

func TestTruncate(t *testing.T) {
	cfg := Config{MaxChars: 100, HeadChars: 50, TailChars: 30}
	m := New(cfg)

	content := makeLongString(200)
	result := m.truncate(content, "test_tool")
	if len(result) >= len(content) {
		t.Error("expected truncation")
	}
	if !strings.Contains(result, "omitted") {
		t.Error("expected omission marker")
	}
}

func TestSnapToLineBoundary(t *testing.T) {
	text := "hello\nworld\nfoo\nbar"
	// Position at "world" (7) should snap to after \n (6).
	pos := snapToLineBoundary(text, 8)
	if pos != 6 {
		t.Errorf("snapToLineBoundary(8) = %d, want 6", pos)
	}
	// Position at start should stay.
	pos = snapToLineBoundary(text, 0)
	if pos != 0 {
		t.Errorf("snapToLineBoundary(0) = %d, want 0", pos)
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
	if m.HookName() != "tool_output_budget" {
		t.Errorf("HookName() = %q", m.HookName())
	}
}

func makeLongString(n int) string {
	var sb strings.Builder
	for i := 0; i < n; i++ {
		sb.WriteByte('a' + byte(i%26))
	}
	return sb.String()
}
