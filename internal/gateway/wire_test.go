package gateway

import (
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
)

func TestRoleToLGType(t *testing.T) {
	tests := []struct {
		role string
		want string
	}{
		{"user", "human"},
		{"assistant", "ai"},
		{"system", "system"},
		{"tool", "tool"},
		{"remove", "remove"},
	}
	for _, tc := range tests {
		got := roleToAPIType(tc.role)
		if got != tc.want {
			t.Errorf("roleToAPIType(%q) = %q, want %q", tc.role, got, tc.want)
		}
	}
}

func TestLGTypeToRole(t *testing.T) {
	tests := []struct {
		typ  string
		want string
	}{
		{"human", "user"},
		{"ai", "assistant"},
		{"system", "system"},
		{"tool", "tool"},
		{"remove", "remove"},
	}
	for _, tc := range tests {
		got := apiTypeToRole(tc.typ)
		if got != tc.want {
			t.Errorf("apiTypeToRole(%q) = %q, want %q", tc.typ, got, tc.want)
		}
	}
}

func TestMessageToLG_SimpleText(t *testing.T) {
	m := message.NewUserMessage("Hello, world!")
	lgm := messageToAPI(m)

	if lgm.Type != "human" {
		t.Fatalf("expected type 'human', got %q", lgm.Type)
	}
	if lgm.Content != "Hello, world!" {
		t.Fatalf("expected content 'Hello, world!', got %v", lgm.Content)
	}
	if lgm.ID == "" {
		t.Fatal("expected non-empty ID")
	}
}

func TestMessageToLG_AssistantWithToolCalls(t *testing.T) {
	m := message.NewAssistantMessage(
		message.TextBlock("Let me check that"),
		message.ToolUseContentBlock("tc-1", "shell", map[string]any{"command": "ls"}),
	)
	lgm := messageToAPI(m)

	if lgm.Type != "ai" {
		t.Fatalf("expected type 'ai', got %q", lgm.Type)
	}
	if len(lgm.ToolCalls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(lgm.ToolCalls))
	}
	if lgm.ToolCalls[0].Name != "shell" {
		t.Fatalf("expected tool name 'shell', got %q", lgm.ToolCalls[0].Name)
	}
}

func TestMessageToLG_ToolResult(t *testing.T) {
	m := message.NewToolMessage("tc-1", "file contents here", false)
	lgm := messageToAPI(m)

	if lgm.Type != "tool" {
		t.Fatalf("expected type 'tool', got %q", lgm.Type)
	}
	if lgm.ToolCallID != "tc-1" {
		t.Fatalf("expected tool_call_id 'tc-1', got %q", lgm.ToolCallID)
	}
}

func TestMessagesToLG_FiltersReminders(t *testing.T) {
	user := message.NewUserMessage("Hello")
	reminder := message.NewUserMessage("Current date: 2024-01-01").SetAdditional("dynamic_context_reminder", true)
	assistant := message.NewAssistantTextMessage("Hi!")

	msgs := []message.Message{user, reminder, assistant}
	apiMsgs := messagesToAPI(msgs)

	// Should filter out the dynamic context reminder.
	if len(apiMsgs) != 2 {
		t.Fatalf("expected 2 messages (filtered reminder), got %d", len(apiMsgs))
	}
	if apiMsgs[0].Type != "human" {
		t.Fatalf("expected first message type 'human', got %q", apiMsgs[0].Type)
	}
	if apiMsgs[1].Type != "ai" {
		t.Fatalf("expected second message type 'ai', got %q", apiMsgs[1].Type)
	}
}

func TestStateToAPIThread(t *testing.T) {
	meta := ThreadMeta{
		ID:      "thread-123",
		Title:   "Test",
		Status:  "idle",
		Metadata: map[string]any{"agent_name": "test"},
	}
	s := state.State{
		Title:     "Test Thread",
		Messages:  []message.Message{message.NewUserMessage("hi")},
		Artifacts: []string{"/output/report.md"},
	}

	thread := stateToAPIThread(meta, s)
	if thread.ThreadID != "thread-123" {
		t.Fatalf("expected thread_id 'thread-123', got %q", thread.ThreadID)
	}
	if thread.Values.Title != "Test Thread" {
		t.Fatalf("expected title 'Test Thread', got %q", thread.Values.Title)
	}
	if len(thread.Values.Messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(thread.Values.Messages))
	}
	if len(thread.Values.Artifacts) != 1 {
		t.Fatalf("expected 1 artifact, got %d", len(thread.Values.Artifacts))
	}
}

func TestStateToAPIThreadState(t *testing.T) {
	meta := ThreadMeta{
		ID:     "thread-123",
		Status: "idle",
	}
	s := state.State{
		Title:    "Test",
		Messages: []message.Message{},
	}

	ts := stateToAPIThreadState(meta, s)
	if ts.Checkpoint.ThreadID != "thread-123" {
		t.Fatalf("expected checkpoint thread_id 'thread-123', got %q", ts.Checkpoint.ThreadID)
	}
	if ts.Checkpoint.CheckpointID == "" {
		t.Fatal("expected non-empty checkpoint_id")
	}
	if len(ts.Next) != 0 {
		t.Fatalf("expected empty next, got %v", ts.Next)
	}
}

func TestAPIMessageToState(t *testing.T) {
	lgm := APIMessage{
		Type:    "human",
		Content: "Hello from frontend",
	}
	m := apiMessageToState(lgm)

	if string(m.Role) != "user" {
		t.Fatalf("expected role 'user', got %q", m.Role)
	}
	if m.Text() != "Hello from frontend" {
		t.Fatalf("expected text 'Hello from frontend', got %q", m.Text())
	}
	if m.ID == "" {
		t.Fatal("expected generated ID")
	}
}

func TestAPIMessageToState_ComplexContent(t *testing.T) {
	lgm := APIMessage{
		Type: "human",
		Content: []any{
			map[string]any{"type": "text", "text": "Hello "},
			map[string]any{"type": "text", "text": "World"},
		},
		AdditionalKwargs: map[string]any{"files": []any{"file1.txt"}},
	}
	m := apiMessageToState(lgm)

	if string(m.Role) != "user" {
		t.Fatalf("expected role 'user', got %q", m.Role)
	}
	// Should have 2 text content blocks.
	if len(m.Content) != 2 {
		t.Fatalf("expected 2 content blocks, got %d", len(m.Content))
	}
}

func TestAPIMessageToState_ToolCalls(t *testing.T) {
	lgm := APIMessage{
		Type:    "ai",
		Content: "",
		ToolCalls: []APIToolCall{
			{Name: "shell", Args: map[string]any{"command": "ls"}, ID: "tc-1", Type: "tool_call"},
		},
	}
	m := apiMessageToState(lgm)

	if string(m.Role) != "assistant" {
		t.Fatalf("expected role 'assistant', got %q", m.Role)
	}
	if !m.HasToolCalls() {
		t.Fatal("expected tool calls")
	}
	calls := m.ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if calls[0].Name != "shell" {
		t.Fatalf("expected tool name 'shell', got %q", calls[0].Name)
	}
}
