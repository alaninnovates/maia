package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// UpdateRequest is a queued request to update memory from a conversation.
type UpdateRequest struct {
	ThreadID    string
	UserID      string
	Messages    []message.Message
	Correction  bool
	Reinforcement bool
}

// Updater processes memory update requests asynchronously using an LLM.
type Updater struct {
	storage *Storage
	provider model.Provider
	modelName string

	mu     sync.Mutex
	queue  []UpdateRequest
	debounce time.Duration
	maxFacts int
	confidenceThreshold float64

	// Channel to signal the worker goroutine.
	notify chan struct{}
}

// UpdaterConfig configures the memory updater.
type UpdaterConfig struct {
	Debounce             time.Duration
	MaxFacts             int
	ConfidenceThreshold  float64
	ModelName            string
}

// DefaultUpdaterConfig returns sensible defaults.
func DefaultUpdaterConfig() UpdaterConfig {
	return UpdaterConfig{
		Debounce:            10 * time.Second,
		MaxFacts:            100,
		ConfidenceThreshold: 0.7,
	}
}

// NewUpdater creates a new memory updater.
func NewUpdater(storage *Storage, provider model.Provider, cfg UpdaterConfig) *Updater {
	if cfg.Debounce == 0 {
		cfg.Debounce = 10 * time.Second
	}
	if cfg.MaxFacts == 0 {
		cfg.MaxFacts = 100
	}
	if cfg.ConfidenceThreshold == 0 {
		cfg.ConfidenceThreshold = 0.7
	}

	u := &Updater{
		storage:            storage,
		provider:           provider,
		modelName:          cfg.ModelName,
		debounce:           cfg.Debounce,
		maxFacts:           cfg.MaxFacts,
		confidenceThreshold: cfg.ConfidenceThreshold,
		notify:             make(chan struct{}, 1),
	}

	go u.worker()

	return u
}

// Queue adds a memory update request to the queue.
func (u *Updater) Queue(req UpdateRequest) {
	u.mu.Lock()
	u.queue = append(u.queue, req)
	u.mu.Unlock()

	// Non-blocking signal to worker.
	select {
	case u.notify <- struct{}{}:
	default:
	}
}

// worker runs in the background, processing queued memory updates.
func (u *Updater) worker() {
	for range u.notify {
		// Debounce: wait for the debounce period to elapse.
		time.Sleep(u.debounce)

		// Drain the queue.
		u.mu.Lock()
		reqs := u.queue
		u.queue = nil
		u.mu.Unlock()

		for _, req := range reqs {
			if err := u.processUpdate(req); err != nil {
				slog.Error("memory update failed",
					"error", err,
					"thread_id", req.ThreadID,
					"user_id", req.UserID,
				)
			}
		}
	}
}

// processUpdate handles a single memory update request.
func (u *Updater) processUpdate(req UpdateRequest) error {
	filtered := filterMessagesForMemory(req.Messages)
	if len(filtered) == 0 {
		return nil
	}

	// Need at least one user and one assistant message.
	hasUser, hasAssistant := false, false
	for _, m := range filtered {
		if m.Role == "user" {
			hasUser = true
		}
		if m.Role == "assistant" {
			hasAssistant = true
		}
	}
	if !hasUser || !hasAssistant {
		return nil
	}

	// Load current memory.
	currentMemory := u.storage.Load(req.UserID)

	// Build the prompt.
	conversationText := formatConversationForUpdate(filtered)
	if strings.TrimSpace(conversationText) == "" {
		return nil
	}

	correctionHint := ""
	if req.Correction {
		correctionHint = "IMPORTANT: Explicit correction signals were detected in this conversation. " +
			"Pay special attention to what the agent got wrong, what the user corrected, " +
			"and record the correct approach as a fact with category " +
			"\"correction\" and confidence >= 0.95 when appropriate."
	}
	if req.Reinforcement {
		hint := "IMPORTANT: Positive reinforcement signals were detected in this conversation. " +
			"The user explicitly confirmed the agent's approach was correct or helpful. " +
			"Record the confirmed approach, style, or preference as a fact with category " +
			"\"preference\" or \"behavior\" and confidence >= 0.9 when appropriate."
		if correctionHint != "" {
			correctionHint += "\n" + hint
		} else {
			correctionHint = hint
		}
	}

	memoryJSON, _ := json.MarshalIndent(currentMemory, "", "  ")

	prompt := fmt.Sprintf(memoryUpdatePrompt,
		string(memoryJSON),
		conversationText,
		correctionHint,
	)

	// Call the LLM.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	modelName := u.modelName
	if modelName == "" {
		modelName = "gpt-4o-mini" // default to a small model for memory updates
	}

	resp, err := u.provider.Invoke(ctx, &model.Request{
		System:   "You are a memory management system. Return ONLY valid JSON, no explanation or markdown.",
		Messages: []message.Message{message.NewUserMessage(prompt)},
		Model:    modelName,
	})
	if err != nil {
		return fmt.Errorf("llm invoke: %w", err)
	}

	// Parse and apply the update.
	updateData, err := parseMemoryUpdateResponse(resp.Message.Text())
	if err != nil {
		return fmt.Errorf("parse update: %w", err)
	}

	updated := applyUpdates(currentMemory, updateData, req.ThreadID, u.maxFacts, u.confidenceThreshold)

	if err := u.storage.Save(req.UserID, updated); err != nil {
		return fmt.Errorf("save: %w", err)
	}

	slog.Info("memory updated",
		"user_id", req.UserID,
		"thread_id", req.ThreadID,
		"new_facts", len(updateData.NewFacts),
		"facts_to_remove", len(updateData.FactsToRemove),
	)

	return nil
}

// ---------------------------------------------------------------------------
// Memory update prompt
// ---------------------------------------------------------------------------

const memoryUpdatePrompt = `You are a memory management system. Your task is to analyze a conversation and update the user's memory profile.

Current Memory State:
<current_memory>
%s
</current_memory>

New Conversation to Process:
<conversation>
%s
</conversation>

Instructions:
1. Analyze the conversation for important information about the user
2. Extract relevant facts, preferences, and context with specific details (numbers, names, technologies)
3. Update the memory sections as needed

%s

Memory Section Guidelines:
- workContext: Professional role, company, key projects, main technologies (2-3 sentences)
- personalContext: Languages, communication preferences, key interests (1-2 sentences)
- topOfMind: Multiple ongoing focus areas and priorities (3-5 sentences)
- recentMonths: Detailed summary of recent activities (4-6 sentences)
- earlierContext: Important historical patterns (3-5 sentences)
- longTermBackground: Persistent background and foundational context (2-4 sentences)

Facts Extraction:
- Categories: preference, knowledge, context, behavior, goal, correction
- Confidence 0.9-1.0: Explicitly stated facts
- Confidence 0.7-0.8: Strongly implied
- Confidence 0.5-0.6: Inferred patterns (use sparingly)

Output Format (JSON):
{
  "user": {
    "workContext": { "summary": "...", "shouldUpdate": true/false },
    "personalContext": { "summary": "...", "shouldUpdate": true/false },
    "topOfMind": { "summary": "...", "shouldUpdate": true/false }
  },
  "history": {
    "recentMonths": { "summary": "...", "shouldUpdate": true/false },
    "earlierContext": { "summary": "...", "shouldUpdate": true/false },
    "longTermBackground": { "summary": "...", "shouldUpdate": true/false }
  },
  "newFacts": [
    { "content": "...", "category": "preference|knowledge|context|behavior|goal|correction", "confidence": 0.0-1.0 }
  ],
  "factsToRemove": ["fact_id_1", "fact_id_2"]
}

Return ONLY valid JSON, no explanation or markdown.`

// ---------------------------------------------------------------------------
// Update parsing and application
// ---------------------------------------------------------------------------

// memoryUpdate is the parsed LLM response for a memory update.
type memoryUpdate struct {
	User           memoryUserUpdate `json:"user"`
	History        memoryHistUpdate `json:"history"`
	NewFacts       []memoryNewFact  `json:"newFacts"`
	FactsToRemove  []string         `json:"factsToRemove"`
}

type memoryUserUpdate struct {
	WorkContext     memorySectionUpdate `json:"workContext"`
	PersonalContext memorySectionUpdate `json:"personalContext"`
	TopOfMind       memorySectionUpdate `json:"topOfMind"`
}

type memoryHistUpdate struct {
	RecentMonths       memorySectionUpdate `json:"recentMonths"`
	EarlierContext     memorySectionUpdate `json:"earlierContext"`
	LongTermBackground memorySectionUpdate `json:"longTermBackground"`
}

type memorySectionUpdate struct {
	Summary     string `json:"summary"`
	ShouldUpdate bool   `json:"shouldUpdate"`
}

type memoryNewFact struct {
	Content     string  `json:"content"`
	Category    string  `json:"category"`
	Confidence  float64 `json:"confidence"`
	SourceError string  `json:"sourceError,omitempty"`
}

// parseMemoryUpdateResponse extracts the JSON update from the LLM response.
func parseMemoryUpdateResponse(text string) (*memoryUpdate, error) {
	// Find the first valid JSON object in the response.
	text = strings.TrimSpace(text)

	// Try the whole text first.
	var update memoryUpdate
	if err := json.Unmarshal([]byte(text), &update); err == nil {
		return &update, nil
	}

	// Scan for a JSON object.
	decoder := json.NewDecoder(strings.NewReader(text))
	for {
		// Find the next '{'
		var offset int
		for i, ch := range text[offset:] {
			if ch == '{' {
				_ = i // found
				break
			}
		}

		if err := decoder.Decode(&update); err == nil {
			return &update, nil
		}
		break
	}

	// Last resort: regex find a JSON blob.
	re := regexp.MustCompile(`\{[\s\S]*\}`)
	match := re.FindString(text)
	if match != "" {
		if err := json.Unmarshal([]byte(match), &update); err == nil {
			return &update, nil
		}
	}

	return nil, fmt.Errorf("no valid memory update JSON found in response")
}

// applyUpdates merges the LLM-generated updates into the current memory.
func applyUpdates(current Data, update *memoryUpdate, threadID string, maxFacts int, confidenceThreshold float64) Data {
	now := nowISO()

	// Update user sections.
	applySectionUpdate(&current.User.WorkContext, update.User.WorkContext, now)
	applySectionUpdate(&current.User.PersonalContext, update.User.PersonalContext, now)
	applySectionUpdate(&current.User.TopOfMind, update.User.TopOfMind, now)

	// Update history sections.
	applySectionUpdate(&current.History.RecentMonths, update.History.RecentMonths, now)
	applySectionUpdate(&current.History.EarlierContext, update.History.EarlierContext, now)
	applySectionUpdate(&current.History.LongTermBackground, update.History.LongTermBackground, now)

	// Remove facts.
	toRemove := make(map[string]bool)
	for _, id := range update.FactsToRemove {
		toRemove[id] = true
	}
	if len(toRemove) > 0 {
		filtered := make([]Fact, 0, len(current.Facts))
		for _, f := range current.Facts {
			if !toRemove[f.ID] {
				filtered = append(filtered, f)
			}
		}
		current.Facts = filtered
	}

	// Add new facts (deduplicate by content).
	existingContent := make(map[string]bool)
	for _, f := range current.Facts {
		key := strings.ToLower(strings.TrimSpace(f.Content))
		if key != "" {
			existingContent[key] = true
		}
	}

	for _, nf := range update.NewFacts {
		if nf.Confidence < confidenceThreshold {
			continue
		}
		content := strings.TrimSpace(nf.Content)
		if content == "" {
			continue
		}
		key := strings.ToLower(content)
		if existingContent[key] {
			continue
		}

		cat := strings.TrimSpace(nf.Category)
		if cat == "" {
			cat = "context"
		}

		conf := nf.Confidence
		if math.IsNaN(conf) || math.IsInf(conf, 0) || conf < 0 || conf > 1 {
			continue
		}

		fact := Fact{
			ID:         "fact_" + uuid.New().String()[:8],
			Content:    content,
			Category:   cat,
			Confidence: conf,
			CreatedAt:  now,
			Source:     threadID,
		}
		if nf.SourceError != "" {
			fact.SourceError = nf.SourceError
		}

		current.Facts = append(current.Facts, fact)
		existingContent[key] = true
	}

	// Enforce max facts limit.
	if len(current.Facts) > maxFacts {
		// Sort by confidence descending, keep top N.
		sorted := make([]Fact, len(current.Facts))
		copy(sorted, current.Facts)
		for i := 0; i < len(sorted)-1; i++ {
			for j := i + 1; j < len(sorted); j++ {
				if sorted[j].Confidence > sorted[i].Confidence {
					sorted[i], sorted[j] = sorted[j], sorted[i]
				}
			}
		}
		current.Facts = sorted[:maxFacts]
	}

	return current
}

func applySectionUpdate(section *ContextSection, update memorySectionUpdate, now string) {
	if update.ShouldUpdate && strings.TrimSpace(update.Summary) != "" {
		section.Summary = strings.TrimSpace(update.Summary)
		section.UpdatedAt = now
	}
}

// ---------------------------------------------------------------------------
// Message filtering and signal detection
// ---------------------------------------------------------------------------

// filterMessagesForMemory keeps only user inputs and final assistant responses.
func filterMessagesForMemory(msgs []message.Message) []message.Message {
	filtered := make([]message.Message, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "user" {
			// Skip hidden middleware messages.
			if hide, _ := m.GetAdditional("hide_from_ui", false).(bool); hide {
				continue
			}
			filtered = append(filtered, m)
		} else if m.Role == "assistant" {
			// Skip assistant messages with tool calls (intermediate).
			if len(m.ToolCalls()) > 0 {
				continue
			}
			filtered = append(filtered, m)
		}
	}
	return filtered
}

var correctionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bthat(?:'s| is) (?:wrong|incorrect)\b`),
	regexp.MustCompile(`(?i)\byou misunderstood\b`),
	regexp.MustCompile(`(?i)\btry again\b`),
	regexp.MustCompile(`不对`),
	regexp.MustCompile(`你理解错了`),
	regexp.MustCompile(`重试`),
}

var reinforcementPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\byes[,.]?\s+(?:exactly|perfect|that(?:'s| is) (?:right|correct|it))\b`),
	regexp.MustCompile(`(?i)\bperfect(?:[.!?]|$)`),
	regexp.MustCompile(`(?i)\bexactly\s+(?:right|correct)\b`),
	regexp.MustCompile(`对[，,]?\s*就是这样`),
	regexp.MustCompile(`完全正确`),
}

// DetectCorrection checks if recent user messages contain explicit corrections.
func DetectCorrection(msgs []message.Message) bool {
	recent := recentUserMessages(msgs, 6)
	for _, m := range recent {
		text := m.Text()
		for _, pat := range correctionPatterns {
			if pat.MatchString(text) {
				return true
			}
		}
	}
	return false
}

// DetectReinforcement checks if recent user messages contain positive reinforcement.
func DetectReinforcement(msgs []message.Message) bool {
	recent := recentUserMessages(msgs, 6)
	for _, m := range recent {
		text := m.Text()
		for _, pat := range reinforcementPatterns {
			if pat.MatchString(text) {
				return true
			}
		}
	}
	return false
}

func recentUserMessages(msgs []message.Message, n int) []message.Message {
	var result []message.Message
	for i := len(msgs) - 1; i >= 0 && len(result) < n; i-- {
		if msgs[i].Role == "user" {
			result = append(result, msgs[i])
		}
	}
	return result
}

// formatConversationForUpdate formats messages for the memory update prompt.
func formatConversationForUpdate(msgs []message.Message) string {
	var lines []string
	for _, m := range msgs {
		text := m.Text()
		if text == "" {
			continue
		}
		// Truncate long messages.
		if len(text) > 1000 {
			text = text[:1000] + "..."
		}
		switch m.Role {
		case "user":
			lines = append(lines, "User: "+text)
		case "assistant":
			lines = append(lines, "Assistant: "+text)
		}
	}
	return strings.Join(lines, "\n\n")
}
