package loopdetection

import (
	"context"
	"fmt"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/model"
	"github.com/alaninnovates/maia/internal/message"
)

func TestHashToolCallsDeterministic(t *testing.T) {
	calls := []message.ToolUseBlock{
		{ID: "1", Name: "read_file", Input: map[string]any{"path": "/tmp/test.txt"}},
		{ID: "2", Name: "shell", Input: map[string]any{"command": "ls"}},
	}
	h1 := hashToolCalls(calls)
	h2 := hashToolCalls(calls)
	if h1 != h2 {
		t.Errorf("hash not deterministic: %q vs %q", h1, h2)
	}
	if len(h1) != 12 {
		t.Errorf("hash length = %d, want 12", len(h1))
	}
}

func TestHashToolCallsOrderIndependent(t *testing.T) {
	calls1 := []message.ToolUseBlock{
		{ID: "1", Name: "read_file", Input: map[string]any{"path": "/a"}},
		{ID: "2", Name: "shell", Input: map[string]any{"command": "ls"}},
	}
	calls2 := []message.ToolUseBlock{
		{ID: "2", Name: "shell", Input: map[string]any{"command": "ls"}},
		{ID: "1", Name: "read_file", Input: map[string]any{"path": "/a"}},
	}
	if hashToolCalls(calls1) != hashToolCalls(calls2) {
		t.Error("hash should be order-independent")
	}
}

func TestAfterModelNoToolCalls(t *testing.T) {
	m := New(DefaultConfig())
	resp := message.NewAssistantTextMessage("Hello!")
	update, err := m.AfterModel(context.Background(), state.State{}, resp)
	if err != nil {
		t.Fatalf("AfterModel: %v", err)
	}
	if update != nil {
		t.Error("expected nil update for non-tool-call message")
	}
}

func TestAfterModelWarnThreshold(t *testing.T) {
	cfg := DefaultConfig()
	cfg.WarnThreshold = 2
	cfg.HardLimit = 4
	m := New(cfg)

	s := state.State{Private: map[string]any{"thread_id": "test-thread", "run_id": "run-1"}}
	callInput := map[string]any{"path": "/same/file"}
	resp := message.NewAssistantMessage(
		message.ToolUseContentBlock("tc-1", "read_file", callInput),
	)

	// First call: no warning.
	update, _ := m.AfterModel(context.Background(), s, resp)
	if update != nil {
		t.Error("expected nil on first call")
	}

	// Second call: should warn.
	update, _ = m.AfterModel(context.Background(), s, resp)
	if update != nil {
		t.Error("expected nil update (warning is queued, not returned)")
	}

	// Check that a pending warning was queued.
	m.mu.Lock()
	key := remKey{"test-thread", "run-1"}
	pending := m.pending[key]
	m.mu.Unlock()
	if len(pending) == 0 {
		t.Error("expected pending warning after warn threshold")
	}
}

func TestAfterModelHardLimit(t *testing.T) {
	cfg := DefaultConfig()
	cfg.WarnThreshold = 2
	cfg.HardLimit = 3
	m := New(cfg)

	s := state.State{Private: map[string]any{"thread_id": "t1", "run_id": "r1"}}
	callInput := map[string]any{"path": "/same"}
	resp := message.NewAssistantMessage(
		message.ToolUseContentBlock("tc-1", "read_file", callInput),
	)

	// Call 1, 2: below hard limit.
	m.AfterModel(context.Background(), s, resp)
	m.AfterModel(context.Background(), s, resp)

	// Call 3: should trigger hard stop.
	update, _ := m.AfterModel(context.Background(), s, resp)
	if update == nil {
		t.Fatal("expected hard-stop update")
	}
	// The returned message should be a text-only assistant message (no tool calls).
	if len(update.Messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(update.Messages))
	}
	if update.Messages[0].HasToolCalls() {
		t.Error("hard-stop message should not have tool calls")
	}
	if update.Private["loop_hard_stop"] != true {
		t.Error("expected loop_hard_stop in private")
	}
}

func TestAfterModelToolFreqLimit(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ToolFreqWarn = 3
	cfg.ToolFreqHard = 5
	m := New(cfg)

	s := state.State{Private: map[string]any{"thread_id": "t1", "run_id": "r1"}}

	// Call same tool with different args (different hash, but same tool type).
	for i := 0; i < 4; i++ {
		callInput := map[string]any{"path": fmt.Sprintf("/file/%d", i)}
		resp := message.NewAssistantMessage(
			message.ToolUseContentBlock("tc", "read_file", callInput),
		)
		m.AfterModel(context.Background(), s, resp)
	}

	// 5th call should trigger hard stop.
	callInput := map[string]any{"path": "/file/5"}
	resp := message.NewAssistantMessage(
		message.ToolUseContentBlock("tc", "read_file", callInput),
	)
	update, _ := m.AfterModel(context.Background(), s, resp)
	if update == nil {
		t.Fatal("expected tool-freq hard-stop update")
	}
	if update.Messages[0].HasToolCalls() {
		t.Error("tool-freq hard-stop should strip tool calls")
	}
}

func TestWrapModelCallInjectsWarning(t *testing.T) {
	cfg := DefaultConfig()
	cfg.WarnThreshold = 2
	m := New(cfg)

	// Manually queue a warning.
	key := remKey{"t1", "r1"}
	m.mu.Lock()
	m.pending[key] = []string{warningMsg}
	m.mu.Unlock()

	s := state.State{Private: map[string]any{"thread_id": "t1", "run_id": "r1"}}
	req := &model.Request{Messages: []message.Message{message.NewUserMessage("test")}}

	called := false
	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		called = true
		// The request should have the warning appended.
		if len(req.Messages) != 2 {
			t.Errorf("expected 2 messages (original + warning), got %d", len(req.Messages))
		}
		if len(req.Messages) > 1 {
			last := req.Messages[len(req.Messages)-1]
			if last.GetAdditional("loop_warning", false) != true {
				t.Error("warning message should have loop_warning=true")
			}
		}
		return &model.Response{Message: message.NewAssistantTextMessage("ok")}, nil
	}

	m.WrapModelCall(context.Background(), s, req, next)
	if !called {
		t.Error("next was not called")
	}
}

func TestWrapModelCallNoWarning(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{Private: map[string]any{"thread_id": "t1", "run_id": "r1"}}
	req := &model.Request{Messages: []message.Message{message.NewUserMessage("test")}}

	called := false
	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		called = true
		if len(req.Messages) != 1 {
			t.Errorf("expected 1 message (no warning), got %d", len(req.Messages))
		}
		return &model.Response{Message: message.NewAssistantTextMessage("ok")}, nil
	}

	m.WrapModelCall(context.Background(), s, req, next)
	if !called {
		t.Error("next was not called")
	}
}

func TestAfterAgentCleanup(t *testing.T) {
	m := New(DefaultConfig())

	// Queue a warning.
	key := remKey{"t1", "r1"}
	m.mu.Lock()
	m.pending[key] = []string{"warning"}
	m.mu.Unlock()

	s := state.State{Private: map[string]any{"thread_id": "t1", "run_id": "r1"}}
	m.AfterAgent(context.Background(), s)

	m.mu.Lock()
	_, exists := m.pending[key]
	m.mu.Unlock()
	if exists {
		t.Error("pending warning should be cleaned up after AfterAgent")
	}
}

func TestReset(t *testing.T) {
	m := New(DefaultConfig())

	// Add some state.
	m.history["t1"] = []string{"abc"}
	m.warned["t1"] = map[string]struct{}{"abc": {}}

	// Reset specific thread.
	m.Reset("t1")
	if len(m.history) != 0 {
		t.Error("expected history cleared for t1")
	}

	// Reset all.
	m.history["t2"] = []string{"def"}
	m.Reset("")
	if len(m.history) != 0 {
		t.Error("expected all history cleared")
	}
}

func TestDisabled(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = false
	m := New(cfg)

	if m.Enabled(context.Background()) {
		t.Error("should be disabled")
	}
}

func TestHookName(t *testing.T) {
	m := New(DefaultConfig())
	if m.HookName() != "loop_detection" {
		t.Errorf("HookName() = %q", m.HookName())
	}
}

func TestStableToolKey(t *testing.T) {
	tests := []struct {
		name  string
		input any
		want  string
	}{
		{"read_file", map[string]any{"path": "/tmp/test.txt"}, "/tmp/test.txt"},
		{"shell", map[string]any{"command": "ls -la"}, "command=ls -la"},
		{"unknown", map[string]any{"foo": "bar"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := stableToolKey(tt.name, tt.input)
			if tt.want != "" && got != tt.want {
				t.Errorf("stableToolKey(%q) = %q, want %q", tt.name, got, tt.want)
			}
		})
	}
}

func TestStripToolCalls(t *testing.T) {
	original := message.NewAssistantMessage(
		message.TextBlock("partial text"),
		message.ToolUseContentBlock("tc-1", "read_file", map[string]any{}),
	)
	stripped := stripToolCalls(original, "stop message")
	if stripped.HasToolCalls() {
		t.Error("stripped message should not have tool calls")
	}
	if !contains(stripped.Text(), "stop message") {
		t.Error("stripped message should contain stop message")
	}
	if !contains(stripped.Text(), "partial text") {
		t.Error("stripped message should preserve original text")
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsStr(s, substr))
}

func containsStr(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
