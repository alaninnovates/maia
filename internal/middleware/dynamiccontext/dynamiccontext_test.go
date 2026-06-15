package dynamiccontext

import (
	"context"
	"testing"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
)

// noopMemoryProvider always returns empty memory.
type noopMemoryProvider struct{}

func (noopMemoryProvider) GetMemoryContext(_ context.Context, _, _ string) string { return "" }

// staticMemoryProvider always returns a fixed memory string.
type staticMemoryProvider struct{ content string }

func (p staticMemoryProvider) GetMemoryContext(_ context.Context, _, _ string) string { return p.content }

func TestBeforeAgent_FirstTurnInjectsReminder(t *testing.T) {
	m := New(DefaultConfig(), noopMemoryProvider{})
	s := state.State{
		Messages: []message.Message{
			message.NewUserMessage("What's the weather?"),
		},
	}

	update, err := m.BeforeAgent(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update == nil {
		t.Fatal("expected non-nil update for first turn")
	}
	if len(update.Messages) < 2 {
		t.Fatalf("expected at least 2 messages (reminder + user), got %d", len(update.Messages))
	}

	// First message should be system reminder.
	reminder := update.Messages[0]
	if reminder.Role != "system" {
		t.Fatalf("expected system role, got %q", reminder.Role)
	}
	if !isDynamicContextReminder(reminder) {
		t.Fatal("expected reminder to have dynamic_context_reminder flag")
	}

	// Reminder should contain the date.
	currentDate := formatDate(time.Now())
	if !contains(reminder.Text(), currentDate) {
		t.Fatalf("expected reminder to contain %q, got %q", currentDate, reminder.Text())
	}

	// User message should have __user suffix ID.
	userMsg := update.Messages[1]
	if userMsg.Role != "user" {
		t.Fatalf("expected user role, got %q", userMsg.Role)
	}
}

func TestBeforeAgent_InjectsWithMemory(t *testing.T) {
	cfg := DefaultConfig()
	m := New(cfg, staticMemoryProvider{content: "<memory>User prefers Python.</memory>"})
	s := state.State{
		Messages: []message.Message{
			message.NewUserMessage("Write a script"),
		},
	}

	update, err := m.BeforeAgent(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update == nil {
		t.Fatal("expected non-nil update")
	}

	reminder := update.Messages[0]
	if !contains(reminder.Text(), "User prefers Python") {
		t.Fatalf("expected reminder to contain memory, got %q", reminder.Text())
	}
}

func TestBeforeAgent_SkipsWhenDisabled(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = false
	m := New(cfg, noopMemoryProvider{})
	s := state.State{
		Messages: []message.Message{
			message.NewUserMessage("hello"),
		},
	}

	update, err := m.BeforeAgent(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update != nil {
		t.Fatal("expected nil update when disabled")
	}
}

func TestBeforeAgent_SkipsOnSecondTurn(t *testing.T) {
	m := New(DefaultConfig(), noopMemoryProvider{})
	currentDate := formatDate(time.Now())

	// State already has a reminder from the first turn.
	s := state.State{
		Messages: []message.Message{
			{
				ID:   "msg-1",
				Role: "system",
				Content: []message.ContentBlock{message.TextBlock(
					"<system-reminder>\n<current_date>" + currentDate + "</current_date>\n</system-reminder>",
				)},
				AdditionalKV: map[string]any{
					ReminderKey:     true,
					ReminderDateKey: currentDate,
				},
			},
			message.NewUserMessage("hello"),
			message.NewAssistantTextMessage("hi"),
			message.NewUserMessage("follow up"),
		},
	}

	update, err := m.BeforeAgent(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update != nil {
		t.Fatal("expected nil update on same-day second turn")
	}
}

func TestBeforeAgent_MidnightCrossingInjectsDateUpdate(t *testing.T) {
	m := New(DefaultConfig(), noopMemoryProvider{})

	// State has a reminder from yesterday.
	yesterday := formatDate(time.Now().AddDate(0, 0, -1))
	s := state.State{
		Messages: []message.Message{
			{
				ID:   "msg-1",
				Role: "system",
				Content: []message.ContentBlock{message.TextBlock(
					"<system-reminder>\n<current_date>" + yesterday + "</current_date>\n</system-reminder>",
				)},
				AdditionalKV: map[string]any{
					ReminderKey:     true,
					ReminderDateKey: yesterday,
				},
			},
			message.NewUserMessage("hello"),
			message.NewAssistantTextMessage("hi"),
			message.NewUserMessage("new day question"),
		},
	}

	update, err := m.BeforeAgent(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update == nil {
		t.Fatal("expected non-nil update for midnight crossing")
	}

	// Should have a date-update reminder.
	reminder := update.Messages[0]
	if reminder.Role != "system" {
		t.Fatalf("expected system role, got %q", reminder.Role)
	}
	currentDate := formatDate(time.Now())
	if !contains(reminder.Text(), currentDate) {
		t.Fatalf("expected date update to contain %q, got %q", currentDate, reminder.Text())
	}
}

func TestBeforeAgent_SkipsEmptyMessages(t *testing.T) {
	m := New(DefaultConfig(), noopMemoryProvider{})
	s := state.State{Messages: nil}

	update, err := m.BeforeAgent(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update != nil {
		t.Fatal("expected nil update for empty state")
	}
}

func TestBeforeAgent_SkipsDynamicContextReminderMessages(t *testing.T) {
	m := New(DefaultConfig(), noopMemoryProvider{})
	s := state.State{
		Messages: []message.Message{
			message.NewUserMessage("reminder").SetAdditional(ReminderKey, true),
		},
	}

	// The only user message is a dynamic context reminder — should be skipped.
	update, err := m.BeforeAgent(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update != nil {
		t.Fatal("expected nil update when only reminder message present")
	}
}

func TestLastInjectedDate(t *testing.T) {
	msgs := []message.Message{
		{
			Role: "system",
			Content: []message.ContentBlock{message.TextBlock(
				"<system-reminder>\n<current_date>2026-06-26, Thursday</current_date>\n</system-reminder>",
			)},
			AdditionalKV: map[string]any{
				ReminderKey:     true,
				ReminderDateKey: "2026-06-26, Thursday",
			},
		},
	}
	got := lastInjectedDate(msgs)
	if got != "2026-06-26, Thursday" {
		t.Fatalf("expected '2026-06-26, Thursday', got %q", got)
	}
}

func TestLastInjectedDate_NoReminder(t *testing.T) {
	msgs := []message.Message{
		message.NewUserMessage("hello"),
		message.NewAssistantTextMessage("hi"),
	}
	got := lastInjectedDate(msgs)
	if got != "" {
		t.Fatalf("expected empty string, got %q", got)
	}
}

func TestExtractDate(t *testing.T) {
	content := "<system-reminder>\n<current_date>2026-06-27, Friday</current_date>\n</system-reminder>"
	got := extractDate(content)
	if got != "2026-06-27, Friday" {
		t.Fatalf("expected '2026-06-27, Friday', got %q", got)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (sub == "" ||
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
