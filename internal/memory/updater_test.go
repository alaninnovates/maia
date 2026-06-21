package memory

import (
	"testing"

	"github.com/alaninnovates/maia/internal/message"
)

func TestDetectCorrection(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected bool
	}{
		{"english correction", "That's wrong, try again", true},
		{"english misunderstood", "You misunderstood the requirement", true},
		{"chinese correction", "不对，我想要的是另一个", true},
		{"chinese misunderstood", "你理解错了我的意思", true},
		{"neutral", "Please help me with this", false},
		{"positive", "Yes, exactly right!", false},
		{"empty", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msgs := []message.Message{
				message.NewUserMessage(tt.input),
			}
			got := DetectCorrection(msgs)
			if got != tt.expected {
				t.Errorf("DetectCorrection(%q) = %v, want %v", tt.input, got, tt.expected)
			}
		})
	}
}

func TestDetectReinforcement(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected bool
	}{
		{"english perfect", "Perfect!", true},
		{"english exactly right", "Yes, exactly right", true},
		{"chinese correct", "完全正确", true},
		{"chinese yes that's it", "对，就是这样", true},
		{"neutral", "Please continue", false},
		{"correction", "That's wrong", false},
		{"empty", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msgs := []message.Message{
				message.NewUserMessage(tt.input),
			}
			got := DetectReinforcement(msgs)
			if got != tt.expected {
				t.Errorf("DetectReinforcement(%q) = %v, want %v", tt.input, got, tt.expected)
			}
		})
	}
}

func TestFilterMessagesForMemory(t *testing.T) {
	msgs := []message.Message{
		message.NewUserMessage("hello"),
		// Assistant with tool calls should be skipped.
		{ID: "tc1", Role: "assistant", Content: []message.ContentBlock{message.ToolUseContentBlock("tc", "shell", map[string]any{})}},
		message.NewUserMessage("do this"),
		// Hidden message should be skipped.
		{ID: "h1", Role: "user", Content: []message.ContentBlock{message.TextBlock("hidden")}, AdditionalKV: map[string]any{"hide_from_ui": true}},
		message.NewAssistantMessage(message.TextBlock("done")),
	}

	filtered := FilterMessagesForMemory(msgs)

	// Should keep: user "hello", user "do this", assistant "done"
	if len(filtered) != 3 {
		t.Fatalf("filtered count = %d, want 3", len(filtered))
	}
	if filtered[0].Role != "user" || filtered[0].Text() != "hello" {
		t.Errorf("filtered[0] = %v", filtered[0])
	}
	if filtered[1].Role != "user" || filtered[1].Text() != "do this" {
		t.Errorf("filtered[1] = %v", filtered[1])
	}
	if filtered[2].Role != "assistant" || filtered[2].Text() != "done" {
		t.Errorf("filtered[2] = %v", filtered[2])
	}
}

func TestParseMemoryUpdateResponse(t *testing.T) {
	validJSON := `{
		"user": {
			"workContext": {"summary": "Go developer at Acme", "shouldUpdate": true},
			"personalContext": {"summary": "", "shouldUpdate": false},
			"topOfMind": {"summary": "Building memory system", "shouldUpdate": true}
		},
		"history": {
			"recentMonths": {"summary": "Working on Gaia", "shouldUpdate": true},
			"earlierContext": {"summary": "", "shouldUpdate": false},
			"longTermBackground": {"summary": "", "shouldUpdate": false}
		},
		"newFacts": [
			{"content": "prefers Go over Python", "category": "preference", "confidence": 0.9}
		],
		"factsToRemove": []
	}`

	update, err := parseMemoryUpdateResponse(validJSON)
	if err != nil {
		t.Fatalf("parseMemoryUpdateResponse: %v", err)
	}

	if !update.User.WorkContext.ShouldUpdate {
		t.Error("WorkContext.ShouldUpdate should be true")
	}
	if update.User.WorkContext.Summary != "Go developer at Acme" {
		t.Errorf("WorkContext.Summary = %q", update.User.WorkContext.Summary)
	}
	if len(update.NewFacts) != 1 {
		t.Fatalf("NewFacts count = %d, want 1", len(update.NewFacts))
	}
	if update.NewFacts[0].Content != "prefers Go over Python" {
		t.Errorf("NewFacts[0].Content = %q", update.NewFacts[0].Content)
	}
}

func TestParseMemoryUpdateResponseWithMarkdown(t *testing.T) {
	// LLM sometimes wraps JSON in markdown code blocks.
	input := "```json\n{\"user\":{\"workContext\":{\"summary\":\"test\",\"shouldUpdate\":true},\"personalContext\":{\"summary\":\"\",\"shouldUpdate\":false},\"topOfMind\":{\"summary\":\"\",\"shouldUpdate\":false}},\"history\":{\"recentMonths\":{\"summary\":\"\",\"shouldUpdate\":false},\"earlierContext\":{\"summary\":\"\",\"shouldUpdate\":false},\"longTermBackground\":{\"summary\":\"\",\"shouldUpdate\":false}},\"newFacts\":[],\"factsToRemove\":[]}\n```"

	update, err := parseMemoryUpdateResponse(input)
	if err != nil {
		t.Fatalf("parseMemoryUpdateResponse with markdown: %v", err)
	}
	if update.User.WorkContext.Summary != "test" {
		t.Errorf("Summary = %q", update.User.WorkContext.Summary)
	}
}

func TestParseMemoryUpdateResponseInvalid(t *testing.T) {
	_, err := parseMemoryUpdateResponse("not json at all")
	if err == nil {
		t.Error("expected error for invalid input")
	}
}

func TestApplyUpdates(t *testing.T) {
	current := Empty()
	current.Facts = []Fact{
		{ID: "fact_1", Content: "old fact", Category: "context", Confidence: 0.5},
	}

	update := &memoryUpdate{
		User: memoryUserUpdate{
			WorkContext: memorySectionUpdate{Summary: "Updated work context", ShouldUpdate: true},
		},
		NewFacts: []memoryNewFact{
			{Content: "new fact", Category: "preference", Confidence: 0.9},
			{Content: "low confidence", Category: "context", Confidence: 0.3}, // below threshold
			{Content: "  ", Category: "context", Confidence: 0.9},            // empty after trim
		},
		FactsToRemove: []string{"fact_1"},
	}

	result := applyUpdates(current, update, "thread-123", 100, 0.7)

	if result.User.WorkContext.Summary != "Updated work context" {
		t.Errorf("WorkContext.Summary = %q", result.User.WorkContext.Summary)
	}

	// fact_1 should be removed.
	for _, f := range result.Facts {
		if f.ID == "fact_1" {
			t.Error("fact_1 should have been removed")
		}
	}

	// Only the high-confidence fact should be added.
	if len(result.Facts) != 1 {
		t.Fatalf("Facts count = %d, want 1", len(result.Facts))
	}
	if result.Facts[0].Content != "new fact" {
		t.Errorf("Fact content = %q", result.Facts[0].Content)
	}
	if result.Facts[0].Source != "thread-123" {
		t.Errorf("Fact source = %q", result.Facts[0].Source)
	}
}

func TestApplyUpdatesDeduplication(t *testing.T) {
	current := Empty()
	current.Facts = []Fact{
		{ID: "fact_1", Content: "Likes Go", Category: "preference", Confidence: 0.9},
	}

	update := &memoryUpdate{
		NewFacts: []memoryNewFact{
			{Content: "Likes Go", Category: "preference", Confidence: 0.95}, // duplicate (case-insensitive)
			{Content: "Likes Rust", Category: "preference", Confidence: 0.8},
		},
	}

	result := applyUpdates(current, update, "thread-123", 100, 0.7)

	if len(result.Facts) != 2 {
		t.Fatalf("Facts count = %d, want 2 (original + new unique)", len(result.Facts))
	}
}

func TestApplyUpdatesMaxFacts(t *testing.T) {
	current := Empty()
	// Pre-populate with 3 facts.
	for i := 0; i < 3; i++ {
		current.Facts = append(current.Facts, Fact{
			ID:         "fact_" + string(rune('a'+i)),
			Content:    "fact " + string(rune('a'+i)),
			Category:   "context",
			Confidence: 0.5 + float64(i)*0.1,
		})
	}

	update := &memoryUpdate{
		NewFacts: []memoryNewFact{
			{Content: "high confidence new", Category: "preference", Confidence: 0.99},
		},
	}

	// Max facts = 3, should keep top 3 by confidence.
	result := applyUpdates(current, update, "thread-123", 3, 0.5)

	if len(result.Facts) != 3 {
		t.Fatalf("Facts count = %d, want 3", len(result.Facts))
	}

	// The highest-confidence facts should remain.
	for _, f := range result.Facts {
		if f.Confidence < 0.6 {
			t.Errorf("expected only high-confidence facts, got %f: %s", f.Confidence, f.Content)
		}
	}
}

func TestFormatConversationForUpdate(t *testing.T) {
	msgs := []message.Message{
		message.NewUserMessage("Hello"),
		message.NewAssistantMessage(message.TextBlock("Hi there!")),
		message.NewUserMessage("Help me with Go"),
	}

	result := formatConversationForUpdate(msgs)
	if result == "" {
		t.Fatal("result is empty")
	}

	// Should contain User:/Assistant: prefixes.
	if !contains(result, "User: Hello") {
		t.Error("missing 'User: Hello'")
	}
	if !contains(result, "Assistant: Hi there!") {
		t.Error("missing 'Assistant: Hi there!'")
	}
	if !contains(result, "User: Help me with Go") {
		t.Error("missing 'User: Help me with Go'")
	}
}

func TestFormatConversationForUpdateTruncation(t *testing.T) {
	longText := make([]byte, 1100)
	for i := range longText {
		longText[i] = 'a'
	}

	msgs := []message.Message{
		message.NewUserMessage(string(longText)),
	}

	result := formatConversationForUpdate(msgs)
	// Should be truncated to ~1000 chars + "..."
	if len(result) > 1020 {
		t.Errorf("result too long: %d chars", len(result))
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsHelper(s, substr))
}

func containsHelper(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
