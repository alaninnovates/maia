package deferredtoolfilter

import (
	"context"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

func TestHookName(t *testing.T) {
	m := New(DefaultConfig())
	if m.HookName() != "deferred_tool_filter" {
		t.Errorf("HookName() = %q, want deferred_tool_filter", m.HookName())
	}
}

func TestEnabled(t *testing.T) {
	m := New(Config{Enabled: true})
	if !m.Enabled(context.Background()) {
		t.Error("should be enabled")
	}
}

func TestNoDeferredTools(t *testing.T) {
	m := New(Config{Enabled: true, DeferredTools: nil})
	req := &model.Request{
		Tools: []model.ToolDef{
			{Name: "shell"}, {Name: "read_file"},
		},
		Messages: []message.Message{message.NewUserMessage("hello")},
	}
	called := false
	resp, err := m.WrapModelCall(context.Background(), state.State{}, req, func(ctx context.Context, req *model.Request) (*model.Response, error) {
		called = true
		return &model.Response{Message: message.NewAssistantMessage(message.TextBlock("hi"))}, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !called {
		t.Error("next should be called")
	}
	if len(req.Tools) != 2 {
		t.Errorf("tools should not be filtered, got %d", len(req.Tools))
	}
	_ = resp
}

func TestFiltersDeferredTools(t *testing.T) {
	m := New(Config{Enabled: true, DeferredTools: []string{"web_search", "web_fetch"}})
	req := &model.Request{
		Tools: []model.ToolDef{
			{Name: "shell"}, {Name: "web_search"}, {Name: "web_fetch"},
		},
		Messages: []message.Message{message.NewUserMessage("hello")},
	}
	_, err := m.WrapModelCall(context.Background(), state.State{}, req, func(ctx context.Context, req *model.Request) (*model.Response, error) {
		return &model.Response{Message: message.NewAssistantMessage(message.TextBlock("hi"))}, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(req.Tools) != 1 || req.Tools[0].Name != "shell" {
		t.Errorf("expected only shell tool, got %v", req.Tools)
	}
}

func TestActivatesOnReference(t *testing.T) {
	m := New(Config{Enabled: true, DeferredTools: []string{"web_search"}})
	req := &model.Request{
		Tools: []model.ToolDef{
			{Name: "shell"}, {Name: "web_search"},
		},
		Messages: []message.Message{message.NewUserMessage("search for X")},
	}
	_, err := m.WrapModelCall(context.Background(), state.State{}, req, func(ctx context.Context, req *model.Request) (*model.Response, error) {
		return &model.Response{Message: message.NewAssistantMessage(message.TextBlock("I should use web_search for this"))}, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// The reference detection should find "web_search" in the response.
	newly := checkToolReferences("I should use web_search for this", map[string]bool{"web_search": true}, map[string]bool{})
	if len(newly) != 1 || !newly["web_search"] {
		t.Errorf("expected web_search to be activated, got %v", newly)
	}
}

func TestCheckToolReferences(t *testing.T) {
	deferred := map[string]bool{"web_search": true, "web_fetch": true}
	already := map[string]bool{}

	newly := checkToolReferences("let me web search for that", deferred, already)
	if len(newly) != 1 || !newly["web_search"] {
		t.Errorf("expected web_search, got %v", newly)
	}

	newly2 := checkToolReferences("no references here", deferred, already)
	if len(newly2) != 0 {
		t.Errorf("expected no activations, got %v", newly2)
	}
}
