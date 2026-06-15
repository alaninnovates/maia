package todo

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// ---------------------------------------------------------------------------
// write_todos tool tests
// ---------------------------------------------------------------------------

func TestExecuteWriteTodos(t *testing.T) {
	args := `{"todos":[{"content":"Set up project","status":"completed"},{"content":"Write tests","status":"in_progress"},{"content":"Deploy","status":"pending"}]}`

	update, err := ExecuteWriteTodos(json.RawMessage(args))
	if err != nil {
		t.Fatalf("ExecuteWriteTodos: %v", err)
	}

	if len(update.Todos) != 3 {
		t.Fatalf("Todos count = %d, want 3", len(update.Todos))
	}
	if update.Todos[0].Content != "Set up project" {
		t.Errorf("Todos[0].Content = %q", update.Todos[0].Content)
	}
	if update.Todos[0].Status != "completed" {
		t.Errorf("Todos[0].Status = %q", update.Todos[0].Status)
	}
	if update.Todos[1].Status != "in_progress" {
		t.Errorf("Todos[1].Status = %q", update.Todos[1].Status)
	}
}

func TestExecuteWriteTodosInvalidStatus(t *testing.T) {
	args := `{"todos":[{"content":"Task","status":"invalid"}]}`

	_, err := ExecuteWriteTodos(json.RawMessage(args))
	if err == nil {
		t.Error("expected error for invalid status")
	}
}

func TestExecuteWriteTodosInvalidJSON(t *testing.T) {
	_, err := ExecuteWriteTodos(json.RawMessage(`not json`))
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestWriteTodosToolDef(t *testing.T) {
	def := WriteTodosToolDef()
	if def.Name != "write_todos" {
		t.Errorf("Name = %q", def.Name)
	}
	if def.Description == "" {
		t.Error("Description is empty")
	}
	if def.Parameters == nil {
		t.Error("Parameters is nil")
	}
}

// ---------------------------------------------------------------------------
// BeforeModel (context-loss detection) tests
// ---------------------------------------------------------------------------

func TestBeforeModelNoTodos(t *testing.T) {
	m := New(DefaultConfig())
	msgs := []message.Message{message.NewUserMessage("hello")}
	s := state.State{}

	result, err := m.BeforeModel(context.Background(), s, msgs)
	if err != nil {
		t.Fatalf("BeforeModel: %v", err)
	}
	if len(result) != len(msgs) {
		t.Errorf("expected same messages, got %d vs %d", len(result), len(msgs))
	}
}

func TestBeforeModelWithWriteTodosVisible(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{
		Todos: []state.TodoItem{
			{Content: "Task 1", Status: "pending"},
		},
	}
	msgs := []message.Message{
		message.NewUserMessage("help me"),
		{ID: "ai1", Role: "assistant", Content: []message.ContentBlock{message.ToolUseContentBlock("tc1", "write_todos", map[string]any{})}},
	}

	result, err := m.BeforeModel(context.Background(), s, msgs)
	if err != nil {
		t.Fatalf("BeforeModel: %v", err)
	}
	// Should not inject a reminder since write_todos is visible.
	if len(result) != len(msgs) {
		t.Errorf("expected %d messages, got %d", len(msgs), len(result))
	}
}

func TestBeforeModelContextLossDetection(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{
		Todos: []state.TodoItem{
			{Content: "Task 1", Status: "pending"},
			{Content: "Task 2", Status: "in_progress"},
		},
	}
	// Messages without write_todos — simulates summarization scrolling it out.
	msgs := []message.Message{
		message.NewUserMessage("continue"),
		message.NewAssistantMessage(message.TextBlock("working on it")),
	}

	result, err := m.BeforeModel(context.Background(), s, msgs)
	if err != nil {
		t.Fatalf("BeforeModel: %v", err)
	}

	// Should inject a reminder message.
	if len(result) != len(msgs)+1 {
		t.Fatalf("expected %d messages, got %d", len(msgs)+1, len(result))
	}

	reminder := result[len(result)-1]
	if reminder.Role != "user" {
		t.Errorf("reminder role = %q, want 'user'", reminder.Role)
	}
	if reminder.Name != "todo_reminder" {
		t.Errorf("reminder name = %q, want 'todo_reminder'", reminder.Name)
	}
	text := reminder.Text()
	if text == "" {
		t.Error("reminder text is empty")
	}
	// Should contain the todo items.
	if !contains(text, "Task 1") || !contains(text, "Task 2") {
		t.Error("reminder should contain todo items")
	}
	// Should be hidden from UI.
	if hide, _ := reminder.GetAdditional("hide_from_ui", false).(bool); !hide {
		t.Error("reminder should have hide_from_ui=true")
	}
}

func TestBeforeModelNoDoubleReminder(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{
		Todos: []state.TodoItem{{Content: "Task", Status: "pending"}},
	}
	// Already has a todo_reminder in messages.
	msgs := []message.Message{
		message.NewUserMessage("continue"),
		{ID: "r1", Role: "user", Name: "todo_reminder", Content: []message.ContentBlock{message.TextBlock("reminder")}},
	}

	result, err := m.BeforeModel(context.Background(), s, msgs)
	if err != nil {
		t.Fatalf("BeforeModel: %v", err)
	}
	if len(result) != len(msgs) {
		t.Errorf("should not double-inject reminder, got %d messages", len(result))
	}
}

// ---------------------------------------------------------------------------
// AfterModel (premature-exit prevention) tests
// ---------------------------------------------------------------------------

func TestAfterModelNoTodos(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	resp := message.NewAssistantMessage(message.TextBlock("done"))

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("AfterModel: %v", err)
	}
	if update != nil {
		t.Error("should return nil when no todos")
	}
}

func TestAfterModelAllCompleted(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{
		Todos: []state.TodoItem{
			{Content: "Task 1", Status: "completed"},
			{Content: "Task 2", Status: "completed"},
		},
	}
	resp := message.NewAssistantMessage(message.TextBlock("all done"))

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("AfterModel: %v", err)
	}
	if update != nil {
		t.Error("should return nil when all todos completed")
	}
}

func TestAfterModelHasToolCalls(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{
		Todos: []state.TodoItem{{Content: "Task", Status: "pending"}},
	}
	// Assistant with tool calls (not a final response).
	resp := message.NewAssistantMessage(message.ToolUseContentBlock("tc1", "shell", map[string]any{}))

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("AfterModel: %v", err)
	}
	if update != nil {
		t.Error("should return nil when model has tool calls")
	}
}

func TestAfterModelIncompleteTodos(t *testing.T) {
	m := New(DefaultConfig())
	ctx := context.WithValue(context.Background(), "thread_id", "t1")
	ctx = context.WithValue(ctx, "run_id", "r1")

	s := state.State{
		Todos: []state.TodoItem{
			{Content: "Completed task", Status: "completed"},
			{Content: "Pending task", Status: "pending"},
		},
	}
	resp := message.NewAssistantMessage(message.TextBlock("I'm done"))

	update, err := m.AfterModel(ctx, s, resp)
	if err != nil {
		t.Fatalf("AfterModel: %v", err)
	}
	if update == nil {
		t.Fatal("should return update for incomplete todos")
	}

	// Should set todo_force_model signal.
	if update.Private == nil {
		t.Fatal("Private should not be nil")
	}
	forceVal, ok := update.Private["todo_force_model"].(bool)
	if !ok || !forceVal {
		t.Error("todo_force_model should be true")
	}

	// Check that a completion reminder was queued.
	m.mu.Lock()
	key := remKey{threadID: "t1", runID: "r1"}
	pending := m.pending[key]
	m.mu.Unlock()
	if len(pending) == 0 {
		t.Error("completion reminder should be queued")
	}
}

func TestAfterModelMaxReminders(t *testing.T) {
	m := New(Config{Enabled: true, MaxCompletionReminders: 1})
	ctx := context.WithValue(context.Background(), "thread_id", "t1")
	ctx = context.WithValue(ctx, "run_id", "r1")

	s := state.State{
		Todos: []state.TodoItem{{Content: "Task", Status: "pending"}},
	}
	resp := message.NewAssistantMessage(message.TextBlock("done"))

	// First call should queue reminder.
	update1, _ := m.AfterModel(ctx, s, resp)
	if update1 == nil {
		t.Fatal("first call should return update")
	}

	// Second call should be capped.
	update2, _ := m.AfterModel(ctx, s, resp)
	if update2 != nil {
		t.Error("second call should be nil (max reminders reached)")
	}
}

func TestAfterModelParallelWriteTodos(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}

	// Assistant with two write_todos calls.
	resp := message.NewAssistantMessage(
		message.ToolUseContentBlock("tc1", "write_todos", map[string]any{}),
		message.ToolUseContentBlock("tc2", "write_todos", map[string]any{}),
	)

	update, err := m.AfterModel(context.Background(), s, resp)
	if err != nil {
		t.Fatalf("AfterModel: %v", err)
	}
	if update == nil {
		t.Fatal("should return error messages for parallel write_todos")
	}

	// Should return error messages.
	if len(update.Messages) != 2 {
		t.Fatalf("expected 2 error messages, got %d", len(update.Messages))
	}
	for _, msg := range update.Messages {
		if msg.Role != "tool" {
			t.Errorf("error message role = %q, want 'tool'", msg.Role)
		}
		if !contains(msg.Text(), "never be called multiple times in parallel") {
			t.Errorf("error message should mention parallel: %q", msg.Text())
		}
	}
}

// ---------------------------------------------------------------------------
// WrapModelCall tests
// ---------------------------------------------------------------------------

func TestWrapModelCallNoReminders(t *testing.T) {
	m := New(DefaultConfig())
	called := false
	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		called = true
		return &model.Response{}, nil
	}

	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("hello")},
	}

	_, err := m.WrapModelCall(context.Background(), state.State{}, req, next)
	if err != nil {
		t.Fatalf("WrapModelCall: %v", err)
	}
	if !called {
		t.Error("next should have been called")
	}
}

func TestWrapModelCallWithReminders(t *testing.T) {
	m := New(DefaultConfig())
	ctx := context.WithValue(context.Background(), "thread_id", "t1")
	ctx = context.WithValue(ctx, "run_id", "r1")

	// Queue a reminder.
	key := remKey{threadID: "t1", runID: "r1"}
	m.mu.Lock()
	m.pending[key] = []string{"<system_reminder>Complete your todos!</system_reminder>"}
	m.mu.Unlock()

	var capturedMsgs []message.Message
	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		capturedMsgs = req.Messages
		return &model.Response{}, nil
	}

	req := &model.Request{
		Messages: []message.Message{message.NewUserMessage("hello")},
	}

	_, err := m.WrapModelCall(ctx, state.State{}, req, next)
	if err != nil {
		t.Fatalf("WrapModelCall: %v", err)
	}

	// Should have injected the reminder.
	if len(capturedMsgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(capturedMsgs))
	}
	reminder := capturedMsgs[1]
	if reminder.Name != "todo_completion_reminder" {
		t.Errorf("reminder name = %q", reminder.Name)
	}
	if hide, _ := reminder.GetAdditional("hide_from_ui", false).(bool); !hide {
		t.Error("reminder should be hidden from UI")
	}
}

// ---------------------------------------------------------------------------
// AfterAgent (cleanup) tests
// ---------------------------------------------------------------------------

func TestAfterAgentCleanup(t *testing.T) {
	m := New(DefaultConfig())
	ctx := context.WithValue(context.Background(), "thread_id", "t1")
	ctx = context.WithValue(ctx, "run_id", "r1")

	// Queue a reminder.
	key := remKey{threadID: "t1", runID: "r1"}
	m.mu.Lock()
	m.pending[key] = []string{"reminder"}
	m.reminderCounts[key] = 1
	m.mu.Unlock()

	update, err := m.AfterAgent(ctx, state.State{})
	if err != nil {
		t.Fatalf("AfterAgent: %v", err)
	}
	if update != nil {
		t.Error("AfterAgent should return nil")
	}

	// Pending reminders should be cleared.
	m.mu.Lock()
	if len(m.pending[key]) != 0 {
		t.Error("pending reminders should be cleared")
	}
	if m.reminderCounts[key] != 0 {
		t.Error("reminder counts should be cleared")
	}
	m.mu.Unlock()
}

// ---------------------------------------------------------------------------
// Helper tests
// ---------------------------------------------------------------------------

func TestHasWriteTodosInMessages(t *testing.T) {
	tests := []struct {
		name     string
		msgs     []message.Message
		expected bool
	}{
		{
			"with write_todos",
			[]message.Message{
				{ID: "ai1", Role: "assistant", Content: []message.ContentBlock{message.ToolUseContentBlock("tc1", "write_todos", map[string]any{})}},
			},
			true,
		},
		{
			"with other tool",
			[]message.Message{
				{ID: "ai1", Role: "assistant", Content: []message.ContentBlock{message.ToolUseContentBlock("tc1", "shell", map[string]any{})}},
			},
			false,
		},
		{
			"no tools",
			[]message.Message{
				message.NewUserMessage("hello"),
				message.NewAssistantMessage(message.TextBlock("hi")),
			},
			false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := hasWriteTodosInMessages(tt.msgs)
			if got != tt.expected {
				t.Errorf("hasWriteTodosInMessages = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestFormatTodos(t *testing.T) {
	todos := []state.TodoItem{
		{Content: "Set up project", Status: "completed"},
		{Content: "Write tests", Status: "in_progress"},
		{Content: "Deploy", Status: "pending"},
	}
	result := formatTodos(todos)
	if !contains(result, "[completed] Set up project") {
		t.Error("missing completed todo")
	}
	if !contains(result, "[in_progress] Write tests") {
		t.Error("missing in_progress todo")
	}
	if !contains(result, "[pending] Deploy") {
		t.Error("missing pending todo")
	}
}

func TestFormatCompletionReminder(t *testing.T) {
	todos := []state.TodoItem{
		{Content: "Done task", Status: "completed"},
		{Content: "Remaining task", Status: "pending"},
	}
	result := formatCompletionReminder(todos)
	if !contains(result, "incomplete todo items") {
		t.Error("missing incomplete hint")
	}
	if contains(result, "Done task") {
		t.Error("completed tasks should not appear in completion reminder")
	}
	if !contains(result, "Remaining task") {
		t.Error("pending tasks should appear in completion reminder")
	}
}

func TestCountIncomplete(t *testing.T) {
	todos := []state.TodoItem{
		{Content: "A", Status: "completed"},
		{Content: "B", Status: "in_progress"},
		{Content: "C", Status: "pending"},
	}
	if countIncomplete(todos) != 2 {
		t.Errorf("countIncomplete = %d, want 2", countIncomplete(todos))
	}
}

func contains(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
