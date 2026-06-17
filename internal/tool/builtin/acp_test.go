package builtin

import (
	"context"
	"os"
	"testing"

	"github.com/alaninnovates/maia/internal/config"
	"github.com/alaninnovates/maia/internal/agent/state"
)

func TestACPToolUnknownAgent(t *testing.T) {
	tool := NewACPTool(config.ACPConfig{
		Enabled: true,
		Agents: map[string]config.ACPAgentConfig{
			"codex": {
				Command:     "codex-acp",
				Description: "Codex coding agent",
			},
		},
	})

	result, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"agent":  "nonexistent",
		"prompt": "test",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(result.Content) == 0 {
		t.Fatal("expected error content")
	}

	// The tool returns an error message about unknown agent.
	found := false
	for _, c := range result.Content {
		if c.Text != "" && contains(c.Text, "unknown agent") {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected 'unknown agent' error in output")
	}
}

func TestACPToolMissingAgent(t *testing.T) {
	tool := NewACPTool(config.ACPConfig{
		Enabled: true,
		Agents:  map[string]config.ACPAgentConfig{},
	})

	_, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"prompt": "test",
	})
	if err == nil {
		t.Error("expected error for missing agent parameter")
	}
}

func TestACPToolMissingPrompt(t *testing.T) {
	tool := NewACPTool(config.ACPConfig{
		Enabled: true,
		Agents: map[string]config.ACPAgentConfig{
			"codex": {Command: "codex-acp", Description: "test"},
		},
	})

	_, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"agent": "codex",
	})
	if err == nil {
		t.Error("expected error for missing prompt parameter")
	}
}

func TestACPToolDefinition(t *testing.T) {
	tool := NewACPTool(config.ACPConfig{
		Enabled: true,
		Agents: map[string]config.ACPAgentConfig{
			"codex": {Command: "codex-acp", Description: "Codex coding agent"},
		},
	})

	if tool.Name() != "invoke_acp_agent" {
		t.Errorf("Name() = %q, want invoke_acp_agent", tool.Name())
	}

	def := tool.Definition()
	if def.Name != "invoke_acp_agent" {
		t.Errorf("Definition().Name = %q, want invoke_acp_agent", def.Name)
	}

	if def.Description == "" {
		t.Error("Description should not be empty")
	}

	// Description should mention the configured agent.
	if !contains(def.Description, "codex") {
		t.Error("Description should mention configured agents")
	}
}

func TestACPToolWorkspaceWithThreadID(t *testing.T) {
	tool := NewACPTool(config.ACPConfig{
		Enabled:      true,
		WorkspaceDir: t.TempDir(),
		Agents: map[string]config.ACPAgentConfig{
			"echo": {Command: "nonexistent-for-testing", Description: "test"},
		},
	})

	// The workspace directory should be created per-thread.
	ctx := context.WithValue(context.Background(), "thread_id", "thread-42")
	_, _ = tool.Execute(ctx, state.State{}, map[string]any{
		"agent":  "echo",
		"prompt": "test",
	})

	// The workspace dir should have been created (even though the command fails).
	expected := tool.workspaceDir + "/thread-42"
	if _, err := os.Stat(expected); os.IsNotExist(err) {
		t.Errorf("workspace directory %q should have been created", expected)
	}
}
