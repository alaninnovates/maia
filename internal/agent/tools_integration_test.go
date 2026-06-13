package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/middleware/dynamiccontext"
	mwtitle "github.com/alaninnovates/maia/internal/middleware/title"
	"github.com/alaninnovates/maia/internal/model/fake"
	"github.com/alaninnovates/maia/internal/tool"
	"github.com/alaninnovates/maia/internal/tool/builtin"
)

// noopMemoryProvider is defined in integration_test.go in this package.

func TestAgentWithShellTool(t *testing.T) {
	provider := fake.NewProvider(
		fake.ToolCallResponse("tc-1", "shell", map[string]any{"command": "echo hello"}),
		fake.SimpleResponse("I ran the shell command and it printed 'hello'"),
	)

	sandbox, err := builtin.NewSandbox(t.TempDir())
	if err != nil {
		t.Fatalf("create sandbox: %v", err)
	}

	tools := tool.NewRegistry()
	tools.Register(builtin.NewShellTool(sandbox, builtin.DefaultShellConfig()))

	agent := New(provider, tools, nil, Config{})

	s := state.State{
		Messages: []message.Message{message.NewUserMessage("Run echo hello")},
	}

	result, err := agent.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have: user + assistant(tool_call) + tool_result + assistant(text)
	if len(result.Messages) != 4 {
		t.Fatalf("expected 4 messages, got %d", len(result.Messages))
	}

	// Tool result should contain the echo output.
	toolMsg := result.Messages[2]
	if toolMsg.Role != "tool" {
		t.Fatalf("expected tool message at index 2, got role %q", toolMsg.Role)
	}
	if toolMsg.Text() == "" {
		t.Fatal("expected non-empty tool result")
	}

	// Last message should be the final assistant response.
	last := result.LastMessage()
	if last.Role != "assistant" {
		t.Fatalf("expected assistant role, got %q", last.Role)
	}
}

func TestAgentWithWriteAndReadFile(t *testing.T) {
	provider := fake.NewProvider(
		fake.ToolCallResponse("tc-1", "write_file", map[string]any{
			"path":    "/outputs/test.txt",
			"content": "Hello, file system!",
		}),
		fake.SimpleResponse("I've written the file successfully."),
	)

	sandbox, err := builtin.NewSandbox(t.TempDir())
	if err != nil {
		t.Fatalf("create sandbox: %v", err)
	}

	tools := tool.NewRegistry()
	tools.Register(builtin.NewWriteFileTool(sandbox))
	tools.Register(builtin.NewReadFileTool(sandbox))

	agent := New(provider, tools, nil, Config{})

	s := state.State{
		Messages: []message.Message{message.NewUserMessage("Write a test file")},
	}

	_, err = agent.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Verify the file was actually written.
	resolved, _ := sandbox.ResolvePath("/outputs/test.txt")
	data, err := os.ReadFile(resolved)
	if err != nil {
		t.Fatalf("file not found: %v", err)
	}
	if string(data) != "Hello, file system!" {
		t.Fatalf("expected 'Hello, file system!', got %q", string(data))
	}
}

func TestAgentWithFullStack(t *testing.T) {
	// Full stack: dynamic context + title middleware + shell tool.
	provider := fake.NewProvider(
		fake.ToolCallResponse("tc-1", "shell", map[string]any{"command": "mkdir -p outputs && echo done > outputs/status.txt"}),
		fake.SimpleResponse("I've created the output directory and status file."),
	)

	sandbox, _ := builtin.NewSandbox(t.TempDir())

	tools := tool.NewRegistry()
	tools.Register(builtin.NewShellTool(sandbox, builtin.DefaultShellConfig()))
	tools.Register(builtin.NewReadFileTool(sandbox))
	tools.Register(builtin.NewWriteFileTool(sandbox))
	tools.Register(builtin.NewListFilesTool(sandbox))
	tools.Register(builtin.NewPresentFilesTool(sandbox))

	dynamicCtx := dynamiccontext.New(dynamiccontext.DefaultConfig(), noopMemoryProvider{})
	titleMw := mwtitle.New(mwtitle.DefaultConfig(), nil)

	agent := New(provider, tools, hook.List{dynamicCtx, titleMw}, Config{})

	s := state.State{
		Messages: []message.Message{message.NewUserMessage("Create a status file")},
	}

	result, err := agent.Run(context.Background(), s)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Title should be set.
	if result.Title == "" {
		t.Fatal("expected title to be set by title middleware")
	}

	// Shell tool should have executed — verify the file was created.
	resolved, _ := sandbox.ResolvePath("/outputs/status.txt")
	if _, err := os.Stat(resolved); os.IsNotExist(err) {
		t.Fatal("expected status.txt to be created by shell tool")
	}

	// Last message should be final assistant text.
	last := result.LastMessage()
	if last == nil || last.Role != "assistant" {
		t.Fatalf("expected final assistant message, got %v", last)
	}

	t.Logf("Title: %q", result.Title)
	t.Logf("Messages: %d", len(result.Messages))
	t.Logf("Sandbox dir: %s", sandbox.Root)

	// List the files that were created.
	entries, _ := os.ReadDir(filepath.Join(sandbox.Root, "outputs"))
	for _, e := range entries {
		t.Logf("  outputs/%s", e.Name())
	}
}
