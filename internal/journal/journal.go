// Package journal provides per-run event recording and persistence.
//
// The Journal captures structured events during an agent run — LLM requests
// and responses, tool invocations, middleware actions — and persists them to
// SQLite for post-run debugging, audit, and replay.
//
// Design notes:
//   - Events are written synchronously (buffered via a slice) to avoid
//     blocking the agent loop.  The caller flushes at the end of each run.
//   - Token usage is accumulated in memory and written when the run completes.
//   - The event schema is simple: thread_id, run_id, event_type, category,
//     content (JSON), metadata (JSON), seq (auto-increment).
package journal

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/alaninnovates/maia/internal/model"
)

// ---------------------------------------------------------------------------
// Event types
// ---------------------------------------------------------------------------

const (
	EventTypeRunStart      = "run.start"
	EventTypeRunEnd        = "run.end"
	EventTypeRunError      = "run.error"
	EventTypeLLMRequest    = "llm.request"
	EventTypeLLMResponse   = "llm.response"
	EventTypeLLMError      = "llm.error"
	EventTypeToolStart     = "tool.start"
	EventTypeToolResult    = "tool.result"
	EventTypeMiddleware    = "middleware"
)

const (
	CategoryTrace     = "trace"
	CategoryMessage   = "message"
	CategoryMiddleware = "middleware"
)

// Event is a structured record of something that happened during a run.
type Event struct {
	ThreadID  string         `json:"thread_id"`
	RunID     string         `json:"run_id"`
	EventType string         `json:"event_type"`
	Category  string         `json:"category"`
	Content   any            `json:"content"`
	Metadata  map[string]any `json:"metadata,omitempty"`
	Seq       int            `json:"seq"`
	CreatedAt string         `json:"created_at"`
}

// ---------------------------------------------------------------------------
// Journal
// ---------------------------------------------------------------------------

// Journal captures events for a single agent run.
type Journal struct {
	threadID string
	runID    string

	mu     sync.Mutex
	buffer []Event
	seq    int

	// Token accumulators.
	totalInputTokens  int
	totalOutputTokens int
	totalTokens       int
	llmCallCount      int

	// Caller-bucketed token accumulators.
	leadAgentTokens  int
	subagentTokens   int
	middlewareTokens int

	// Per-model token accumulator.
	tokensByModel map[string]*modelTokenUsage
}

type modelTokenUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

// New creates a new Journal for a specific run.
func New(threadID, runID string) *Journal {
	return &Journal{
		threadID:      threadID,
		runID:         runID,
		tokensByModel: make(map[string]*modelTokenUsage),
	}
}

// Record appends an event to the in-memory buffer.
func (j *Journal) Record(eventType, category string, content any, metadata map[string]any) {
	j.mu.Lock()
	defer j.mu.Unlock()

	j.seq++
	evt := Event{
		ThreadID:  j.threadID,
		RunID:     j.runID,
		EventType: eventType,
		Category:  category,
		Content:   content,
		Metadata:  metadata,
		Seq:       j.seq,
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	j.buffer = append(j.buffer, evt)
}

// RecordLLMUsage accumulates token usage from an LLM response.
func (j *Journal) RecordLLMUsage(usage model.Usage, model string, caller string) {
	j.mu.Lock()
	defer j.mu.Unlock()

	total := usage.InputTokens + usage.OutputTokens
	if total <= 0 {
		return
	}

	j.totalInputTokens += usage.InputTokens
	j.totalOutputTokens += usage.OutputTokens
	j.totalTokens += total
	j.llmCallCount++

	// Caller bucket.
	switch {
	case len(caller) >= 9 && caller[:9] == "subagent:":
		j.subagentTokens += total
	case len(caller) >= 11 && caller[:11] == "middleware:":
		j.middlewareTokens += total
	default:
		j.leadAgentTokens += total
	}

	// Per-model bucket.
	modelName := model
	if modelName == "" {
		modelName = "unknown"
	}
	bucket, ok := j.tokensByModel[modelName]
	if !ok {
		bucket = &modelTokenUsage{}
		j.tokensByModel[modelName] = bucket
	}
	bucket.InputTokens += usage.InputTokens
	bucket.OutputTokens += usage.OutputTokens
	bucket.TotalTokens += total
}

// Flush writes all buffered events to the SQLite database.
func (j *Journal) Flush(ctx context.Context, db *sql.DB) error {
	j.mu.Lock()
	events := j.buffer
	j.buffer = nil
	j.mu.Unlock()

	if len(events) == 0 {
		return nil
	}

	// Ensure schema.
	if _, err := db.ExecContext(ctx, eventSchema); err != nil {
		return fmt.Errorf("ensure event schema: %w", err)
	}

	// Batch insert.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO run_events (thread_id, run_id, seq, event_type, category, content, metadata, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("prepare insert: %w", err)
	}
	defer stmt.Close()

	for _, evt := range events {
		contentJSON, _ := json.Marshal(evt.Content)
		metadataJSON, _ := json.Marshal(evt.Metadata)
		_, err := stmt.ExecContext(ctx,
			evt.ThreadID, evt.RunID, evt.Seq, evt.EventType, evt.Category,
			string(contentJSON), string(metadataJSON), evt.CreatedAt,
		)
		if err != nil {
			return fmt.Errorf("insert event: %w", err)
		}
	}

	return tx.Commit()
}

// TokenSummary returns the accumulated token usage data for the run.
func (j *Journal) TokenSummary() TokenSummary {
	j.mu.Lock()
	defer j.mu.Unlock()

	byModel := make(map[string]map[string]int, len(j.tokensByModel))
	for name, u := range j.tokensByModel {
		byModel[name] = map[string]int{
			"input_tokens":  u.InputTokens,
			"output_tokens": u.OutputTokens,
			"total_tokens":  u.TotalTokens,
		}
	}

	return TokenSummary{
		TotalInputTokens:  j.totalInputTokens,
		TotalOutputTokens: j.totalOutputTokens,
		TotalTokens:       j.totalTokens,
		LLMCallCount:      j.llmCallCount,
		LeadAgentTokens:   j.leadAgentTokens,
		SubagentTokens:    j.subagentTokens,
		MiddlewareTokens:  j.middlewareTokens,
		TokensByModel:     byModel,
	}
}

// RunID returns the run ID for this journal.
func (j *Journal) RunID() string { return j.runID }

// ThreadID returns the thread ID for this journal.
func (j *Journal) ThreadID() string { return j.threadID }

// ---------------------------------------------------------------------------
// Token summary
// ---------------------------------------------------------------------------

// TokenSummary holds the accumulated token usage for a run.
type TokenSummary struct {
	TotalInputTokens  int                          `json:"total_input_tokens"`
	TotalOutputTokens int                          `json:"total_output_tokens"`
	TotalTokens       int                          `json:"total_tokens"`
	LLMCallCount      int                          `json:"llm_call_count"`
	LeadAgentTokens   int                          `json:"lead_agent_tokens"`
	SubagentTokens    int                          `json:"subagent_tokens"`
	MiddlewareTokens  int                          `json:"middleware_tokens"`
	TokensByModel     map[string]map[string]int    `json:"tokens_by_model"`
}

// ---------------------------------------------------------------------------
// SQLite schema and queries
// ---------------------------------------------------------------------------

const eventSchema = `
CREATE TABLE IF NOT EXISTS run_events (
    event_id    INTEGER PRIMARY KEY AUTOINCREMENT,
    thread_id   TEXT    NOT NULL,
    run_id      TEXT    NOT NULL,
    seq         INTEGER NOT NULL,
    event_type  TEXT    NOT NULL,
    category    TEXT    NOT NULL,
    content     TEXT    NOT NULL DEFAULT '{}',
    metadata    TEXT    NOT NULL DEFAULT '{}',
    created_at  TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_events_thread_id ON run_events(thread_id);
CREATE INDEX IF NOT EXISTS idx_events_run_id ON run_events(run_id);
CREATE INDEX IF NOT EXISTS idx_events_thread_run ON run_events(thread_id, run_id);
`

// QueryEvents retrieves events for a run from the database.
func QueryEvents(ctx context.Context, db *sql.DB, threadID, runID string, limit int) ([]Event, error) {
	if _, err := db.ExecContext(ctx, eventSchema); err != nil {
		return nil, fmt.Errorf("ensure event schema: %w", err)
	}

	if limit <= 0 {
		limit = 500
	}

	rows, err := db.QueryContext(ctx,
		`SELECT thread_id, run_id, seq, event_type, category, content, metadata, created_at
		 FROM run_events
		 WHERE thread_id = ? AND run_id = ?
		 ORDER BY seq ASC
		 LIMIT ?`,
		threadID, runID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("query events: %w", err)
	}
	defer rows.Close()

	var events []Event
	for rows.Next() {
		var evt Event
		var contentJSON, metadataJSON string
		if err := rows.Scan(&evt.ThreadID, &evt.RunID, &evt.Seq, &evt.EventType, &evt.Category, &contentJSON, &metadataJSON, &evt.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		json.Unmarshal([]byte(contentJSON), &evt.Content)
		json.Unmarshal([]byte(metadataJSON), &evt.Metadata)
		events = append(events, evt)
	}
	return events, rows.Err()
}

// QueryTokenUsageByThread aggregates token usage across all runs for a thread.
func QueryTokenUsageByThread(ctx context.Context, db *sql.DB, threadID string) (*TokenSummary, error) {
	if _, err := db.ExecContext(ctx, eventSchema); err != nil {
		return nil, fmt.Errorf("ensure event schema: %w", err)
	}

	// Find all llm.response events for the thread and sum up tokens.
	rows, err := db.QueryContext(ctx,
		`SELECT metadata FROM run_events
		 WHERE thread_id = ? AND event_type = ?`,
		threadID, EventTypeLLMResponse,
	)
	if err != nil {
		return nil, fmt.Errorf("query token usage: %w", err)
	}
	defer rows.Close()

	summary := &TokenSummary{
		TokensByModel: make(map[string]map[string]int),
	}

	for rows.Next() {
		var metadataJSON string
		if err := rows.Scan(&metadataJSON); err != nil {
			return nil, fmt.Errorf("scan metadata: %w", err)
		}

		var meta map[string]any
		if err := json.Unmarshal([]byte(metadataJSON), &meta); err != nil {
			continue
		}

		usage := extractUsageFromMeta(meta)
		modelName := "unknown"
		if v, ok := meta["model"].(string); ok && v != "" {
			modelName = v
		}
		caller := ""
		if v, ok := meta["caller"].(string); ok {
			caller = v
		}

		total := usage.InputTokens + usage.OutputTokens
		summary.TotalInputTokens += usage.InputTokens
		summary.TotalOutputTokens += usage.OutputTokens
		summary.TotalTokens += total
		summary.LLMCallCount++

		switch {
		case len(caller) >= 9 && caller[:9] == "subagent:":
			summary.SubagentTokens += total
		case len(caller) >= 11 && caller[:11] == "middleware:":
			summary.MiddlewareTokens += total
		default:
			summary.LeadAgentTokens += total
		}

		bucket, ok := summary.TokensByModel[modelName]
		if !ok {
			bucket = map[string]int{"input_tokens": 0, "output_tokens": 0, "total_tokens": 0}
			summary.TokensByModel[modelName] = bucket
		}
		bucket["input_tokens"] += usage.InputTokens
		bucket["output_tokens"] += usage.OutputTokens
		bucket["total_tokens"] += total
	}

	return summary, rows.Err()
}

// DeleteEventsByThread removes all events for a thread.
func DeleteEventsByThread(ctx context.Context, db *sql.DB, threadID string) error {
	_, err := db.ExecContext(ctx, "DELETE FROM run_events WHERE thread_id = ?", threadID)
	return err
}

// extractUsageFromMeta extracts token usage from event metadata.
func extractUsageFromMeta(meta map[string]any) model.Usage {
	var usage model.Usage
	if v, ok := meta["usage_input_tokens"].(float64); ok {
		usage.InputTokens = int(v)
	}
	if v, ok := meta["usage_output_tokens"].(float64); ok {
		usage.OutputTokens = int(v)
	}
	return usage
}

// LogEvent is a convenience function that logs an event and optionally records
// it to the journal stored in the context.
func LogEvent(ctx context.Context, j *Journal, eventType, category string, content any, metadata map[string]any) {
	if j == nil {
		return
	}
	j.Record(eventType, category, content, metadata)

	// Also log at debug level.
	slog.Debug("journal event",
		"event_type", eventType,
		"category", category,
		"thread_id", j.ThreadID(),
		"run_id", j.RunID(),
	)
}

// ---------------------------------------------------------------------------
// Context helpers
// ---------------------------------------------------------------------------

type contextKey struct{}

// WithJournal returns a context with the Journal attached.
func WithJournal(ctx context.Context, j *Journal) context.Context {
	return context.WithValue(ctx, contextKey{}, j)
}

// FromContext retrieves the Journal from the context, if present.
func FromContext(ctx context.Context) *Journal {
	if v := ctx.Value(contextKey{}); v != nil {
		if j, ok := v.(*Journal); ok {
			return j
		}
	}
	return nil
}
