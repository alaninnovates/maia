package summarization

import (
	"context"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model/fake"
)

func TestShouldSummarize_MessageTrigger(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Trigger = []ContextSize{{Kind: ContextMessages, Value: 5}}
	m := New(cfg, nil, nil)

	msgs := make([]message.Message, 6)
	for i := range msgs {
		msgs[i] = message.NewUserMessage("hello")
	}
	if !m.shouldSummarize(msgs, 0) {
		t.Fatal("expected shouldSummarize=true when message count >= trigger")
	}

	shortMsgs := make([]message.Message, 3)
	for i := range shortMsgs {
		shortMsgs[i] = message.NewUserMessage("hello")
	}
	if m.shouldSummarize(shortMsgs, 0) {
		t.Fatal("expected shouldSummarize=false when message count < trigger")
	}
}

func TestShouldSummarize_TokenTrigger(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Trigger = []ContextSize{{Kind: ContextTokens, Value: 100}}
	m := New(cfg, nil, nil)

	msgs := []message.Message{message.NewUserMessage("a very long message that should have many tokens when counted by the approximate counter")}
	if !m.shouldSummarize(msgs, 200) {
		t.Fatal("expected shouldSummarize=true when token count >= trigger")
	}
	if m.shouldSummarize(msgs, 50) {
		t.Fatal("expected shouldSummarize=false when token count < trigger")
	}
}

func TestShouldSummarize_NoTriggers(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Trigger = nil
	m := New(cfg, nil, nil)

	msgs := make([]message.Message, 100)
	for i := range msgs {
		msgs[i] = message.NewUserMessage("hello")
	}
	if m.shouldSummarize(msgs, 999999) {
		t.Fatal("expected shouldSummarize=false with no triggers")
	}
}

func TestFindSafeCutoffPoint_Normal(t *testing.T) {
	msgs := []message.Message{
		message.NewUserMessage("q1"),
		message.NewAssistantTextMessage("a1"),
		message.NewUserMessage("q2"),
		message.NewAssistantTextMessage("a2"),
	}
	// Cutoff at index 2 (user "q2") — safe, not a tool message.
	idx := findSafeCutoffPoint(msgs, 2)
	if idx != 2 {
		t.Fatalf("expected cutoff=2, got %d", idx)
	}
}

func TestFindSafeCutoffPoint_ToolMessage(t *testing.T) {
	msgs := []message.Message{
		message.NewUserMessage("q1"),
		message.NewAssistantMessage(
			message.TextBlock("let me search"),
			message.ToolUseContentBlock("tc-1", "search", nil),
		),
		message.NewToolMessage("tc-1", "result", false),
		message.NewUserMessage("q2"),
	}
	// Cutoff at index 2 (tool result) — should advance to the AI message at index 1.
	idx := findSafeCutoffPoint(msgs, 2)
	if idx != 1 {
		t.Fatalf("expected cutoff=1 (AI message with tool call), got %d", idx)
	}
}

func TestFindSafeCutoffPoint_ToolMessageNoMatch(t *testing.T) {
	msgs := []message.Message{
		message.NewUserMessage("q1"),
		message.NewToolMessage("tc-unknown", "orphan result", false),
		message.NewUserMessage("q2"),
	}
	// Cutoff at index 1 (tool result with no matching AI) — should advance past.
	idx := findSafeCutoffPoint(msgs, 1)
	if idx != 2 {
		t.Fatalf("expected cutoff=2 (advance past tool messages), got %d", idx)
	}
}

func TestBeforeModel_SummarizesWhenTriggered(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Trigger = []ContextSize{{Kind: ContextMessages, Value: 5}}
	cfg.Keep = ContextSize{Kind: ContextMessages, Value: 2}

	provider := fake.NewProvider(
		fake.SimpleResponse("Summary of conversation so far"),
	)
	m := New(cfg, provider, nil)

	msgs := []message.Message{
		message.NewUserMessage("q1"),
		message.NewAssistantTextMessage("a1"),
		message.NewUserMessage("q2"),
		message.NewAssistantTextMessage("a2"),
		message.NewUserMessage("q3"),
	}

	s := state.State{Messages: msgs}
	result, err := m.BeforeModel(context.Background(), s, msgs)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have: summary message + preserved messages (last 2).
	if len(result) < 2 {
		t.Fatalf("expected at least 2 messages (summary + preserved), got %d", len(result))
	}

	// First message should be the summary.
	if result[0].Text() == "" {
		t.Fatal("expected summary message to have content")
	}
	if result[0].Role != "user" {
		t.Fatalf("expected summary message role 'user', got %q", result[0].Role)
	}
}

func TestBeforeModel_NoChangeWhenNotTriggered(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Trigger = []ContextSize{{Kind: ContextMessages, Value: 100}}
	m := New(cfg, nil, nil)

	msgs := []message.Message{
		message.NewUserMessage("q1"),
		message.NewAssistantTextMessage("a1"),
	}

	s := state.State{Messages: msgs}
	result, err := m.BeforeModel(context.Background(), s, msgs)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 2 {
		t.Fatalf("expected 2 messages (unchanged), got %d", len(result))
	}
}

func TestApproxTokenCounter(t *testing.T) {
	msgs := []message.Message{
		message.NewUserMessage("Hello, this is a test message."),
	}
	count := ApproxTokenCounter(msgs)
	if count <= 0 {
		t.Fatal("expected positive token count")
	}
	// "Hello, this is a test message." = 31 chars, ~8 tokens.
	if count > 20 {
		t.Fatalf("token count seems too high: %d", count)
	}
}

func TestBuildNewMessages(t *testing.T) {
	msgs := buildNewMessages("Test summary")
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}
	if msgs[0].Role != "user" {
		t.Fatalf("expected user role, got %q", msgs[0].Role)
	}
	if !contains(msgs[0].Text(), "Test summary") {
		t.Fatalf("expected summary in message, got %q", msgs[0].Text())
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 ||
		(len(s) > 0 && len(sub) > 0 && findSubstring(s, sub)))
}

func findSubstring(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
