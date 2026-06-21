package memory

import (
	"context"
	"fmt"
	"strings"
)

// Provider implements the dynamiccontext.MemoryProvider interface.
// It loads memory from storage and formats it for injection into the system prompt.
type Provider struct {
	storage      *Storage
	maxTokens    int
}

// NewProvider creates a new memory injection provider.
func NewProvider(storage *Storage, maxTokens int) *Provider {
	if maxTokens <= 0 {
		maxTokens = 2000
	}
	return &Provider{
		storage:   storage,
		maxTokens: maxTokens,
	}
}

// GetMemoryContext returns formatted memory for injection into the system prompt.
func (p *Provider) GetMemoryContext(ctx context.Context, agentName, userID string) string {
	d := p.storage.Load(userID)
	return FormatForInjection(d, p.maxTokens)
}

// FormatForInjection formats memory data for injection into a system prompt.
// This is a simplified version of the Python format_memory_for_injection.
func FormatForInjection(d Data, maxTokens int) string {
	var sections []string

	// Format user context.
	var userLines []string
	if d.User.WorkContext.Summary != "" {
		userLines = append(userLines, fmt.Sprintf("- Work: %s", d.User.WorkContext.Summary))
	}
	if d.User.PersonalContext.Summary != "" {
		userLines = append(userLines, fmt.Sprintf("- Personal: %s", d.User.PersonalContext.Summary))
	}
	if d.User.TopOfMind.Summary != "" {
		userLines = append(userLines, fmt.Sprintf("- Current Focus: %s", d.User.TopOfMind.Summary))
	}
	if len(userLines) > 0 {
		sections = append(sections, "User Context:\n"+strings.Join(userLines, "\n"))
	}

	// Format history.
	var histLines []string
	if d.History.RecentMonths.Summary != "" {
		histLines = append(histLines, fmt.Sprintf("- Recent: %s", d.History.RecentMonths.Summary))
	}
	if d.History.EarlierContext.Summary != "" {
		histLines = append(histLines, fmt.Sprintf("- Earlier: %s", d.History.EarlierContext.Summary))
	}
	if d.History.LongTermBackground.Summary != "" {
		histLines = append(histLines, fmt.Sprintf("- Background: %s", d.History.LongTermBackground.Summary))
	}
	if len(histLines) > 0 {
		sections = append(sections, "History:\n"+strings.Join(histLines, "\n"))
	}

	// Format facts (sorted by confidence descending).
	if len(d.Facts) > 0 {
		// Sort facts by confidence (simple insertion sort for small N).
		sorted := make([]Fact, len(d.Facts))
		copy(sorted, d.Facts)
		for i := 1; i < len(sorted); i++ {
			for j := i; j > 0 && sorted[j].Confidence > sorted[j-1].Confidence; j-- {
				sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
			}
		}

		var factLines []string
		for _, f := range sorted {
			line := fmt.Sprintf("- [%s | %.2f] %s", f.Category, f.Confidence, f.Content)
			if f.Category == "correction" && f.SourceError != "" {
				line += fmt.Sprintf(" (avoid: %s)", f.SourceError)
			}
			factLines = append(factLines, line)
		}
		sections = append(sections, "Facts:\n"+strings.Join(factLines, "\n"))
	}

	if len(sections) == 0 {
		return ""
	}

	result := strings.Join(sections, "\n\n")

	// Simple character-based truncation (approx 4 chars/token for English).
	charLimit := maxTokens * 4
	if len(result) > charLimit {
		result = result[:charLimit] + "\n..."
	}

	return result
}
