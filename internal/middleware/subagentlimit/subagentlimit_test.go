package subagentlimit

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
)

func TestHookName(t *testing.T) {
	m := New(DefaultConfig())
	if m.HookName() != "subagent_limit" {
		t.Errorf("HookName() = %q, want subagent_limit", m.HookName())
	}
}

func TestEnabled(t *testing.T) {
	m := New(Config{Enabled: true})
	if !m.Enabled(context.Background()) {
		t.Error("should be enabled")
	}
	m2 := New(Config{Enabled: false})
	if m2.Enabled(context.Background()) {
		t.Error("should be disabled")
	}
}

func TestBeforeAgentInitializesCounter(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	update, err := m.BeforeAgent(context.Background(), s)
	if err != nil {
		t.Fatalf("BeforeAgent: %v", err)
	}
	if update == nil {
		t.Fatal("expected non-nil update")
	}
	counter, ok := update.Private["subagent_count"]
	if !ok {
		t.Fatal("expected subagent_count in private state")
	}
	atomicVal, ok := counter.(*atomic.Int64)
	if !ok || atomicVal == nil {
		t.Fatal("expected *atomic.Int64 counter")
	}
}

func TestBeforeToolAllowsDelegateTask(t *testing.T) {
	m := New(Config{Enabled: true, MaxInvocations: 2})
	s := state.State{
		Private: map[string]any{
			"subagent_count": func() *atomic.Int64 { v := atomic.Int64{}; return &v }(),
		},
	}
	call := message.ToolUseBlock{Name: "delegate_task"}
	if err := m.BeforeTool(context.Background(), s, call); err != nil {
		t.Errorf("first call should be allowed, got: %v", err)
	}
}

func TestBeforeToolRejectsOverLimit(t *testing.T) {
	m := New(Config{Enabled: true, MaxInvocations: 1})
	// Set counter to already-at-limit value.
	var count atomic.Int64
	count.Store(1)
	s := state.State{
		Private: map[string]any{
			"subagent_count": &count,
		},
	}
	call := message.ToolUseBlock{Name: "delegate_task"}
	err := m.BeforeTool(context.Background(), s, call)
	if err == nil {
		t.Error("expected error when over limit")
	}
}

func TestBeforeToolIgnoresOtherTools(t *testing.T) {
	m := New(Config{Enabled: true, MaxInvocations: 0})
	s := state.State{
		Private: map[string]any{
			"subagent_count": func() *atomic.Int64 { v := atomic.Int64{}; return &v }(),
		},
	}
	call := message.ToolUseBlock{Name: "shell"}
	if err := m.BeforeTool(context.Background(), s, call); err != nil {
		t.Errorf("non-delegate_task should be allowed, got: %v", err)
	}
}

func TestBeforeToolNoCounter(t *testing.T) {
	m := New(Config{Enabled: true, MaxInvocations: 0})
	s := state.State{}
	call := message.ToolUseBlock{Name: "delegate_task"}
	// No counter in state — should allow (graceful degradation).
	if err := m.BeforeTool(context.Background(), s, call); err != nil {
		t.Errorf("no counter should allow, got: %v", err)
	}
}

func TestAfterToolNoOp(t *testing.T) {
	m := New(DefaultConfig())
	s := state.State{}
	result := message.NewToolMessage("id", "ok", false)
	update, err := m.AfterTool(context.Background(), s, result)
	if err != nil {
		t.Fatalf("AfterTool: %v", err)
	}
	if update != nil {
		t.Error("AfterTool should return nil update")
	}
}
