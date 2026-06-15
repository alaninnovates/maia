package clarification

import (
	"context"
	"strings"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
)

func TestWrapToolCallNotClarification(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	call := message.ToolUseBlock{
		ID:   "call-1",
		Name: "read_file",
		Input: map[string]any{"path": "/tmp/a"},
	}

	next := func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error) {
		return message.NewToolMessage(call.ID, "file contents", false), nil
	}

	result, err := m.WrapToolCall(context.Background(), s, call, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.ToolCallID != "call-1" {
		t.Errorf("ToolCallID = %q, want call-1", result.ToolCallID)
	}
	if result.Text() != "file contents" {
		t.Errorf("result should pass through to next handler")
	}
}

func TestWrapToolCallClarification(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	call := message.ToolUseBlock{
		ID:   "call-1",
		Name: "ask_clarification",
		Input: map[string]any{
			"question":           "Which framework do you prefer?",
			"clarification_type": "approach_choice",
			"options":            []any{"React", "Vue", "Angular"},
		},
	}

	next := func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error) {
		t.Fatal("next should not be called for clarification")
		return message.Message{}, nil
	}

	result, err := m.WrapToolCall(context.Background(), s, call, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.ToolCallID != "call-1" {
		t.Errorf("ToolCallID = %q, want call-1", result.ToolCallID)
	}
	text := result.Text()
	if !strings.Contains(text, "Which framework") {
		t.Errorf("result should contain question, got %q", text)
	}
	if !strings.Contains(text, "React") {
		t.Errorf("result should contain options, got %q", text)
	}
}

func TestWrapToolCallClarificationWithOnlyQuestion(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	call := message.ToolUseBlock{
		ID:   "call-2",
		Name: "ask_clarification",
		Input: map[string]any{
			"question": "What should I do next?",
		},
	}

	next := func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error) {
		return message.Message{}, nil
	}

	result, err := m.WrapToolCall(context.Background(), s, call, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	text := result.Text()
	if !strings.Contains(text, "What should I do next?") {
		t.Errorf("result should contain question, got %q", text)
	}
}

func TestWrapToolCallClarificationMissingQuestion(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	call := message.ToolUseBlock{
		ID:   "call-3",
		Name: "ask_clarification",
		Input: map[string]any{
			"clarification_type": "missing_info",
		},
	}

	next := func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error) {
		return message.Message{}, nil
	}

	result, err := m.WrapToolCall(context.Background(), s, call, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result.Text(), "Error") {
		t.Errorf("expected error for missing question, got %q", result.Text())
	}
}

func TestWrapToolCallInvalidInput(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	call := message.ToolUseBlock{
		ID:    "call-4",
		Name:  "ask_clarification",
		Input: "not a map",
	}

	next := func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error) {
		return message.Message{}, nil
	}

	result, err := m.WrapToolCall(context.Background(), s, call, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result.Text(), "Error") {
		t.Errorf("expected error for invalid input, got %q", result.Text())
	}
}

func TestFormatClarificationMessage(t *testing.T) {
	tests := []struct {
		name     string
		question string
		type_    string
		context  string
		options  []any
		wantIcon string
	}{
		{"missing_info", "What is X?", "missing_info", "", nil, "❓"},
		{"ambiguous", "Which one?", "ambiguous_requirement", "", nil, "🤔"},
		{"approach_choice", "React or Vue?", "approach_choice", "", []any{"React", "Vue"}, "🔀"},
		{"risk", "Is this safe?", "risk_confirmation", "Production deploy", nil, "⚠️"},
		{"suggestion", "Try this?", "suggestion", "", nil, "💡"},
		{"unknown_type", "What?", "unknown", "", nil, "❓"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := map[string]any{"options": tt.options}
			result := formatClarificationMessage(tt.question, tt.type_, tt.context, args)
			if !strings.Contains(result, tt.wantIcon) {
				t.Errorf("expected icon %q in %q", tt.wantIcon, result)
			}
			if !strings.Contains(result, tt.question) {
				t.Errorf("expected question in %q", result)
			}
		})
	}
}

func TestFormatClarificationMessageWithContext(t *testing.T) {
	result := formatClarificationMessage("Which framework?", "approach_choice", "Building a dashboard", nil)
	if !strings.Contains(result, "Building a dashboard") {
		t.Errorf("expected context in result, got %q", result)
	}
	if !strings.Contains(result, "Which framework?") {
		t.Errorf("expected question in result, got %q", result)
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
	if m.HookName() != "clarification" {
		t.Errorf("HookName() = %q", m.HookName())
	}
}
