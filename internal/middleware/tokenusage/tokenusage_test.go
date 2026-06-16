package tokenusage

import (
	"context"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/journal"
	"github.com/alaninnovates/maia/internal/message"
)

func TestAfterModelNoUsage(t *testing.T) {
	m := New(DefaultConfig())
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

func TestAfterModelWithUsage(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	resp := message.NewAssistantTextMessage("hello")
	resp = resp.SetAdditional("usage_input_tokens", 100)
	resp = resp.SetAdditional("usage_output_tokens", 50)
	resp = resp.SetAdditional("model_name", "gpt-4")

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update == nil {
		t.Fatal("expected update for message with usage")
	}
	if len(update.Messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(update.Messages))
	}

	annotated := update.Messages[0]
	if v, _ := annotated.AdditionalKV["usage_input_tokens"].(int); v != 100 {
		t.Errorf("usage_input_tokens = %v, want 100", annotated.AdditionalKV["usage_input_tokens"])
	}
	if v, _ := annotated.AdditionalKV["usage_output_tokens"].(int); v != 50 {
		t.Errorf("usage_output_tokens = %v, want 50", annotated.AdditionalKV["usage_output_tokens"])
	}
	if v, _ := annotated.AdditionalKV["usage_total_tokens"].(int); v != 150 {
		t.Errorf("usage_total_tokens = %v, want 150", annotated.AdditionalKV["usage_total_tokens"])
	}
	if v, _ := annotated.AdditionalKV["usage_model"].(string); v != "gpt-4" {
		t.Errorf("usage_model = %v, want gpt-4", annotated.AdditionalKV["usage_model"])
	}
}

func TestAfterModelWithJournal(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	j := journal.New("thread-1", "run-1")
	ctx := journal.WithJournal(context.Background(), j)

	resp := message.NewAssistantTextMessage("hello")
	resp = resp.SetAdditional("usage_input_tokens", 100)
	resp = resp.SetAdditional("usage_output_tokens", 50)
	resp = resp.SetAdditional("model_name", "gpt-4")

	_, err := m.AfterModel(ctx, s, resp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Verify journal recorded the usage.
	summary := j.TokenSummary()
	if summary.TotalTokens != 150 {
		t.Errorf("TotalTokens = %d, want 150", summary.TotalTokens)
	}
	if summary.LLMCallCount != 1 {
		t.Errorf("LLMCallCount = %d, want 1", summary.LLMCallCount)
	}
}

func TestAfterModelWithUsageInt(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	resp := message.NewAssistantTextMessage("hello")
	// Set usage as int values (directly, not from JSON float64).
	resp = resp.SetAdditional("usage_input_tokens", 200)
	resp = resp.SetAdditional("usage_output_tokens", 100)

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update == nil {
		t.Fatal("expected update for message with int usage")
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
	if m.HookName() != "token_usage" {
		t.Errorf("HookName() = %q", m.HookName())
	}
}

func TestWithJournal(t *testing.T) {
	j := journal.New("thread-1", "run-1")
	ctx := journal.WithJournal(context.Background(), j)

	retrieved := journal.FromContext(ctx)
	if retrieved == nil {
		t.Fatal("expected journal from context")
	}
	if retrieved.RunID() != "run-1" {
		t.Errorf("RunID = %q, want run-1", retrieved.RunID())
	}
}

func TestJournalFromContextNil(t *testing.T) {
	if j := journal.FromContext(context.Background()); j != nil {
		t.Error("expected nil journal from empty context")
	}
}
