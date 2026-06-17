package builtin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/model"
)

func TestReadFileTool(t *testing.T) {
	dir := t.TempDir()
	sb, _ := NewSandbox(dir)
	tool := NewReadFileTool(sb)

	// Write a test file.
	os.MkdirAll(filepath.Join(dir, "outputs"), 0o755)
	os.WriteFile(filepath.Join(dir, "outputs", "test.txt"), []byte("hello world"), 0o644)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"path": "/outputs/test.txt",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(msg.Text(), "hello world") {
		t.Fatalf("expected 'hello world', got %q", msg.Text())
	}
}

func TestReadFileTool_NotFound(t *testing.T) {
	sb, _ := NewSandbox(t.TempDir())
	tool := NewReadFileTool(sb)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"path": "/nonexistent.txt",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(msg.Text(), "Error") {
		t.Fatalf("expected error for nonexistent file, got %q", msg.Text())
	}
}

func TestReadFileTool_LineOffset(t *testing.T) {
	dir := t.TempDir()
	sb, _ := NewSandbox(dir)
	tool := NewReadFileTool(sb)

	os.WriteFile(filepath.Join(dir, "test.txt"), []byte("line1\nline2\nline3\nline4\nline5"), 0o644)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"path":   "/test.txt",
		"offset": 3.0,
		"limit":  2.0,
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(msg.Text(), "line3") || !strings.Contains(msg.Text(), "line4") {
		t.Fatalf("expected lines 3-4, got %q", msg.Text())
	}
	if strings.Contains(msg.Text(), "line1") {
		t.Fatalf("should not contain line1, got %q", msg.Text())
	}
}

func TestWriteFileTool(t *testing.T) {
	sb, _ := NewSandbox(t.TempDir())
	tool := NewWriteFileTool(sb)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"path":    "/outputs/hello.txt",
		"content": "Hello, World!",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(msg.Text(), "Successfully") {
		t.Fatalf("expected success, got %q", msg.Text())
	}

	// Verify the file was written.
	resolved, _ := sb.ResolvePath("/outputs/hello.txt")
	data, err := os.ReadFile(resolved)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(data) != "Hello, World!" {
		t.Fatalf("expected 'Hello, World!', got %q", string(data))
	}
}

func TestWriteFileTool_Append(t *testing.T) {
	sb, _ := NewSandbox(t.TempDir())
	tool := NewWriteFileTool(sb)

	// Write initial content.
	tool.Execute(context.Background(), state.State{}, map[string]any{
		"path":    "/log.txt",
		"content": "first\n",
	})

	// Append more content.
	tool.Execute(context.Background(), state.State{}, map[string]any{
		"path":    "/log.txt",
		"content": "second\n",
		"append":  true,
	})

	resolved, _ := sb.ResolvePath("/log.txt")
	data, _ := os.ReadFile(resolved)
	if !strings.Contains(string(data), "first") || !strings.Contains(string(data), "second") {
		t.Fatalf("expected both 'first' and 'second', got %q", string(data))
	}
}

func TestWriteFileTool_CreatesDirectories(t *testing.T) {
	sb, _ := NewSandbox(t.TempDir())
	tool := NewWriteFileTool(sb)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"path":    "/deep/nested/dir/file.txt",
		"content": "deep file",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(msg.Text(), "Successfully") {
		t.Fatalf("expected success, got %q", msg.Text())
	}
}

func TestListFilesTool(t *testing.T) {
	dir := t.TempDir()
	sb, _ := NewSandbox(dir)
	tool := NewListFilesTool(sb)

	// Create some files.
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("bb"), 0o644)
	os.MkdirAll(filepath.Join(dir, "subdir"), 0o755)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"path": "/",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(msg.Text(), "a.txt") || !strings.Contains(msg.Text(), "b.txt") || !strings.Contains(msg.Text(), "subdir") {
		t.Fatalf("expected file listing, got %q", msg.Text())
	}
}

func TestListFilesTool_EmptyDir(t *testing.T) {
	sb, _ := NewSandbox(t.TempDir())
	tool := NewListFilesTool(sb)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"path": "/",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(msg.Text(), "Empty") {
		t.Fatalf("expected empty directory message, got %q", msg.Text())
	}
}

func TestPresentFilesTool(t *testing.T) {
	dir := t.TempDir()
	sb, _ := NewSandbox(dir)
	tool := NewPresentFilesTool(sb)

	// Create a file.
	os.MkdirAll(filepath.Join(dir, "outputs"), 0o755)
	os.WriteFile(filepath.Join(dir, "outputs", "report.md"), []byte("# Report"), 0o644)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"filepaths": []any{"/outputs/report.md"},
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(msg.Text(), "Successfully") {
		t.Fatalf("expected success, got %q", msg.Text())
	}

	// Check artifacts in additional_kwargs.
	artifacts, ok := msg.GetAdditional("artifacts", nil).([]string)
	if !ok || len(artifacts) != 1 {
		t.Fatalf("expected 1 artifact, got %v", artifacts)
	}
}

func TestPresentFilesTool_NotFound(t *testing.T) {
	sb, _ := NewSandbox(t.TempDir())
	tool := NewPresentFilesTool(sb)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"filepaths": []any{"/nonexistent.txt"},
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(msg.Text(), "file not found") {
		t.Fatalf("expected file not found error, got %q", msg.Text())
	}
}

func TestAllToolDefinitions(t *testing.T) {
	sb, _ := NewSandbox(t.TempDir())

	tools := []struct {
		name string
		def  model.ToolDef
	}{
		{name: NewReadFileTool(sb).Name(), def: NewReadFileTool(sb).Definition()},
		{name: NewWriteFileTool(sb).Name(), def: NewWriteFileTool(sb).Definition()},
		{name: NewListFilesTool(sb).Name(), def: NewListFilesTool(sb).Definition()},
		{name: NewPresentFilesTool(sb).Name(), def: NewPresentFilesTool(sb).Definition()},
		{name: NewShellTool(sb, DefaultShellConfig()).Name(), def: NewShellTool(sb, DefaultShellConfig()).Definition()},
	}

	for _, tt := range tools {
		if tt.def.Name != tt.name {
			t.Errorf("definition name mismatch: %q != %q", tt.def.Name, tt.name)
		}
		if tt.def.Parameters == nil {
			t.Errorf("expected parameters for %s", tt.name)
		}
	}
}
