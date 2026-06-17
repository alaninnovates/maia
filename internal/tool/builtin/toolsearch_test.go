package builtin

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
	"github.com/alaninnovates/maia/internal/tool"
)

// mockTool is a simple tool for testing tool_search.
type mockSearchableTool struct {
	name string
	desc string
}

func (m *mockSearchableTool) Name() string { return m.name }
func (m *mockSearchableTool) Description() string { return m.desc }
func (m *mockSearchableTool) Definition() model.ToolDef {
	return model.ToolDef{Name: m.name, Description: m.desc}
}
func (m *mockSearchableTool) Execute(ctx context.Context, s state.State, input any) (message.Message, error) {
	return message.NewToolMessage("", "ok", false), nil
}

func TestToolSearchToolName(t *testing.T) {
	tool := NewToolSearchTool(nil)
	if tool.Name() != "tool_search" {
		t.Errorf("Name() = %q, want tool_search", tool.Name())
	}
}

func TestToolSearchMissingQuery(t *testing.T) {
	tool := NewToolSearchTool(nil)
	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !contains(msg.Text(), "Error") {
		t.Errorf("expected error message, got %q", msg.Text())
	}
}

func TestToolSearchNoRegistry(t *testing.T) {
	tool := NewToolSearchTool(nil)
	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{"query": "file"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !contains(msg.Text(), "Error") {
		t.Errorf("expected error for nil registry, got %q", msg.Text())
	}
}

func TestToolSearchFindsByName(t *testing.T) {
	reg := tool.NewRegistry()
	reg.Register(&mockSearchableTool{name: "read_file", desc: "Read file contents"})
	reg.Register(&mockSearchableTool{name: "shell", desc: "Run shell commands"})

	searchTool := NewToolSearchTool(reg)
	msg, err := searchTool.Execute(context.Background(), state.State{}, map[string]any{"query": "file"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var result map[string]any
	json.Unmarshal([]byte(msg.Text()), &result)
	tools, _ := result["tools"].([]any)
	if len(tools) < 1 {
		t.Errorf("expected at least 1 result, got %d", len(tools))
	}
}

func TestToolSearchFindsByDescription(t *testing.T) {
	reg := tool.NewRegistry()
	reg.Register(&mockSearchableTool{name: "shell", desc: "Execute bash commands in the sandbox"})
	reg.Register(&mockSearchableTool{name: "web_search", desc: "Search the web for information"})

	searchTool := NewToolSearchTool(reg)
	msg, err := searchTool.Execute(context.Background(), state.State{}, map[string]any{"query": "web"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var result map[string]any
	json.Unmarshal([]byte(msg.Text()), &result)
	total, _ := result["total"].(float64)
	if total < 1 {
		t.Errorf("expected at least 1 result, got %v", total)
	}
}
