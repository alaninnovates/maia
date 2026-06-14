package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"
)

// ClientConfig configures the ACP client.
type ClientConfig struct {
	// AutoApprovePermissions, when true, automatically approves all permission
	// requests from the agent (preferring allow_once over allow_always).
	// When false (default), all permission requests are denied.
	AutoApprovePermissions bool
}

// Client is an ACP client that communicates with an agent subprocess over
// JSON-RPC 2.0 via stdin/stdout.
type Client struct {
	cmd    *exec.Cmd
	stdin  *os.File
	stdout *bufio.Reader
	// stdoutPipe is kept so we can close it in Close(), which unblocks
	// the receive loop when the process is killed.
	stdoutPipe *os.File
	nextID     atomic.Int64
	pending    map[int]chan *jsonRPCResponse
	mu         sync.Mutex
	cancel     context.CancelFunc
	done       chan struct{}

	// Collected text from session/update notifications.
	chunks   []string
	chunksMu sync.Mutex

	cfg ClientConfig
}

// SpawnAgent spawns an ACP agent subprocess and returns a connected Client.
func SpawnAgent(ctx context.Context, command string, args []string, env map[string]string, cwd string, cfg ClientConfig) (*Client, error) {
	cmd := exec.Command(command, args...)
	cmd.Dir = cwd
	cmd.Env = os.Environ()
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}

	// Create pipes manually to avoid cmd.Wait() blocking on StdoutPipe's
	// internal goroutines.  When using StdoutPipe(), cmd.Wait() waits for
	// an internal io.Copy goroutine that can get stuck if the process is
	// killed mid-stream.  By creating our own pipe, we control the lifecycle.
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("acp: stdin pipe: %w", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		stdinR.Close()
		stdinW.Close()
		return nil, fmt.Errorf("acp: stdout pipe: %w", err)
	}

	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	// Don't set cmd.Stderr — it creates internal goroutines that block
	// cmd.Wait() when the process is killed mid-stream.  Agent stderr
	// goes to the parent's stderr by default (os.Stderr), which is fine.

	if err := cmd.Start(); err != nil {
		stdinR.Close()
		stdinW.Close()
		stdoutR.Close()
		stdoutW.Close()
		return nil, fmt.Errorf("acp: start agent: %w", err)
	}

	// Close the child-side ends in the parent process.
	stdinR.Close()
	stdoutW.Close()

	ctx, cancel := context.WithCancel(ctx)

	c := &Client{
		cmd:        cmd,
		stdin:      stdinW,
		stdout:     bufio.NewReaderSize(stdoutR, 50*1024*1024), // 50MB buffer
		stdoutPipe: stdoutR,
		pending:    make(map[int]chan *jsonRPCResponse),
		done:       make(chan struct{}),
		cfg:        cfg,
		cancel:     cancel,
	}

	// Start the receive loop.
	go c.receiveLoop()

	return c, nil
}

// Close shuts down the client: kills the agent process, waits for the
// receive loop to finish, and cancels any pending requests.
func (c *Client) Close() error {
	c.cancel()

	// Kill the process first.
	if c.cmd.Process != nil {
		c.cmd.Process.Kill()
	}

	// Close both pipes to unblock any pending I/O.
	c.stdin.Close()
	c.stdoutPipe.Close()

	// Wait for the receive loop to finish.
	<-c.done

	// Wait for the process to finish with a timeout.
	done := make(chan struct{})
	go func() {
		c.cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		slog.Warn("acp: timeout waiting for agent process to exit")
	}

	// Reject all pending requests.
	c.mu.Lock()
	for id, ch := range c.pending {
		ch <- &jsonRPCResponse{
			ID: id,
			Error: &jsonRPCError{
				Code:    -32603,
				Message: "connection closed",
			},
		}
		close(ch)
		delete(c.pending, id)
	}
	c.mu.Unlock()

	return nil
}

// Initialize sends the "initialize" request to the agent.
func (c *Client) Initialize(ctx context.Context) (*InitializeResult, error) {
	params := InitializeParams{
		ProtocolVersion:    ProtocolVersion,
		ClientCapabilities: ClientCapabilities{},
		ClientInfo: Implementation{
			Name:    "maia",
			Title:   "Maia",
			Version: "2.0",
		},
	}

	result, err := c.sendRequest(ctx, MethodInitialize, params)
	if err != nil {
		return nil, fmt.Errorf("acp initialize: %w", err)
	}

	var initResult InitializeResult
	if err := remarshal(result, &initResult); err != nil {
		return nil, fmt.Errorf("acp initialize: parse result: %w", err)
	}

	slog.Info("acp initialized",
		"agent", initResult.AgentInfo.Name,
		"version", initResult.AgentInfo.Version,
		"protocol", initResult.ProtocolVersion,
	)
	return &initResult, nil
}

// NewSession creates a new session with the agent.
func (c *Client) NewSession(ctx context.Context, cwd string, mcpServers []MCPServer, model string) (*NewSessionResult, error) {
	params := NewSessionParams{
		CWD:        cwd,
		MCPServers: mcpServers,
		Model:      model,
	}

	result, err := c.sendRequest(ctx, MethodSessionNew, params)
	if err != nil {
		return nil, fmt.Errorf("acp new_session: %w", err)
	}

	var sessionResult NewSessionResult
	if err := remarshal(result, &sessionResult); err != nil {
		return nil, fmt.Errorf("acp new_session: parse result: %w", err)
	}

	slog.Info("acp session created", "session_id", sessionResult.SessionID)
	return &sessionResult, nil
}

// Prompt sends a prompt to the agent and collects streamed text from
// session/update notifications.  It blocks until the prompt completes.
func (c *Client) Prompt(ctx context.Context, sessionID string, prompt string) (string, error) {
	params := PromptParams{
		Prompt:    []ContentBlock{TextBlock(prompt)},
		SessionID: sessionID,
	}

	_, err := c.sendRequest(ctx, MethodSessionPrompt, params)
	if err != nil {
		return "", fmt.Errorf("acp prompt: %w", err)
	}

	// Return collected text.
	c.chunksMu.Lock()
	text := ""
	for _, chunk := range c.chunks {
		text += chunk
	}
	c.chunks = nil
	c.chunksMu.Unlock()

	return text, nil
}

// sendRequest sends a JSON-RPC request and waits for the response.
func (c *Client) sendRequest(ctx context.Context, method string, params any) (any, error) {
	id := int(c.nextID.Add(1))

	req := jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}

	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	data = append(data, '\n')

	// Register pending response channel.
	ch := make(chan *jsonRPCResponse, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	// Send request.
	if _, err := c.stdin.Write(data); err != nil {
		return nil, fmt.Errorf("write request: %w", err)
	}

	// Wait for response or context cancellation.
	select {
	case resp := <-ch:
		if resp.Error != nil {
			return nil, fmt.Errorf("rpc error %d: %s", resp.Error.Code, resp.Error.Message)
		}
		return resp.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// receiveLoop reads JSON-RPC messages from the agent's stdout.
func (c *Client) receiveLoop() {
	defer close(c.done)

	for {
		line, err := c.stdout.ReadBytes('\n')
		if err != nil {
			if err != io.EOF {
				slog.Debug("acp receive error", "error", err)
			}
			return
		}

		// Parse the message.
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(line, &raw); err != nil {
			slog.Warn("acp: invalid JSON-RPC message", "error", err)
			continue
		}

		// Determine message type.
		_, hasID := raw["id"]
		_, hasMethod := raw["method"]

		if hasMethod && !hasID {
			// Notification from the agent.
			c.handleNotification(raw)
		} else if hasMethod && hasID {
			// Request from the agent (agent → client request).
			c.handleRequest(raw)
		} else if hasID {
			// Response to our request.
			c.handleResponse(raw)
		}
	}
}

// handleResponse routes a JSON-RPC response to the waiting sender.
func (c *Client) handleResponse(raw map[string]json.RawMessage) {
	var id int
	if err := json.Unmarshal(raw["id"], &id); err != nil {
		slog.Warn("acp: invalid response id", "error", err)
		return
	}

	resp := &jsonRPCResponse{JSONRPC: "2.0", ID: id}
	if rawResult, ok := raw["result"]; ok {
		var result any
		json.Unmarshal(rawResult, &result)
		resp.Result = result
	}
	if rawError, ok := raw["error"]; ok {
		var rpcErr jsonRPCError
		json.Unmarshal(rawError, &rpcErr)
		resp.Error = &rpcErr
	}

	c.mu.Lock()
	ch, ok := c.pending[id]
	c.mu.Unlock()

	if ok {
		ch <- resp
	}
}

// handleNotification processes a notification from the agent.
func (c *Client) handleNotification(raw map[string]json.RawMessage) {
	var method string
	json.Unmarshal(raw["method"], &method)

	var params json.RawMessage
	if p, ok := raw["params"]; ok {
		params = p
	}

	switch method {
	case MethodSessionUpdate:
		c.handleSessionUpdate(params)
	default:
		slog.Debug("acp: unhandled notification", "method", method)
	}
}

// handleRequest processes a request from the agent (agent → client).
func (c *Client) handleRequest(raw map[string]json.RawMessage) {
	var method string
	json.Unmarshal(raw["method"], &method)

	var id int
	json.Unmarshal(raw["id"], &id)

	var params json.RawMessage
	if p, ok := raw["params"]; ok {
		params = p
	}

	switch method {
	case MethodRequestPermission:
		c.handleRequestPermission(id, params)
	case MethodFSReadTextFile, MethodFSWriteTextFile:
		c.handleFileRequest(id, method)
	case MethodTerminalCreate, MethodTerminalKill,
		MethodTerminalOutput, MethodTerminalRelease,
		MethodTerminalWaitForExit:
		c.handleTerminalRequest(id, method)
	default:
		slog.Debug("acp: unhandled request from agent", "method", method, "id", id)
		c.sendError(id, -32601, fmt.Sprintf("method not found: %s", method))
	}
}

// handleSessionUpdate processes a session/update notification.
func (c *Client) handleSessionUpdate(params json.RawMessage) {
	var updateParams SessionUpdateParams
	if err := json.Unmarshal(params, &updateParams); err != nil {
		slog.Debug("acp: failed to parse session_update params", "error", err)
		return
	}

	// Try to extract text from the update.
	// The update field is a union type; we look for "content" with type "text".
	updateMap, ok := updateParams.Update.(map[string]any)
	if !ok {
		return
	}

	content, _ := updateMap["content"].(map[string]any)
	if content == nil {
		return
	}

	contentType, _ := content["type"].(string)
	if contentType != "text" {
		return
	}

	text, _ := content["text"].(string)
	if text != "" {
		c.chunksMu.Lock()
		c.chunks = append(c.chunks, text)
		c.chunksMu.Unlock()
	}
}

// handleRequestPermission processes a session/request_permission request.
func (c *Client) handleRequestPermission(id int, params json.RawMessage) {
	if c.cfg.AutoApprovePermissions {
		// Parse the options to find allow_once or allow_always.
		var reqParams RequestPermissionParams
		json.Unmarshal(params, &reqParams)

		for _, preferred := range []string{"allow_once", "allow_always"} {
			for _, opt := range reqParams.Options {
				if opt.Kind == preferred && opt.GetID() != "" {
					c.sendResult(id, PermissionResponse{
						Outcome: AllowedOutcome{
							Outcome:  "selected",
							OptionID: opt.GetID(),
						},
					})
					slog.Info("acp: permission auto-approved",
						"tool_call", reqParams.ToolCall.ToolCallID,
						"option", opt.GetID(),
					)
					return
				}
			}
		}
	}

	// Deny the permission.
	c.sendResult(id, PermissionResponse{
		Outcome: DeniedOutcome{Outcome: "cancelled"},
	})
	slog.Warn("acp: permission denied (set auto_approve_permissions: true in config to enable)")
}

// handleFileRequest denies file system requests from the agent.
func (c *Client) handleFileRequest(id int, method string) {
	slog.Debug("acp: denying file request", "method", method)
	c.sendError(id, -32603, "file operations not supported by Maia client")
}

// handleTerminalRequest denies terminal requests from the agent.
func (c *Client) handleTerminalRequest(id int, method string) {
	slog.Debug("acp: denying terminal request", "method", method)
	c.sendError(id, -32603, "terminal operations not supported by Maia client")
}

// sendResult sends a successful JSON-RPC response.
func (c *Client) sendResult(id int, result any) {
	resp := jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	}
	data, _ := json.Marshal(resp)
	data = append(data, '\n')
	c.stdin.Write(data)
}

// sendError sends an error JSON-RPC response.
func (c *Client) sendError(id int, code int, message string) {
	resp := jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: &jsonRPCError{
			Code:    code,
			Message: message,
		},
	}
	data, _ := json.Marshal(resp)
	data = append(data, '\n')
	c.stdin.Write(data)
}

// remarshal converts an any to a typed struct by re-serializing and
// deserializing through JSON.  This handles the nested map[string]any → struct
// conversion that occurs when JSON-RPC responses are unmarshaled generically.
func remarshal(from any, to any) error {
	data, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, to)
}

