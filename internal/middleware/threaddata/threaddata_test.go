package threaddata

import (
	"context"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
)

func TestHookName(t *testing.T) {
	m := New(DefaultConfig())
	if m.HookName() != "thread_data" {
		t.Errorf("HookName() = %q, want thread_data", m.HookName())
	}
}

func TestEnabled(t *testing.T) {
	m := New(Config{Enabled: true})
	if !m.Enabled(context.Background()) {
		t.Error("should be enabled")
	}
}

func TestBeforeAgentWithThreadID(t *testing.T) {
	m := New(Config{Enabled: true})
	ctx := context.WithValue(context.Background(), "thread_id", "thread-123")
	s := state.State{}

	update, err := m.BeforeAgent(ctx, s)
	if err != nil {
		t.Fatalf("BeforeAgent: %v", err)
	}
	if update == nil {
		t.Fatal("expected non-nil update")
	}
	if update.Private["thread_id"] != "thread-123" {
		t.Errorf("thread_id = %v, want thread-123", update.Private["thread_id"])
	}
}

func TestBeforeAgentWithNoThreadID(t *testing.T) {
	m := New(Config{Enabled: true})
	s := state.State{}

	update, err := m.BeforeAgent(context.Background(), s)
	if err != nil {
		t.Fatalf("BeforeAgent: %v", err)
	}
	if update != nil {
		t.Error("expected nil update when no thread_id")
	}
}

func TestBeforeAgentWithTitle(t *testing.T) {
	m := New(Config{Enabled: true})
	ctx := context.WithValue(context.Background(), "thread_id", "thread-456")
	s := state.State{Title: "My Thread"}

	update, err := m.BeforeAgent(ctx, s)
	if err != nil {
		t.Fatalf("BeforeAgent: %v", err)
	}
	if update.Private["thread_title"] != "My Thread" {
		t.Errorf("thread_title = %v, want My Thread", update.Private["thread_title"])
	}
}
