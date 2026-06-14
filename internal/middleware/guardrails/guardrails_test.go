package guardrails

import (
	"context"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

func TestHookName(t *testing.T) {
	m := New(DefaultConfig())
	if m.HookName() != "guardrails" {
		t.Errorf("HookName() = %q, want guardrails", m.HookName())
	}
}

func TestEnabled(t *testing.T) {
	m := New(Config{Enabled: true})
	if !m.Enabled(context.Background()) {
		t.Error("should be enabled")
	}
}

func TestNoBlockedWords(t *testing.T) {
	m := New(Config{Enabled: true, BlockedWords: nil})
	resp, err := m.WrapModelCall(context.Background(), state.State{}, nil, func(ctx context.Context, req *model.Request) (*model.Response, error) {
		return &model.Response{Message: message.NewAssistantMessage(message.TextBlock("Hello world"))}, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Message.Text() != "Hello world" {
		t.Errorf("text should be unchanged when no blocked words, got %q", resp.Message.Text())
	}
}

func TestNoViolation(t *testing.T) {
	m := New(Config{Enabled: true, BlockedWords: []string{"badword"}})
	resp, err := m.WrapModelCall(context.Background(), state.State{}, nil, func(ctx context.Context, req *model.Request) (*model.Response, error) {
		return &model.Response{Message: message.NewAssistantMessage(message.TextBlock("Hello world"))}, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Message.Text() != "Hello world" {
		t.Errorf("text should be unchanged when no violation, got %q", resp.Message.Text())
	}
}

func TestViolationBlockingMode(t *testing.T) {
	m := New(Config{Enabled: true, BlockedWords: []string{"forbidden"}, WarningOnly: false})
	resp, err := m.WrapModelCall(context.Background(), state.State{}, nil, func(ctx context.Context, req *model.Request) (*model.Response, error) {
		return &model.Response{Message: message.NewAssistantMessage(message.TextBlock("This is forbidden content"))}, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	text := resp.Message.Text()
	if text == "This is forbidden content" {
		t.Error("blocking mode should replace the response")
	}
	if text == "" {
		t.Error("replacement response should not be empty")
	}
}

func TestViolationWarningMode(t *testing.T) {
	m := New(Config{Enabled: true, BlockedWords: []string{"forbidden"}, WarningOnly: true})
	resp, err := m.WrapModelCall(context.Background(), state.State{}, nil, func(ctx context.Context, req *model.Request) (*model.Response, error) {
		return &model.Response{Message: message.NewAssistantMessage(message.TextBlock("This is forbidden content"))}, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	text := resp.Message.Text()
	if text == "This is forbidden content" {
		t.Error("warning mode should inject warning prefix")
	}
	if text == "" {
		t.Error("response should not be empty")
	}
}

func TestCaseInsensitive(t *testing.T) {
	m := New(Config{Enabled: true, BlockedWords: []string{"BadWord"}, WarningOnly: false})
	resp, err := m.WrapModelCall(context.Background(), state.State{}, nil, func(ctx context.Context, req *model.Request) (*model.Response, error) {
		return &model.Response{Message: message.NewAssistantMessage(message.TextBlock("This has badword in it"))}, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	text := resp.Message.Text()
	if text == "This has badword in it" {
		t.Error("should detect case-insensitive violation")
	}
}

func TestFindViolations(t *testing.T) {
	m := New(Config{BlockedWords: []string{"alpha", "beta"}})
	v := m.findViolations("alpha and gamma")
	if len(v) != 1 || v[0] != "alpha" {
		t.Errorf("violations = %v, want [alpha]", v)
	}

	v2 := m.findViolations("delta and gamma")
	if len(v2) != 0 {
		t.Errorf("violations = %v, want []", v2)
	}

	v3 := m.findViolations("alpha and beta")
	if len(v3) != 2 {
		t.Errorf("violations = %v, want 2 items", v3)
	}
}
