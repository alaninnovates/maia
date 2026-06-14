package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// mockAgentScript creates a temporary script that acts as an ACP agent
// for testing purposes.  It responds to initialize, session/new, and
// session/prompt, and sends session/update notifications during the prompt.
func mockAgentScript(t *testing.T) string {
	t.Helper()
	script := `#!/bin/sh
# Minimal ACP agent mock for testing.
# Reads JSON-RPC from stdin, writes JSON-RPC to stdout.

read_line() {
	IFS= read -r line || true
	echo "$line"
}

handle_initialize() {
	id="$1"
	cat <<EOF
{"jsonrpc":"2.0","id":${id},"result":{"protocol_version":1,"agent_capabilities":{},"agent_info":{"name":"test-agent","version":"0.1.0"}}}
EOF
}

handle_session_new() {
	id="$1"
	cat <<EOF
{"jsonrpc":"2.0","id":${id},"result":{"session_id":"sess-test-123","cwd":"/tmp"}}
EOF
}

handle_session_prompt() {
	id="$1"
	session_id="$2"
	# Send a text update notification.
	cat <<EOF
{"jsonrpc":"2.0","method":"session/update","params":{"session_id":"${session_id}","update":{"type":"agent_message_chunk","content":{"type":"text","text":"Hello from ACP agent"}}}}
EOF
	# Send the prompt response.
	cat <<EOF
{"jsonrpc":"2.0","id":${id},"result":{}}
EOF
}

while true; do
	line=$(read_line)
	if [ -z "$line" ]; then
		break
	fi
	method=$(echo "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
	id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
	case "$method" in
		initialize)
			handle_initialize "$id"
			;;
		session/new)
			handle_session_new "$id"
			;;
		session/prompt)
			session_id=$(echo "$line" | sed -n 's/.*"session_id":"\([^"]*\)".*/\1/p')
			handle_session_prompt "$id" "$session_id"
			;;
		*)
			# Unknown method — return error.
			echo "{\"jsonrpc\":\"2.0\",\"id\":${id},\"error\":{\"code\":-32601,\"message\":\"method not found\"}}"
			;;
	esac
done
`
	path := t.TempDir() + "/mock-acp-agent.sh"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock script: %v", err)
	}
	return path
}

func TestClientInitialize(t *testing.T) {
	script := mockAgentScript(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := SpawnAgent(ctx, "/bin/sh", []string{script}, nil, t.TempDir(), ClientConfig{})
	if err != nil {
		t.Fatalf("SpawnAgent: %v", err)
	}
	defer client.Close()

	result, err := client.Initialize(ctx)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}

	if result.ProtocolVersion != 1 {
		t.Errorf("ProtocolVersion = %d, want 1", result.ProtocolVersion)
	}
	if result.AgentInfo.Name != "test-agent" {
		t.Errorf("AgentInfo.Name = %q, want test-agent", result.AgentInfo.Name)
	}
}

func TestClientNewSession(t *testing.T) {
	script := mockAgentScript(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := SpawnAgent(ctx, "/bin/sh", []string{script}, nil, t.TempDir(), ClientConfig{})
	if err != nil {
		t.Fatalf("SpawnAgent: %v", err)
	}
	defer client.Close()

	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize: %v", err)
	}

	session, err := client.NewSession(ctx, t.TempDir(), nil, "")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	if session.SessionID != "sess-test-123" {
		t.Errorf("SessionID = %q, want sess-test-123", session.SessionID)
	}
}

func TestClientPrompt(t *testing.T) {
	script := mockAgentScript(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := SpawnAgent(ctx, "/bin/sh", []string{script}, nil, t.TempDir(), ClientConfig{})
	if err != nil {
		t.Fatalf("SpawnAgent: %v", err)
	}
	defer client.Close()

	if _, err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize: %v", err)
	}

	session, err := client.NewSession(ctx, t.TempDir(), nil, "")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	text, err := client.Prompt(ctx, session.SessionID, "test prompt")
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}

	if text != "Hello from ACP agent" {
		t.Errorf("Prompt result = %q, want %q", text, "Hello from ACP agent")
	}
}

func TestClientFullFlow(t *testing.T) {
	script := mockAgentScript(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := SpawnAgent(ctx, "/bin/sh", []string{script}, nil, t.TempDir(), ClientConfig{})
	if err != nil {
		t.Fatalf("SpawnAgent: %v", err)
	}
	defer client.Close()

	// Full flow: initialize → new_session → prompt
	initResult, err := client.Initialize(ctx)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if initResult.AgentInfo.Name != "test-agent" {
		t.Errorf("AgentInfo.Name = %q", initResult.AgentInfo.Name)
	}

	session, err := client.NewSession(ctx, t.TempDir(), nil, "")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	text, err := client.Prompt(ctx, session.SessionID, "write hello world")
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if text == "" {
		t.Error("Prompt returned empty text")
	}
}

func TestClientCommandNotFound(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := SpawnAgent(ctx, "/nonexistent/command", nil, nil, t.TempDir(), ClientConfig{})
	if err == nil {
		t.Error("expected error for nonexistent command")
	}
}

func TestClientContextCancellation(t *testing.T) {
	// Use a script that never responds.
	script := `#!/bin/sh
# Stall forever — never respond.
sleep 60
`
	path := t.TempDir() + "/stall-agent.sh"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	client, err := SpawnAgent(ctx, "/bin/sh", []string{path}, nil, t.TempDir(), ClientConfig{})
	if err != nil {
		t.Fatalf("SpawnAgent: %v", err)
	}
	defer client.Close()

	_, err = client.Initialize(ctx)
	if err == nil {
		t.Error("expected error from cancelled context")
	}
}

// TestPermissionHandling tests that the client handles permission requests
// from the agent correctly.
func TestPermissionHandling(t *testing.T) {
	script := `#!/bin/sh
# ACP agent that requests permission then sends text.
IFS= read -r line || true
id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
# Respond to initialize.
echo "{\"jsonrpc\":\"2.0\",\"id\":${id},\"result\":{\"protocol_version\":1,\"agent_capabilities\":{},\"agent_info\":{\"name\":\"perm-agent\",\"version\":\"0.1.0\"}}}"

IFS= read -r line || true
id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
# Respond to session/new.
echo "{\"jsonrpc\":\"2.0\",\"id\":${id},\"result\":{\"session_id\":\"sess-perm-1\",\"cwd\":\"/tmp\"}}"

IFS= read -r line || true
id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
session_id=$(echo "$line" | sed -n 's/.*"session_id":"\([^"]*\)".*/\1/p')
# Request permission.
echo "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"session/request_permission\",\"params\":{\"session_id\":\"${session_id}\",\"tool_call\":{\"tool_call_id\":\"tc-1\",\"name\":\"shell\"},\"options\":[{\"optionId\":\"opt-1\",\"kind\":\"allow_once\"}]}}"
# Wait for permission response (read a line).
IFS= read -r line || true
# Send text update.
echo "{\"jsonrpc\":\"2.0\",\"method\":\"session/update\",\"params\":{\"session_id\":\"${session_id}\",\"update\":{\"type\":\"agent_message_chunk\",\"content\":{\"type\":\"text\",\"text\":\"Permission was handled\"}}}}"
# Send prompt response.
echo "{\"jsonrpc\":\"2.0\",\"id\":${id},\"result\":{}}"
`
	path := t.TempDir() + "/perm-agent.sh"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}

	t.Run("AutoApprove", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		client, err := SpawnAgent(ctx, "/bin/sh", []string{path}, nil, t.TempDir(), ClientConfig{
			AutoApprovePermissions: true,
		})
		if err != nil {
			t.Fatalf("SpawnAgent: %v", err)
		}
		defer client.Close()

		if _, err := client.Initialize(ctx); err != nil {
			t.Fatalf("Initialize: %v", err)
		}

		session, err := client.NewSession(ctx, t.TempDir(), nil, "")
		if err != nil {
			t.Fatalf("NewSession: %v", err)
		}

		text, err := client.Prompt(ctx, session.SessionID, "test")
		if err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		if text != "Permission was handled" {
			t.Errorf("text = %q, want %q", text, "Permission was handled")
		}
	})
}

// TestRemarshal tests the generic JSON re-serialization helper.
func TestRemarshal(t *testing.T) {
	from := map[string]any{
		"protocol_version": float64(1),
		"agent_info": map[string]any{
			"name":    "test",
			"version": "0.1",
		},
	}

	var result InitializeResult
	if err := remarshal(from, &result); err != nil {
		t.Fatalf("remarshal: %v", err)
	}
	if result.ProtocolVersion != 1 {
		t.Errorf("ProtocolVersion = %d, want 1", result.ProtocolVersion)
	}
	if result.AgentInfo.Name != "test" {
		t.Errorf("AgentInfo.Name = %q, want test", result.AgentInfo.Name)
	}
}

// TestPermissionOptionGetID tests both naming conventions.
func TestPermissionOptionGetID(t *testing.T) {
	opt := PermissionOption{OptionID: "id1"}
	if opt.GetID() != "id1" {
		t.Errorf("GetID() = %q, want id1", opt.GetID())
	}

	opt2 := PermissionOption{OptionId: "id2"}
	if opt2.GetID() != "id2" {
		t.Errorf("GetID() = %q, want id2", opt2.GetID())
	}

	opt3 := PermissionOption{OptionID: "id1", OptionId: "id2"}
	if opt3.GetID() != "id1" {
		t.Errorf("GetID() = %q, want id1 (OptionID takes priority)", opt3.GetID())
	}
}

// TestTextBlock tests the TextBlock helper.
func TestTextBlock(t *testing.T) {
	block := TextBlock("hello")
	if block.Type != "text" {
		t.Errorf("Type = %q, want text", block.Type)
	}
	if block.Text != "hello" {
		t.Errorf("Text = %q, want hello", block.Text)
	}
}

// Suppress unused imports in test file.
var (
	_ = bufio.NewReader
	_ = io.EOF
	_ = exec.Command
	_ = json.Marshal
	_ = fmt.Sprintf
	_ = strings.Contains
)
