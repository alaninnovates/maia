package safetyfinish

import (
	"context"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
)

func TestAfterModelNoToolCalls(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	resp := message.NewAssistantTextMessage("hello")

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update != nil {
		t.Error("expected nil update for message without tool calls")
	}
}

func TestAfterModelNormalFinish(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	resp := message.NewAssistantMessage(
		message.TextBlock("let me check"),
		message.ToolUseContentBlock("call-1", "read_file", nil),
	)
	resp = resp.SetAdditional("finish_reason", "tool_calls")

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update != nil {
		t.Error("expected nil update for normal finish_reason")
	}
}

func TestAfterModelContentFilter(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	resp := message.NewAssistantMessage(
		message.TextBlock("some text"),
		message.ToolUseContentBlock("call-1", "write_file", map[string]any{"path": "/tmp/a"}),
	)
	resp = resp.SetAdditional("finish_reason", "content_filter")

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update == nil {
		t.Fatal("expected update for content_filter finish reason with tool calls")
	}

	// The replacement message should not have tool calls.
	if len(update.Messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(update.Messages))
	}
	replacement := update.Messages[0]
	if replacement.HasToolCalls() {
		t.Error("replacement message should not have tool calls")
	}
	if replacement.ID != resp.ID {
		t.Error("replacement should preserve original message ID")
	}

	// Check safety_termination metadata.
	st, ok := replacement.AdditionalKV["safety_termination"].(map[string]any)
	if !ok {
		t.Fatal("expected safety_termination in additional_kwargs")
	}
	if st["reason_value"] != "content_filter" {
		t.Errorf("reason_value = %v, want content_filter", st["reason_value"])
	}
}

func TestAfterModelRefusal(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	resp := message.NewAssistantMessage(
		message.ToolUseContentBlock("call-1", "shell", nil),
	)
	resp = resp.SetAdditional("finish_reason", "refusal")

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update == nil {
		t.Fatal("expected update for refusal finish reason")
	}
	if update.Messages[0].HasToolCalls() {
		t.Error("replacement should not have tool calls")
	}
}

func TestAfterModelNoFinishReason(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	resp := message.NewAssistantMessage(
		message.ToolUseContentBlock("call-1", "shell", nil),
	)
	// No finish_reason set.

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update != nil {
		t.Error("expected nil update when no finish_reason is set")
	}
}

func TestCustomFinishReasons(t *testing.T) {
	cfg := DefaultConfig()
	cfg.FinishReasons = []string{"custom_safety"}
	m := New(cfg)

	s := state.State{}
	resp := message.NewAssistantMessage(
		message.ToolUseContentBlock("call-1", "shell", nil),
	)
	resp = resp.SetAdditional("finish_reason", "custom_safety")

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update == nil {
		t.Fatal("expected update for custom safety finish reason")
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
	if m.HookName() != "safety_finish_reason" {
		t.Errorf("HookName() = %q", m.HookName())
	}
}
