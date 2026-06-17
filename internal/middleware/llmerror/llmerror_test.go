package llmerror

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

func TestClassifyError(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		retriable bool
		reason    string
	}{
		{"rate_limit", fmt.Errorf("rate limit exceeded"), true, "busy"},
		{"quota", fmt.Errorf("insufficient_quota: check billing"), false, "quota"},
		{"auth", fmt.Errorf("invalid_api_key: unauthorized"), false, "auth"},
		{"server_500", fmt.Errorf("server returned 503"), true, "transient"},
		{"timeout", fmt.Errorf("request timeout after 30s"), true, "transient"},
		{"connection", fmt.Errorf("connection refused"), true, "transient"},
		{"generic", fmt.Errorf("some unknown error"), false, "generic"},
		{"server_busy_cn", fmt.Errorf("服务繁忙"), true, "busy"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			retriable, reason := classifyError(tt.err)
			if retriable != tt.retriable {
				t.Errorf("retriable = %v, want %v", retriable, tt.retriable)
			}
			if reason != tt.reason {
				t.Errorf("reason = %q, want %q", reason, tt.reason)
			}
		})
	}
}

func TestWrapModelCallSuccess(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	req := &model.Request{Messages: []message.Message{message.NewUserMessage("hi")}}

	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		return &model.Response{Message: message.NewAssistantTextMessage("hello")}, nil
	}

	resp, err := m.WrapModelCall(context.Background(), s, req, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Message.Text() != "hello" {
		t.Errorf("response = %q", resp.Message.Text())
	}
}

func TestWrapModelCallRetryThenSucceed(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BaseDelayMs = 1 // Fast for tests.
	m := New(cfg)
	s := state.State{}
	req := &model.Request{Messages: []message.Message{message.NewUserMessage("hi")}}

	callCount := 0
	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		callCount++
		if callCount < 3 {
			return nil, fmt.Errorf("rate limit exceeded")
		}
		return &model.Response{Message: message.NewAssistantTextMessage("finally")}, nil
	}

	resp, err := m.WrapModelCall(context.Background(), s, req, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Message.Text() != "finally" {
		t.Errorf("response = %q", resp.Message.Text())
	}
	if callCount != 3 {
		t.Errorf("callCount = %d, want 3", callCount)
	}
}

func TestWrapModelCallNonRetriableFailsFast(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	req := &model.Request{Messages: []message.Message{message.NewUserMessage("hi")}}

	callCount := 0
	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		callCount++
		return nil, fmt.Errorf("invalid_api_key: unauthorized")
	}

	resp, err := m.WrapModelCall(context.Background(), s, req, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Should get a fallback message, not an error.
	if resp.Message.Text() == "" {
		t.Error("expected fallback message")
	}
	if callCount != 1 {
		t.Errorf("callCount = %d, want 1 (no retries for auth)", callCount)
	}
}

func TestWrapModelCallCircuitBreaker(t *testing.T) {
	cfg := DefaultConfig()
	cfg.CircuitThreshold = 2
	cfg.CircuitRecoverySec = 30
	cfg.MaxAttempts = 1 // Fail fast.
	cfg.BaseDelayMs = 1
	m := New(cfg)

	// Trip the circuit breaker.
	for i := 0; i < 2; i++ {
		s := state.State{}
		req := &model.Request{Messages: []message.Message{message.NewUserMessage("hi")}}
		next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
			return nil, fmt.Errorf("503 service unavailable")
		}
		m.WrapModelCall(context.Background(), s, req, next)
	}

	// Next call should be blocked by circuit breaker.
	s := state.State{}
	req := &model.Request{Messages: []message.Message{message.NewUserMessage("hi")}}
	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		t.Fatal("should not call model when circuit is open")
		return nil, nil
	}

	resp, err := m.WrapModelCall(context.Background(), s, req, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !contains(resp.Message.Text(), "unavailable") {
		t.Errorf("expected circuit breaker message, got %q", resp.Message.Text())
	}
}

func TestWrapModelCallAllRetriesFail(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxAttempts = 2
	cfg.BaseDelayMs = 1
	m := New(cfg)

	s := state.State{}
	req := &model.Request{Messages: []message.Message{message.NewUserMessage("hi")}}
	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		return nil, fmt.Errorf("500 internal server error")
	}

	resp, err := m.WrapModelCall(context.Background(), s, req, next)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !contains(resp.Message.Text(), "temporarily unavailable") {
		t.Errorf("expected fallback message, got %q", resp.Message.Text())
	}
}

func TestUserMessage(t *testing.T) {
	tests := []struct {
		reason string
		want   string
	}{
		{"quota", "quota"},
		{"auth", "authentication"},
		{"busy", "temporarily unavailable"},
		{"transient", "temporarily unavailable"},
		{"generic", "LLM request failed"},
	}
	for _, tt := range tests {
		t.Run(tt.reason, func(t *testing.T) {
			msg := userMessage(errors.New("test"), tt.reason)
			if !contains(msg, tt.want) {
				t.Errorf("message = %q, want to contain %q", msg, tt.want)
			}
		})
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
	if m.HookName() != "llm_error_handling" {
		t.Errorf("HookName() = %q", m.HookName())
	}
}

func contains(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
