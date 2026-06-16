package danglingtoolcall

import (
	"context"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

func TestRepairMessagesNoDangling(t *testing.T) {
	userMsg := message.NewUserMessage("hello")
	asstMsg := message.NewAssistantMessage(
		message.TextBlock("thinking..."),
		message.ToolUseContentBlock("call-1", "read_file", map[string]any{"path": "/tmp/a"}),
	)
	toolMsg := message.NewToolMessage("call-1", "file contents", false)

	msgs := []message.Message{userMsg, asstMsg, toolMsg}
	result := repairMessages(msgs)
	if result != nil {
		t.Error("expected nil for non-dangling messages")
	}
}

func TestRepairMessagesDangling(t *testing.T) {
	userMsg := message.NewUserMessage("hello")
	asstMsg := message.NewAssistantMessage(
		message.ToolUseContentBlock("call-1", "read_file", map[string]any{"path": "/tmp/a"}),
		message.ToolUseContentBlock("call-2", "shell", map[string]any{"command": "ls"}),
	)

	msgs := []message.Message{userMsg, asstMsg}
	result := repairMessages(msgs)
	if result == nil {
		t.Fatal("expected patched messages for dangling tool calls")
	}

	// Should have: user, assistant, synthetic-tool-1, synthetic-tool-2
	if len(result) != 4 {
		t.Fatalf("expected 4 messages, got %d", len(result))
	}

	// Verify the synthetic messages.
	if result[2].Role != "tool" {
		t.Errorf("message 2 role = %q, want tool", result[2].Role)
	}
	if result[2].ToolCallID != "call-1" {
		t.Errorf("message 2 ToolCallID = %q, want call-1", result[2].ToolCallID)
	}
	if result[3].ToolCallID != "call-2" {
		t.Errorf("message 3 ToolCallID = %q, want call-2", result[3].ToolCallID)
	}

	// Verify error flag is set.
	isErr, _ := result[2].AdditionalKV["is_error"].(bool)
	if !isErr {
		t.Error("expected is_error=true on synthetic tool message")
	}
}

func TestRepairMessagesPartialDangling(t *testing.T) {
	userMsg := message.NewUserMessage("hello")
	asstMsg := message.NewAssistantMessage(
		message.ToolUseContentBlock("call-1", "read_file", nil),
		message.ToolUseContentBlock("call-2", "shell", nil),
	)
	// Only call-1 has a result; call-2 is dangling.
	toolMsg := message.NewToolMessage("call-1", "contents", false)

	msgs := []message.Message{userMsg, asstMsg, toolMsg}
	result := repairMessages(msgs)
	if result == nil {
		t.Fatal("expected patched messages for partially dangling tool calls")
	}

	// Should have: user, assistant, tool-1 (existing), synthetic-tool-2
	if len(result) != 4 {
		t.Fatalf("expected 4 messages, got %d", len(result))
	}
	if result[3].ToolCallID != "call-2" {
		t.Errorf("message 3 ToolCallID = %q, want call-2", result[3].ToolCallID)
	}
}

func TestRepairMessagesMultipleAssistants(t *testing.T) {
	userMsg := message.NewUserMessage("hello")
	asst1 := message.NewAssistantMessage(
		message.ToolUseContentBlock("call-1", "read_file", nil),
	)
	tool1 := message.NewToolMessage("call-1", "contents", false)
	asst2 := message.NewAssistantMessage(
		message.ToolUseContentBlock("call-2", "shell", nil),
	)
	// call-2 is dangling.

	msgs := []message.Message{userMsg, asst1, tool1, asst2}
	result := repairMessages(msgs)
	if result == nil {
		t.Fatal("expected patched messages")
	}

	// Should have: user, assistant1, tool-1, assistant2, synthetic-tool-2
	if len(result) != 5 {
		t.Fatalf("expected 5 messages, got %d", len(result))
	}
	if result[4].ToolCallID != "call-2" {
		t.Errorf("last message ToolCallID = %q, want call-2", result[4].ToolCallID)
	}
}

func TestRepairMessagesEmpty(t *testing.T) {
	result := repairMessages(nil)
	if result != nil {
		t.Error("expected nil for empty messages")
	}
}

func TestWrapModelCallNoRepair(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	req := &model.Request{
		Messages: []message.Message{
			message.NewUserMessage("hello"),
			message.NewAssistantTextMessage("hi there"),
		},
	}

	var called bool
	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		called = true
		return &model.Response{Message: message.NewAssistantTextMessage("ok")}, nil
	}

	resp, err := m.WrapModelCall(context.Background(), s, req, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !called {
		t.Error("next should have been called")
	}
	if resp == nil {
		t.Fatal("expected response")
	}

	// Request messages should be unchanged.
	if len(req.Messages) != 2 {
		t.Errorf("original request should not be modified, got %d messages", len(req.Messages))
	}
}

func TestWrapModelCallWithRepair(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	req := &model.Request{
		Messages: []message.Message{
			message.NewUserMessage("hello"),
			message.NewAssistantMessage(
				message.ToolUseContentBlock("call-1", "read_file", nil),
			),
		},
	}

	var receivedReq *model.Request
	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		receivedReq = req
		return &model.Response{Message: message.NewAssistantTextMessage("ok")}, nil
	}

	resp, err := m.WrapModelCall(context.Background(), s, req, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp == nil {
		t.Fatal("expected response")
	}

	// The patched request should have 3 messages (user, assistant, synthetic tool).
	if len(receivedReq.Messages) != 3 {
		t.Fatalf("expected 3 messages in patched request, got %d", len(receivedReq.Messages))
	}
	if receivedReq.Messages[2].Role != "tool" {
		t.Errorf("patched message role = %q, want tool", receivedReq.Messages[2].Role)
	}

	// Original request should be unchanged.
	if len(req.Messages) != 2 {
		t.Error("original request should not be modified")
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
	if m.HookName() != "dangling_tool_call" {
		t.Errorf("HookName() = %q", m.HookName())
	}
}
