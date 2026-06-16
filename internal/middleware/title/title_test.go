package title

import (
	"context"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model/fake"
)

func TestShouldGenerateTitle_FirstExchange(t *testing.T) {
	m := New(DefaultConfig(), nil)
	s := state.State{
		Messages: []message.Message{
			message.NewUserMessage("help me summarize this code"),
			message.NewAssistantTextMessage("sure, let me look at the structure"),
		},
	}
	if !m.shouldGenerateTitle(s) {
		t.Fatal("expected shouldGenerateTitle=true for first exchange")
	}
}

func TestShouldGenerateTitle_WithDynamicContextReminder(t *testing.T) {
	m := New(DefaultConfig(), nil)
	s := state.State{
		Messages: []message.Message{
			message.NewUserMessage("reminder").SetAdditional("dynamic_context_reminder", true),
			message.NewUserMessage("help me summarize this code"),
			message.NewAssistantTextMessage("sure, let me look"),
		},
	}
	if !m.shouldGenerateTitle(s) {
		t.Fatal("expected shouldGenerateTitle=true with dynamic context reminder")
	}
}

func TestShouldNotGenerateTitle_Disabled(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = false
	m := New(cfg, nil)
	s := state.State{
		Messages: []message.Message{
			message.NewUserMessage("Q"),
			message.NewAssistantTextMessage("A"),
		},
	}
	if m.shouldGenerateTitle(s) {
		t.Fatal("expected shouldGenerateTitle=false when disabled")
	}
}

func TestShouldNotGenerateTitle_AlreadyTitled(t *testing.T) {
	m := New(DefaultConfig(), nil)
	s := state.State{
		Title: "Existing Title",
		Messages: []message.Message{
			message.NewUserMessage("Q"),
			message.NewAssistantTextMessage("A"),
		},
	}
	if m.shouldGenerateTitle(s) {
		t.Fatal("expected shouldGenerateTitle=false when title already set")
	}
}

func TestShouldNotGenerateTitle_SecondExchange(t *testing.T) {
	m := New(DefaultConfig(), nil)
	s := state.State{
		Messages: []message.Message{
			message.NewUserMessage("Q1"),
			message.NewAssistantTextMessage("A1"),
			message.NewUserMessage("Q2"),
			message.NewAssistantTextMessage("A2"),
		},
	}
	if m.shouldGenerateTitle(s) {
		t.Fatal("expected shouldGenerateTitle=false for second exchange")
	}
}

func TestAfterModel_LLMTitleGeneration(t *testing.T) {
	cfg := DefaultConfig()
	provider := fake.NewProvider(
		fake.SimpleResponse("Code Summary"),
	)
	m := New(cfg, provider)

	s := state.State{
		Messages: []message.Message{
			message.NewUserMessage("Please summarize this code"),
			message.NewAssistantTextMessage("Sure"),
		},
	}

	update, err := m.AfterModel(context.Background(), s, message.NewAssistantTextMessage("Sure"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update == nil {
		t.Fatal("expected non-nil update")
	}
	if update.Title != "Code Summary" {
		t.Fatalf("expected title 'Code Summary', got %q", update.Title)
	}
}

func TestAfterModel_FallbackOnLLMFailure(t *testing.T) {
	cfg := DefaultConfig()
	provider := fake.NewProvider() // no responses, will error
	m := New(cfg, provider)

	s := state.State{
		Messages: []message.Message{
			message.NewUserMessage("This is a very long question that needs to be truncated to form a fallback title for the thread"),
			message.NewAssistantTextMessage("Got it"),
		},
	}

	update, err := m.AfterModel(context.Background(), s, message.NewAssistantTextMessage("Got it"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update == nil {
		t.Fatal("expected non-nil update (fallback)")
	}
	if update.Title == "" {
		t.Fatal("expected non-empty fallback title")
	}
}

func TestAfterModel_LocalFallbackWithoutProvider(t *testing.T) {
	cfg := DefaultConfig()
	m := New(cfg, nil) // nil provider = local fallback only

	s := state.State{
		Messages: []message.Message{
			message.NewUserMessage("Help me write tests"),
			message.NewAssistantTextMessage("OK"),
		},
	}

	update, err := m.AfterModel(context.Background(), s, message.NewAssistantTextMessage("OK"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update == nil {
		t.Fatal("expected non-nil update")
	}
	if update.Title != "Help me write tests" {
		t.Fatalf("expected fallback title 'Help me write tests', got %q", update.Title)
	}
}

func TestAfterModel_SkipsWhenNotNeeded(t *testing.T) {
	cfg := DefaultConfig()
	m := New(cfg, nil)

	s := state.State{
		Messages: []message.Message{
			message.NewUserMessage("Q1"),
			message.NewAssistantTextMessage("A1"),
			message.NewUserMessage("Q2"),
			message.NewAssistantTextMessage("A2"),
		},
	}

	update, err := m.AfterModel(context.Background(), s, message.NewAssistantTextMessage("A2"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if update != nil {
		t.Fatal("expected nil update for second exchange")
	}
}

func TestParseTitle_StripsThinkTags(t *testing.T) {
	m := New(DefaultConfig(), nil)
	// Simulate a response with thinking tags.
	raw := "<think>User wants research on Guiyang. I should use deep-research.</think>\nGuiyang 5-Year Development Report"
	result := m.parseTitle(raw)
	if result != "Guiyang 5-Year Development Report" {
		t.Fatalf("expected 'Guiyang 5-Year Development Report', got %q", result)
	}
}

func TestParseTitle_OnlyThinkTags(t *testing.T) {
	m := New(DefaultConfig(), nil)
	raw := "<think>just thinking, no real title</think>"
	result := m.parseTitle(raw)
	if result != "" {
		t.Fatalf("expected empty string for think-only response, got %q", result)
	}
}

func TestParseTitle_TruncatesLongTitle(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxChars = 12
	m := New(cfg, nil)
	raw := "This is a very long title that exceeds the max chars limit"
	result := m.parseTitle(raw)
	if len([]rune(result)) > 12 {
		t.Fatalf("expected title <= 12 chars, got %d: %q", len([]rune(result)), result)
	}
}

func TestBuildTitlePrompt_StripsAssistantThinkTags(t *testing.T) {
	cfg := DefaultConfig()
	m := New(cfg, nil)
	s := state.State{
		Messages: []message.Message{
			message.NewUserMessage("Guiyang development report"),
			message.NewAssistantTextMessage("<think>Analyzing user needs</think>I will research Guiyang's development."),
		},
	}
	prompt, _ := m.buildTitlePrompt(s)
	// The prompt should not contain think tags from the assistant message.
	if containsThinkTag(prompt) {
		t.Fatal("expected prompt to not contain think tags")
	}
}

func containsThinkTag(s string) bool {
	return len(s) > 5 && (s[0:7] == "<think>" || containsSubstring(s, "<think>"))
}

func containsSubstring(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
