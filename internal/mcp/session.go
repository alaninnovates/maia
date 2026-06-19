package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"time"
)

// Session manages a single MCP server subprocess with stdio transport.
// It handles the lifecycle: start → initialize → tool discovery → calls → shutdown.
type Session struct {
	name   string
	config MCPServerConfig

	cmd       *exec.Cmd
	transport *Transport

	// Tools discovered during initialization.
	tools []MCPTool
	mu    sync.RWMutex

	// State tracking.
	initialized bool
	closed      bool
}

// NewSession creates a new session for the given MCP server configuration.
// The subprocess is not started until Initialize is called.
func NewSession(name string, cfg MCPServerConfig) *Session {
	return &Session{
		name:   name,
		config: cfg,
	}
}

// Name returns the server name.
func (s *Session) Name() string { return s.name }

// Tools returns the tools discovered from this server.
func (s *Session) Tools() []MCPTool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]MCPTool, len(s.tools))
	copy(out, s.tools)
	return out
}

// Initialize starts the subprocess and performs the MCP initialization handshake.
// After initialization, it discovers available tools via tools/list.
func (s *Session) Initialize(ctx context.Context) error {
	if s.initialized {
		return fmt.Errorf("mcp session %q already initialized", s.name)
	}

	transport := s.config.TransportType()
	if transport != "stdio" {
		return fmt.Errorf("mcp session %q: unsupported transport %q", s.name, transport)
	}

	// Start the subprocess.
	cmd := exec.CommandContext(ctx, s.config.Command, s.config.Args...)

	// Set environment variables.
	if len(s.config.Env) > 0 {
		cmd.Env = os.Environ()
		for k, v := range ExpandEnv(s.config.Env) {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}

	// Wire stdin/stdout.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("mcp session %q: stdin pipe: %w", s.name, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("mcp session %q: stdout pipe: %w", s.name, err)
	}
	// Capture stderr for debugging.
	cmd.Stderr = os.Stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("mcp session %q: start process: %w", s.name, err)
	}

	s.cmd = cmd
	s.transport = NewTransport(stdout, stdin)

	// Perform initialize handshake.
	initCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	resp, err := s.transport.SendRequest(initCtx, "initialize", InitializeParams{
		ProtocolVersion: "2024-11-05",
		Capabilities: ClientCapabilities{
			Tools: &ToolsCapability{ListChanged: true},
		},
		ClientInfo: ClientInfo{
			Name:    "gaia",
			Version: "0.1.0",
		},
	})
	if err != nil {
		s.Close()
		return fmt.Errorf("mcp session %q: initialize request: %w", s.name, err)
	}
	if resp.Error != nil {
		s.Close()
		return fmt.Errorf("mcp session %q: initialize error: %w", s.name, resp.Error)
	}

	var initResult InitializeResult
	if err := parseResult(resp.Result, &initResult); err != nil {
		s.Close()
		return fmt.Errorf("mcp session %q: parse initialize result: %w", s.name, err)
	}

	slog.Info("mcp session initialized",
		"name", s.name,
		"server", initResult.ServerInfo.Name,
		"version", initResult.ServerInfo.Version,
		"protocol", initResult.ProtocolVersion,
	)

	// Send initialized notification.
	if err := s.transport.SendNotification("notifications/initialized", nil); err != nil {
		slog.Warn("mcp session initialized notification failed", "name", s.name, "error", err)
	}

	// Discover tools.
	if err := s.discoverTools(ctx); err != nil {
		slog.Warn("mcp session tool discovery failed", "name", s.name, "error", err)
		// Non-fatal: session is still usable, just with no tools.
	}

	s.initialized = true
	return nil
}

// discoverTools calls tools/list to discover available tools.
func (s *Session) discoverTools(ctx context.Context) error {
	listCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	resp, err := s.transport.SendRequest(listCtx, "tools/list", nil)
	if err != nil {
		return fmt.Errorf("tools/list request: %w", err)
	}
	if resp.Error != nil {
		return fmt.Errorf("tools/list error: %w", resp.Error)
	}

	var result ToolsListResult
	if err := parseResult(resp.Result, &result); err != nil {
		return fmt.Errorf("parse tools/list result: %w", err)
	}

	s.mu.Lock()
	s.tools = result.Tools
	s.mu.Unlock()

	slog.Info("mcp session discovered tools", "name", s.name, "count", len(result.Tools))
	for _, t := range result.Tools {
		slog.Debug("mcp tool", "server", s.name, "tool", t.Name, "description", t.Description)
	}
	return nil
}

// CallTool invokes a tool on the MCP server.
func (s *Session) CallTool(ctx context.Context, toolName string, arguments map[string]any) (*ToolCallResult, error) {
	if s.closed {
		return nil, fmt.Errorf("mcp session %q is closed", s.name)
	}

	callCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	resp, err := s.transport.SendRequest(callCtx, "tools/call", ToolCallParams{
		Name:      toolName,
		Arguments: arguments,
	})
	if err != nil {
		return nil, fmt.Errorf("mcp session %q: call tool %q: %w", s.name, toolName, err)
	}
	if resp.Error != nil {
		return nil, fmt.Errorf("mcp session %q: call tool %q error: %w", s.name, toolName, resp.Error)
	}

	var result ToolCallResult
	if err := parseResult(resp.Result, &result); err != nil {
		return nil, fmt.Errorf("mcp session %q: parse tool result: %w", s.name, err)
	}
	return &result, nil
}

// Close shuts down the session: closes the transport and kills the subprocess.
func (s *Session) Close() {
	if s.closed {
		return
	}
	s.closed = true

	if s.transport != nil {
		s.transport.Close()
	}
	if s.cmd != nil && s.cmd.Process != nil {
		if err := s.cmd.Process.Kill(); err != nil {
			slog.Warn("mcp session kill process", "name", s.name, "error", err)
		}
		// Wait to reap the process.
		_ = s.cmd.Wait()
	}
	slog.Info("mcp session closed", "name", s.name)
}

// parseResult is a helper to unmarshal a json.RawMessage result.
func parseResult(raw json.RawMessage, target any) error {
	if raw == nil {
		return fmt.Errorf("empty result")
	}
	return json.Unmarshal(raw, target)
}
