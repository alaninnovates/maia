package journal

import (
	"context"
	"database/sql"
	"testing"

	"github.com/alaninnovates/maia/internal/model"
	_ "modernc.org/sqlite"
)

func TestJournalRecord(t *testing.T) {
	j := New("thread-1", "run-1")

	j.Record(EventTypeRunStart, CategoryTrace, map[string]any{"chain": "agent"}, nil)
	j.Record(EventTypeLLMRequest, CategoryMessage, "hello", map[string]any{"caller": "lead_agent"})
	j.Record(EventTypeLLMResponse, CategoryMessage, "hi there", map[string]any{"caller": "lead_agent"})

	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.buffer) != 3 {
		t.Fatalf("expected 3 buffered events, got %d", len(j.buffer))
	}
	if j.buffer[0].EventType != EventTypeRunStart {
		t.Errorf("event 0 type = %q, want run.start", j.buffer[0].EventType)
	}
	if j.buffer[1].Seq != 2 {
		t.Errorf("event 1 seq = %d, want 2", j.buffer[1].Seq)
	}
}

func TestJournalRecordLLMUsage(t *testing.T) {
	j := New("thread-1", "run-1")

	j.RecordLLMUsage(model.Usage{InputTokens: 100, OutputTokens: 50}, "gpt-4", "lead_agent")
	j.RecordLLMUsage(model.Usage{InputTokens: 200, OutputTokens: 100}, "gpt-4", "subagent:general")
	j.RecordLLMUsage(model.Usage{InputTokens: 50, OutputTokens: 25}, "claude-3", "middleware:title")

	summary := j.TokenSummary()
	if summary.TotalInputTokens != 350 {
		t.Errorf("TotalInputTokens = %d, want 350", summary.TotalInputTokens)
	}
	if summary.TotalOutputTokens != 175 {
		t.Errorf("TotalOutputTokens = %d, want 175", summary.TotalOutputTokens)
	}
	if summary.TotalTokens != 525 {
		t.Errorf("TotalTokens = %d, want 525", summary.TotalTokens)
	}
	if summary.LLMCallCount != 3 {
		t.Errorf("LLMCallCount = %d, want 3", summary.LLMCallCount)
	}
	if summary.LeadAgentTokens != 150 {
		t.Errorf("LeadAgentTokens = %d, want 150", summary.LeadAgentTokens)
	}
	if summary.SubagentTokens != 300 {
		t.Errorf("SubagentTokens = %d, want 300", summary.SubagentTokens)
	}
	if summary.MiddlewareTokens != 75 {
		t.Errorf("MiddlewareTokens = %d, want 75", summary.MiddlewareTokens)
	}

	gpt4, ok := summary.TokensByModel["gpt-4"]
	if !ok {
		t.Fatal("expected gpt-4 in tokens_by_model")
	}
	if gpt4["total_tokens"] != 450 {
		t.Errorf("gpt-4 total_tokens = %d, want 450", gpt4["total_tokens"])
	}
}

func TestJournalRecordLLMUsageZeroTokens(t *testing.T) {
	j := New("thread-1", "run-1")
	j.RecordLLMUsage(model.Usage{}, "gpt-4", "lead_agent")

	summary := j.TokenSummary()
	if summary.TotalTokens != 0 {
		t.Errorf("TotalTokens = %d, want 0", summary.TotalTokens)
	}
	if summary.LLMCallCount != 0 {
		t.Errorf("LLMCallCount = %d, want 0", summary.LLMCallCount)
	}
}

func TestJournalRecordLLMUsageUnknownModel(t *testing.T) {
	j := New("thread-1", "run-1")
	j.RecordLLMUsage(model.Usage{InputTokens: 50, OutputTokens: 25}, "", "lead_agent")

	summary := j.TokenSummary()
	if _, ok := summary.TokensByModel["unknown"]; !ok {
		t.Error("expected 'unknown' model bucket when model name is empty")
	}
}

func TestJournalFlush(t *testing.T) {
	db, err := openTestDB(t)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	j := New("thread-1", "run-1")
	j.Record(EventTypeRunStart, CategoryTrace, map[string]any{"chain": "agent"}, nil)
	j.Record(EventTypeLLMResponse, CategoryMessage, "response", map[string]any{
		"caller":              "lead_agent",
		"model":               "gpt-4",
		"usage_input_tokens":  100,
		"usage_output_tokens": 50,
	})

	if err := j.Flush(context.Background(), db); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	// Verify buffer is cleared.
	j.mu.Lock()
	if len(j.buffer) != 0 {
		t.Errorf("buffer should be empty after flush, got %d events", len(j.buffer))
	}
	j.mu.Unlock()

	// Query events back.
	events, err := QueryEvents(context.Background(), db, "thread-1", "run-1", 10)
	if err != nil {
		t.Fatalf("QueryEvents: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(events))
	}
	if events[0].EventType != EventTypeRunStart {
		t.Errorf("event 0 type = %q, want run.start", events[0].EventType)
	}
	if events[1].Seq != 2 {
		t.Errorf("event 1 seq = %d, want 2", events[1].Seq)
	}
}

func TestJournalFlushEmpty(t *testing.T) {
	db, err := openTestDB(t)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	j := New("thread-1", "run-1")
	if err := j.Flush(context.Background(), db); err != nil {
		t.Fatalf("Flush empty: %v", err)
	}
}

func TestQueryEventsEmpty(t *testing.T) {
	db, err := openTestDB(t)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	events, err := QueryEvents(context.Background(), db, "thread-1", "run-1", 10)
	if err != nil {
		t.Fatalf("QueryEvents: %v", err)
	}
	if len(events) != 0 {
		t.Errorf("expected 0 events for non-existent run, got %d", len(events))
	}
}

func TestQueryTokenUsageByThread(t *testing.T) {
	db, err := openTestDB(t)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	j := New("thread-1", "run-1")
	j.RecordLLMUsage(model.Usage{InputTokens: 100, OutputTokens: 50}, "gpt-4", "lead_agent")
	j.Record(EventTypeLLMResponse, CategoryMessage, "response", map[string]any{
		"caller":              "lead_agent",
		"model":               "gpt-4",
		"usage_input_tokens":  100,
		"usage_output_tokens": 50,
	})

	if err := j.Flush(context.Background(), db); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	summary, err := QueryTokenUsageByThread(context.Background(), db, "thread-1")
	if err != nil {
		t.Fatalf("QueryTokenUsageByThread: %v", err)
	}
	if summary.TotalTokens != 150 {
		t.Errorf("TotalTokens = %d, want 150", summary.TotalTokens)
	}
	if summary.LLMCallCount != 1 {
		t.Errorf("LLMCallCount = %d, want 1", summary.LLMCallCount)
	}
}

func TestDeleteEventsByThread(t *testing.T) {
	db, err := openTestDB(t)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	j := New("thread-1", "run-1")
	j.Record(EventTypeRunStart, CategoryTrace, nil, nil)
	j.Flush(context.Background(), db)

	if err := DeleteEventsByThread(context.Background(), db, "thread-1"); err != nil {
		t.Fatalf("DeleteEventsByThread: %v", err)
	}

	events, _ := QueryEvents(context.Background(), db, "thread-1", "run-1", 10)
	if len(events) != 0 {
		t.Errorf("expected 0 events after delete, got %d", len(events))
	}
}

func TestLogEvent(t *testing.T) {
	j := New("thread-1", "run-1")
	LogEvent(context.Background(), j, EventTypeToolStart, CategoryMessage, "shell", map[string]any{"tool": "shell"})

	j.mu.Lock()
	if len(j.buffer) != 1 {
		t.Fatalf("expected 1 event, got %d", len(j.buffer))
	}
	j.mu.Unlock()
}

func TestLogEventNil(t *testing.T) {
	// Should not panic with nil journal.
	LogEvent(context.Background(), nil, EventTypeRunStart, CategoryTrace, nil, nil)
}

func TestJournalRunIDThreadID(t *testing.T) {
	j := New("thread-42", "run-99")
	if j.RunID() != "run-99" {
		t.Errorf("RunID() = %q, want run-99", j.RunID())
	}
	if j.ThreadID() != "thread-42" {
		t.Errorf("ThreadID() = %q, want thread-42", j.ThreadID())
	}
}

// openTestDB creates an in-memory SQLite database for testing.
func openTestDB(t *testing.T) (*sql.DB, error) {
	t.Helper()
	return sql.Open("sqlite", t.TempDir()+"/test.db?_journal_mode=WAL&_busy_timeout=5000")
}
