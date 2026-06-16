package sandboxaudit

import (
	"context"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
)

func TestHookName(t *testing.T) {
	m := New(DefaultConfig())
	if m.HookName() != "sandbox_audit" {
		t.Errorf("HookName() = %q, want sandbox_audit", m.HookName())
	}
}

func TestEnabled(t *testing.T) {
	m := New(Config{Enabled: true})
	if !m.Enabled(context.Background()) {
		t.Error("should be enabled")
	}
}

func TestIsSandboxTool(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{"shell", true},
		{"read_file", true},
		{"write_file", true},
		{"list_files", true},
		{"present_files", true},
		{"web_search", false},
		{"delegate_task", false},
	}
	for _, tc := range tests {
		got := isSandboxTool(tc.name)
		if got != tc.want {
			t.Errorf("isSandboxTool(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestWrapToolCallPassesThrough(t *testing.T) {
	m := New(Config{Enabled: true})
	call := message.ToolUseBlock{ID: "call-1", Name: "shell", Input: map[string]any{"command": "ls"}}
	result, err := m.WrapToolCall(context.Background(), state.State{}, call, func(ctx context.Context, s state.State, c message.ToolUseBlock) (message.Message, error) {
		return message.NewToolMessage(c.ID, "file1.txt\nfile2.txt", false), nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Text() != "file1.txt\nfile2.txt" {
		t.Errorf("result = %q, want file list", result.Text())
	}
}

func TestWrapToolCallNonSandbox(t *testing.T) {
	m := New(Config{Enabled: true})
	call := message.ToolUseBlock{ID: "call-2", Name: "web_search", Input: map[string]any{"query": "test"}}
	result, err := m.WrapToolCall(context.Background(), state.State{}, call, func(ctx context.Context, s state.State, c message.ToolUseBlock) (message.Message, error) {
		return message.NewToolMessage(c.ID, "search results", false), nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Text() != "search results" {
		t.Errorf("result = %q, want search results", result.Text())
	}
}

func TestInputKeys(t *testing.T) {
	input := map[string]any{"command": "ls", "timeout": 30}
	keys := inputKeys(input)
	if len(keys) != 2 {
		t.Errorf("expected 2 keys, got %d", len(keys))
	}

	keys2 := inputKeys("not a map")
	if keys2 != nil {
		t.Errorf("expected nil for non-map input, got %v", keys2)
	}
}
