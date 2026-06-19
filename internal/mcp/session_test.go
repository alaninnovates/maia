package mcp

import (
	"testing"
)

func TestNewSession(t *testing.T) {
	sess := NewSession("test", MCPServerConfig{Command: "echo"})
	if sess.Name() != "test" {
		t.Errorf("Name() = %q", sess.Name())
	}
	if len(sess.Tools()) != 0 {
		t.Errorf("expected no tools, got %d", len(sess.Tools()))
	}
}

func TestSessionToolsCopy(t *testing.T) {
	sess := NewSession("test", MCPServerConfig{})
	sess.tools = []MCPTool{
		{Name: "tool1"},
		{Name: "tool2"},
	}

	tools := sess.Tools()
	if len(tools) != 2 {
		t.Fatalf("expected 2 tools, got %d", len(tools))
	}

	// Mutating the returned slice should not affect the session.
	tools[0] = MCPTool{Name: "modified"}
	if sess.tools[0].Name != "tool1" {
		t.Error("mutating returned slice affected session")
	}
}

func TestSessionDoubleInitialize(t *testing.T) {
	sess := NewSession("test", MCPServerConfig{Command: "echo"})
	sess.initialized = true

	err := sess.Initialize(nil)
	if err == nil {
		t.Fatal("expected error for double initialization")
	}
}

func TestSessionUnsupportedTransport(t *testing.T) {
	sess := NewSession("test", MCPServerConfig{
		Type: "websocket",
	})

	err := sess.Initialize(nil)
	if err == nil {
		t.Fatal("expected error for unsupported transport")
	}
}

func TestSessionCloseNoProcess(t *testing.T) {
	sess := NewSession("test", MCPServerConfig{})
	sess.Close() // Should not panic
	sess.Close() // Double close should not panic
}
