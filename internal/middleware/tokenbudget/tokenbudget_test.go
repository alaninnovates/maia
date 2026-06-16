package tokenbudget

import (
	"context"
	"strings"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

func TestBeforeAgentResets(t *testing.T) {
	m := New(DefaultConfig())

	// Simulate some usage.
	m.mu.Lock()
	m.cumulative = tokenUsage{input: 100, output: 50, total: 150}
	m.warned = true
	m.pendingWarnings = []string{"warning"}
	m.mu.Unlock()

	m.BeforeAgent(context.Background(), state.State{})

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cumulative.total != 0 {
		t.Errorf("expected total=0 after reset, got %d", m.cumulative.total)
	}
	if m.warned {
		t.Error("warned should be false after reset")
	}
	if len(m.pendingWarnings) != 0 {
		t.Error("pending warnings should be empty after reset")
	}
}

func TestAfterModelNoUsage(t *testing.T) {
	m := New(Config{Enabled: true, MaxTokens: 500000, WarnThreshold: 0.7, HardStopThreshold: 0.9})
	s := state.State{}
	resp := message.NewAssistantTextMessage("hello")

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update != nil {
		t.Error("expected nil update for message with no usage")
	}
}

func TestAfterModelUnderBudget(t *testing.T) {
	m := New(Config{Enabled: true, MaxTokens: 500000, WarnThreshold: 0.7, HardStopThreshold: 0.9})
	s := state.State{}
	resp := message.NewAssistantTextMessage("hello")
	resp = resp.SetAdditional("usage_input_tokens", float64(1000))
	resp = resp.SetAdditional("usage_output_tokens", float64(500))

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update != nil {
		t.Error("expected nil update when under budget")
	}
}

func TestAfterModelWarnThreshold(t *testing.T) {
	cfg := Config{
		Enabled:           true,
		MaxTokens:         1000,
		WarnThreshold:     0.7,
		HardStopThreshold: 0.9,
	}
	m := New(cfg)

	s := state.State{}
	resp := message.NewAssistantTextMessage("hello")
	// Set usage to 75% of budget (750 total).
	resp = resp.SetAdditional("usage_input_tokens", float64(500))
	resp = resp.SetAdditional("usage_output_tokens", float64(250))

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update != nil {
		t.Error("after_model should not return update for warning (deferred)")
	}

	// Check that a warning was queued.
	m.mu.Lock()
	warnings := m.pendingWarnings
	m.mu.Unlock()
	if len(warnings) != 1 {
		t.Fatalf("expected 1 pending warning, got %d", len(warnings))
	}
	if !strings.Contains(warnings[0], "TOKEN BUDGET WARNING") {
		t.Errorf("warning = %q", warnings[0])
	}
}

func TestAfterModelHardStop(t *testing.T) {
	cfg := Config{
		Enabled:           true,
		MaxTokens:         1000,
		WarnThreshold:     0.7,
		HardStopThreshold: 0.9,
	}
	m := New(cfg)

	s := state.State{}
	resp := message.NewAssistantMessage(
		message.TextBlock("let me check"),
		message.ToolUseContentBlock("call-1", "read_file", nil),
	)
	// Set usage to 95% of budget (950 total).
	resp = resp.SetAdditional("usage_input_tokens", float64(700))
	resp = resp.SetAdditional("usage_output_tokens", float64(250))

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update == nil {
		t.Fatal("expected update for hard stop")
	}

	// The replacement message should not have tool calls.
	if len(update.Messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(update.Messages))
	}
	replacement := update.Messages[0]
	if replacement.HasToolCalls() {
		t.Error("replacement should not have tool calls")
	}
	if !strings.Contains(replacement.Text(), "TOKEN BUDGET EXCEEDED") {
		t.Errorf("replacement text = %q", replacement.Text())
	}
	if replacement.ID != resp.ID {
		t.Error("replacement should preserve original message ID")
	}
}

func TestWrapModelCallInjectsWarning(t *testing.T) {
	m := New(Config{Enabled: true, MaxTokens: 1000, WarnThreshold: 0.7, HardStopThreshold: 0.9})

	// Queue a warning.
	m.mu.Lock()
	m.pendingWarnings = []string{"budget warning!"}
	m.mu.Unlock()

	s := state.State{}
	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("hello")},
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

	// The received request should have 2 messages (original + warning).
	if len(receivedReq.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(receivedReq.Messages))
	}
	lastMsg := receivedReq.Messages[1]
	if lastMsg.Role != "user" {
		t.Errorf("warning message role = %q, want user", lastMsg.Role)
	}
	if !strings.Contains(lastMsg.Text(), "budget warning!") {
		t.Errorf("warning text = %q", lastMsg.Text())
	}

	// Budget warning should have additional marker.
	if bw, _ := lastMsg.AdditionalKV["budget_warning"].(bool); !bw {
		t.Error("expected budget_warning=true in additional_kwargs")
	}
}

func TestWrapModelCallNoWarnings(t *testing.T) {
	m := New(DefaultConfig())

	s := state.State{}
	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("hello")},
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

func TestNoBudget(t *testing.T) {
	cfg := Config{Enabled: true, MaxTokens: 0, MaxInputTokens: 0, MaxOutputTokens: 0}
	m := New(cfg)
	if m.Enabled(context.Background()) {
		t.Error("should be disabled when no budget is set")
	}
}

func TestHookName(t *testing.T) {
	m := New(DefaultConfig())
	if m.HookName() != "token_budget" {
		t.Errorf("HookName() = %q", m.HookName())
	}
}

func TestWarnOnlyOnce(t *testing.T) {
	cfg := Config{
		Enabled:           true,
		MaxTokens:         1000,
		WarnThreshold:     0.7,
		HardStopThreshold: 0.9,
	}
	m := New(cfg)

	// First call at 75%.
	resp1 := message.NewAssistantTextMessage("hello")
	resp1 = resp1.SetAdditional("usage_input_tokens", float64(500))
	resp1 = resp1.SetAdditional("usage_output_tokens", float64(250))
	m.AfterModel(context.Background(), state.State{}, resp1)

	// Second call at 80% — should NOT add another warning.
	resp2 := message.NewAssistantTextMessage("more")
	resp2 = resp2.SetAdditional("usage_input_tokens", float64(100))
	resp2 = resp2.SetAdditional("usage_output_tokens", float64(50))
	m.AfterModel(context.Background(), state.State{}, resp2)

	m.mu.Lock()
	warnings := m.pendingWarnings
	m.mu.Unlock()
	if len(warnings) != 1 {
		t.Errorf("expected 1 warning total, got %d", len(warnings))
	}
}

func TestSeparateInputBudget(t *testing.T) {
	cfg := Config{
		Enabled:           true,
		MaxTokens:         10000,
		MaxInputTokens:    500,
		MaxOutputTokens:   0,
		WarnThreshold:     0.7,
		HardStopThreshold: 0.9,
	}
	m := New(cfg)

	// Use 400/500 input tokens = 80% — exceeds warn but not hard-stop.
	resp := message.NewAssistantTextMessage("hello")
	resp = resp.SetAdditional("usage_input_tokens", float64(400))
	resp = resp.SetAdditional("usage_output_tokens", float64(50))

	m.AfterModel(context.Background(), state.State{}, resp)

	m.mu.Lock()
	warnings := m.pendingWarnings
	m.mu.Unlock()
	if len(warnings) != 1 {
		t.Fatalf("expected 1 pending warning for input budget, got %d", len(warnings))
	}
	if !strings.Contains(warnings[0], "input") {
		t.Errorf("warning should mention 'input', got %q", warnings[0])
	}
}
