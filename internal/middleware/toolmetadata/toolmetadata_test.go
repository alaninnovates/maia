package toolmetadata

import (
	"context"
	"testing"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
)

func TestHookName(t *testing.T) {
	m := New(DefaultConfig())
	if m.HookName() != "tool_call_metadata" {
		t.Errorf("HookName() = %q, want tool_call_metadata", m.HookName())
	}
}

func TestEnabled(t *testing.T) {
	m := New(Config{Enabled: true})
	if !m.Enabled(context.Background()) {
		t.Error("should be enabled")
	}
}

func TestWrapToolCallFast(t *testing.T) {
	m := New(Config{Enabled: true})
	call := message.ToolUseBlock{ID: "call-1", Name: "shell"}
	result, err := m.WrapToolCall(context.Background(), state.State{}, call, func(ctx context.Context, s state.State, c message.ToolUseBlock) (message.Message, error) {
		return message.NewToolMessage(c.ID, "command output", false), nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Fast execution (< 100ms) should not add metadata prefix.
	if result.Text() != "command output" {
		t.Errorf("fast execution should not add prefix, got %q", result.Text())
	}
}

func TestStartsWithMeta(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{"[Tool: shell] output", true},
		{"plain output", false},
		{"", false},
	}
	for _, tc := range tests {
		got := startsWithMeta(tc.input)
		if got != tc.want {
			t.Errorf("startsWithMeta(%q) = %v, want %v", tc.input, got, tc.want)
		}
	}
}

func TestWrapToolCallSlow(t *testing.T) {
	m := New(Config{Enabled: true})
	call := message.ToolUseBlock{ID: "call-2", Name: "shell"}
	result, err := m.WrapToolCall(context.Background(), state.State{}, call, func(ctx context.Context, s state.State, c message.ToolUseBlock) (message.Message, error) {
		time.Sleep(150 * time.Millisecond) // slow execution
		return message.NewToolMessage(c.ID, "slow command output", false), nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	text := result.Text()
	if text == "slow command output" {
		t.Error("slow execution should add metadata prefix")
	}
}
