package tool

import (
	"context"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
)

func TestFuncTool(t *testing.T) {
	echo := Func{
		Fn: func(_ context.Context, _ state.State, input any) (message.Message, error) {
			return message.NewToolMessage("call-1", "echo result", false), nil
		},
		ToolName:   "echo",
		ToolDesc:   "Echoes back the input",
		ToolParams: map[string]any{"type": "object"},
	}

	if echo.Name() != "echo" {
		t.Fatalf("expected name 'echo', got %q", echo.Name())
	}
	def := echo.Definition()
	if def.Name != "echo" {
		t.Fatalf("expected def name 'echo', got %q", def.Name)
	}
}

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	tool1 := Func{ToolName: "t1", ToolDesc: "tool 1"}
	tool2 := Func{ToolName: "t2", ToolDesc: "tool 2"}
	r.Register(tool1)
	r.Register(tool2)

	if len(r.List()) != 2 {
		t.Fatalf("expected 2 tools, got %d", len(r.List()))
	}
	if r.Get("t1") == nil || r.Get("t2") == nil {
		t.Fatal("expected both tools to be found")
	}
	if r.Get("nonexistent") != nil {
		t.Fatal("expected nil for nonexistent tool")
	}
}

func TestRegistryDuplicatePanics(t *testing.T) {
	r := NewRegistry()
	r.Register(Func{ToolName: "dup", ToolDesc: "first"})
	defer func() {
		if rec := recover(); rec == nil {
			t.Fatal("expected panic on duplicate registration")
		}
	}()
	r.Register(Func{ToolName: "dup", ToolDesc: "second"})
}

func TestRegistryDefinitions(t *testing.T) {
	r := NewRegistry()
	r.Register(Func{ToolName: "a", ToolDesc: "desc a", ToolParams: map[string]any{"type": "object"}})
	r.Register(Func{ToolName: "b", ToolDesc: "desc b"})

	defs := r.Definitions()
	if len(defs) != 2 {
		t.Fatalf("expected 2 defs, got %d", len(defs))
	}
	if defs[0].Name != "a" || defs[1].Name != "b" {
		t.Fatalf("unexpected def order: %v", defs)
	}
}
