package memory

import (
	"context"
	"strings"
	"testing"
)

func TestFormatForInjectionEmpty(t *testing.T) {
	d := Empty()
	result := FormatForInjection(d, 2000)
	if result != "" {
		t.Errorf("empty memory should produce empty string, got %q", result)
	}
}

func TestFormatForInjectionUserContext(t *testing.T) {
	d := Empty()
	d.User.WorkContext = ContextSection{Summary: "Go developer at Acme Corp"}
	d.User.PersonalContext = ContextSection{Summary: "Speaks English and Mandarin"}
	d.User.TopOfMind = ContextSection{Summary: "Building memory system for Gaia"}

	result := FormatForInjection(d, 2000)

	if !strings.Contains(result, "User Context:") {
		t.Error("missing 'User Context:' header")
	}
	if !strings.Contains(result, "Work: Go developer at Acme Corp") {
		t.Error("missing work context")
	}
	if !strings.Contains(result, "Personal: Speaks English and Mandarin") {
		t.Error("missing personal context")
	}
	if !strings.Contains(result, "Current Focus: Building memory system for Gaia") {
		t.Error("missing top of mind")
	}
}

func TestFormatForInjectionHistory(t *testing.T) {
	d := Empty()
	d.History.RecentMonths = ContextSection{Summary: "Working on Gaia agent system"}
	d.History.EarlierContext = ContextSection{Summary: "Was building an agent system"}
	d.History.LongTermBackground = ContextSection{Summary: "10+ years of backend development"}

	result := FormatForInjection(d, 2000)

	if !strings.Contains(result, "History:") {
		t.Error("missing 'History:' header")
	}
	if !strings.Contains(result, "Recent: Working on Gaia agent system") {
		t.Error("missing recent history")
	}
}

func TestFormatForInjectionFacts(t *testing.T) {
	d := Empty()
	d.Facts = []Fact{
		{ID: "f1", Content: "prefers dark mode", Category: "preference", Confidence: 0.9},
		{ID: "f2", Content: "uses VS Code", Category: "behavior", Confidence: 0.7},
		{ID: "f3", Content: "works on weekends sometimes", Category: "context", Confidence: 0.6},
	}

	result := FormatForInjection(d, 2000)

	if !strings.Contains(result, "Facts:") {
		t.Error("missing 'Facts:' header")
	}
	if !strings.Contains(result, "[preference | 0.90] prefers dark mode") {
		t.Error("missing high-confidence fact")
	}
	if !strings.Contains(result, "[behavior | 0.70] uses VS Code") {
		t.Error("missing medium-confidence fact")
	}

	// Facts should be sorted by confidence descending.
	factIdx1 := strings.Index(result, "prefers dark mode")
	factIdx2 := strings.Index(result, "uses VS Code")
	if factIdx1 > factIdx2 {
		t.Error("facts should be sorted by confidence descending")
	}
}

func TestFormatForInjectionCorrectionFact(t *testing.T) {
	d := Empty()
	d.Facts = []Fact{
		{ID: "f1", Content: "avoid using print for logging", Category: "correction", Confidence: 0.95, SourceError: "used print instead of slog"},
	}

	result := FormatForInjection(d, 2000)

	if !strings.Contains(result, "avoid: used print instead of slog") {
		t.Error("missing source error in correction fact")
	}
}

func TestFormatForInjectionTruncation(t *testing.T) {
	d := Empty()
	d.User.WorkContext = ContextSection{Summary: strings.Repeat("x", 5000)}

	// With maxTokens=100, char limit = 400.
	result := FormatForInjection(d, 100)

	if len(result) > 410 { // 400 + some slack for "\n..."
		t.Errorf("result should be truncated, got %d chars", len(result))
	}
	if !strings.Contains(result, "...") {
		t.Error("truncated result should contain '...'")
	}
}

func TestProviderGetMemoryContext(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	// Store some data.
	d := Empty()
	d.User.WorkContext = ContextSection{Summary: "Go developer"}
	s.Save("testuser", d)

	p := NewProvider(s, 2000)

	result := p.GetMemoryContext(context.Background(), "agent", "testuser")
	if !strings.Contains(result, "Go developer") {
		t.Errorf("expected 'Go developer' in result, got %q", result)
	}
}

func TestProviderGetMemoryContextEmpty(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	p := NewProvider(s, 2000)
	result := p.GetMemoryContext(context.Background(), "agent", "newuser")
	if result != "" {
		t.Errorf("empty memory should return empty string, got %q", result)
	}
}
