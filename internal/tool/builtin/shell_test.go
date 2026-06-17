package builtin

import (
	"context"
	"strings"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
)

func newTestShellTool(t *testing.T) *ShellTool {
	t.Helper()
	sb, err := NewSandbox(t.TempDir())
	if err != nil {
		t.Fatalf("new sandbox: %v", err)
	}
	return NewShellTool(sb, DefaultShellConfig())
}

func TestShellToolBasic(t *testing.T) {
	tool := newTestShellTool(t)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"command": "echo hello world",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	if msg.Role != "tool" {
		t.Fatalf("expected tool role, got %q", msg.Role)
	}
	if !strings.Contains(msg.Text(), "hello world") {
		t.Fatalf("expected output to contain 'hello world', got %q", msg.Text())
	}
}

func TestShellToolExitCode(t *testing.T) {
	tool := newTestShellTool(t)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"command": "exit 42",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(msg.Text(), "exit code: 42") {
		t.Fatalf("expected exit code in output, got %q", msg.Text())
	}
}

func TestShellToolStderr(t *testing.T) {
	tool := newTestShellTool(t)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"command": "echo error >&2",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(msg.Text(), "error") {
		t.Fatalf("expected stderr in output, got %q", msg.Text())
	}
}

func TestShellToolMissingCommand(t *testing.T) {
	tool := newTestShellTool(t)

	_, err := tool.Execute(context.Background(), state.State{}, map[string]any{})
	if err == nil {
		t.Fatal("expected error for missing command")
	}
}

func TestShellToolBlockedCommand(t *testing.T) {
	tool := newTestShellTool(t)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"command": "rm -rf /",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(msg.Text(), "blocked") {
		t.Fatalf("expected blocked message, got %q", msg.Text())
	}
}

func TestShellToolNoOutput(t *testing.T) {
	tool := newTestShellTool(t)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"command": "true",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(msg.Text(), "no output") {
		t.Fatalf("expected 'no output' for empty result, got %q", msg.Text())
	}
}

func TestShellToolDefinition(t *testing.T) {
	tool := newTestShellTool(t)
	def := tool.Definition()
	if def.Name != "shell" {
		t.Fatalf("expected name 'shell', got %q", def.Name)
	}
	if def.Parameters == nil {
		t.Fatal("expected non-nil parameters")
	}
}

func TestShellToolWorkingDirectory(t *testing.T) {
	tool := newTestShellTool(t)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"command": "pwd",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(msg.Text(), tool.sandbox.Root) {
		t.Fatalf("expected pwd to be sandbox root %q, got %q", tool.sandbox.Root, msg.Text())
	}
}
