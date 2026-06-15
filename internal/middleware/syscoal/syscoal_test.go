package syscoal

import (
	"context"
	"strings"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

func TestCoalesceNoSystemMessages(t *testing.T) {
	req := &model.Request{
		System:   "You are a helpful assistant.",
		Messages: []message.Message{message.NewUserMessage("hello")},
	}

	result := coalesceRequest(req)
	if result != req {
		t.Error("should return same request when no system messages in conversation")
	}
}

func TestCoalesceWithSystemMessages(t *testing.T) {
	req := &model.Request{
		System: "You are a helpful assistant.",
		Messages: []message.Message{
			message.NewSystemMessage("Current date: 2025-01-01"),
			message.NewUserMessage("hello"),
			message.NewSystemMessage("Reminder: check todo list"),
			message.NewAssistantTextMessage("hi there"),
		},
	}

	result := coalesceRequest(req)

	// System prompt should contain both the original and the coalesced parts.
	if !strings.Contains(result.System, "You are a helpful assistant.") {
		t.Error("merged system should contain original system prompt")
	}
	if !strings.Contains(result.System, "Current date: 2025-01-01") {
		t.Error("merged system should contain first system message")
	}
	if !strings.Contains(result.System, "Reminder: check todo list") {
		t.Error("merged system should contain second system message")
	}

	// Non-system messages should be preserved in order.
	if len(result.Messages) != 2 {
		t.Fatalf("expected 2 non-system messages, got %d", len(result.Messages))
	}
	if result.Messages[0].Role != "user" {
		t.Errorf("message 0 role = %q, want user", result.Messages[0].Role)
	}
	if result.Messages[1].Role != "assistant" {
		t.Errorf("message 1 role = %q, want assistant", result.Messages[1].Role)
	}
}

func TestCoalesceNoExistingSystemPrompt(t *testing.T) {
	req := &model.Request{
		System: "",
		Messages: []message.Message{
			message.NewSystemMessage("Current date: 2025-01-01"),
			message.NewUserMessage("hello"),
		},
	}

	result := coalesceRequest(req)

	if result.System != "Current date: 2025-01-01" {
		t.Errorf("system = %q, want date message", result.System)
	}
	if len(result.Messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(result.Messages))
	}
}

func TestCoalesceEmptyMessages(t *testing.T) {
	req := &model.Request{
		System:   "You are a helpful assistant.",
		Messages: []message.Message{},
	}

	result := coalesceRequest(req)
	if result != req {
		t.Error("should return same request for empty messages")
	}
}

func TestWrapModelCallCoalesces(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	req := &model.Request{
		System: "You are a helpful assistant.",
		Messages: []message.Message{
			message.NewSystemMessage("dynamic context"),
			message.NewUserMessage("hello"),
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

	// The received request should have coalesced system.
	if !strings.Contains(receivedReq.System, "dynamic context") {
		t.Error("coalesced system should contain dynamic context")
	}
	if len(receivedReq.Messages) != 1 {
		t.Errorf("expected 1 message after coalescing, got %d", len(receivedReq.Messages))
	}

	// Original request should be unchanged.
	if len(req.Messages) != 2 {
		t.Error("original request should not be modified")
	}
}

func TestWrapModelCallNoSystem(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	req := &model.Request{
		Messages: []message.Message{
			message.NewUserMessage("hello"),
		},
	}

	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		return &model.Response{Message: message.NewAssistantTextMessage("ok")}, nil
	}

	resp, err := m.WrapModelCall(context.Background(), s, req, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp == nil {
		t.Fatal("expected response")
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
	if m.HookName() != "system_message_coalescing" {
		t.Errorf("HookName() = %q", m.HookName())
	}
}
