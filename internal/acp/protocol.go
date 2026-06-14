// Package acp implements the Agent Client Protocol (ACP) client for Maia.
//
// ACP is a JSON-RPC 2.0 protocol over newline-delimited JSON frames via
// stdin/stdout.  It allows Maia to spawn external AI agent processes (like
// Codex) and delegate tasks to them.
//
// Protocol reference: https://github.com/AcpProtocol/acp-spec (v0.11.2)
package acp

// Protocol constants.
const (
	ProtocolVersion = 1

	// Agent methods (client → agent).
	MethodInitialize      = "initialize"
	MethodSessionNew      = "session/new"
	MethodSessionLoad     = "session/load"
	MethodSessionList     = "session/list"
	MethodSessionPrompt   = "session/prompt"
	MethodSessionCancel   = "session/cancel"
	MethodSessionClose    = "session/close"
	MethodSessionFork     = "session/fork"
	MethodSessionResume   = "session/resume"
	MethodSessionSetMode  = "session/set_mode"
	MethodSessionSetModel = "session/set_model"
	MethodSessionSetConfig = "session/set_config_option"
	MethodAuthenticate     = "authenticate"

	// Client methods (agent → client).
	MethodSessionUpdate       = "session/update"
	MethodRequestPermission   = "session/request_permission"
	MethodFSReadTextFile      = "fs/read_text_file"
	MethodFSWriteTextFile     = "fs/write_text_file"
	MethodTerminalCreate      = "terminal/create"
	MethodTerminalKill        = "terminal/kill"
	MethodTerminalOutput      = "terminal/output"
	MethodTerminalRelease     = "terminal/release"
	MethodTerminalWaitForExit = "terminal/wait_for_exit"
)

// jsonRPCRequest is a JSON-RPC 2.0 request.
type jsonRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// jsonRPCResponse is a JSON-RPC 2.0 response.
type jsonRPCResponse struct {
	JSONRPC string        `json:"jsonrpc"`
	ID      int           `json:"id"`
	Result  any           `json:"result,omitempty"`
	Error   *jsonRPCError `json:"error,omitempty"`
}

// jsonRPCNotification is a JSON-RPC 2.0 notification (no ID, no response expected).
type jsonRPCNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// jsonRPCError is a JSON-RPC 2.0 error object.
type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// InitializeParams are the parameters for the "initialize" method.
type InitializeParams struct {
	ProtocolVersion    int                `json:"protocol_version"`
	ClientCapabilities ClientCapabilities `json:"client_capabilities"`
	ClientInfo         Implementation     `json:"client_info"`
}

// ClientCapabilities declares what the client supports.
type ClientCapabilities struct{}

// Implementation identifies the client software.
type Implementation struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
}

// InitializeResult is the result of the "initialize" method.
type InitializeResult struct {
	ProtocolVersion   int               `json:"protocol_version"`
	AgentCapabilities AgentCapabilities `json:"agent_capabilities"`
	AgentInfo         Implementation    `json:"agent_info"`
}

// AgentCapabilities declares what the agent supports.
type AgentCapabilities struct {
	Modes            []ModeDescriptor `json:"modes,omitempty"`
	ConfigOptions    []any            `json:"config_options,omitempty"`
	AuthMethods      []any            `json:"auth_methods,omitempty"`
	ModelPreferences []any            `json:"model_preferences,omitempty"`
}

// ModeDescriptor describes an agent mode.
type ModeDescriptor struct {
	ModeID      string `json:"mode_id"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

// NewSessionParams are the parameters for "session/new".
type NewSessionParams struct {
	CWD        string      `json:"cwd"`
	MCPServers []MCPServer `json:"mcp_servers,omitempty"`
	Model      string      `json:"model,omitempty"`
}

// MCPServer describes an MCP server for the agent to use.
type MCPServer struct {
	Name    string        `json:"name"`
	Type    string        `json:"type"` // "stdio", "http", "sse"
	Command string        `json:"command,omitempty"`
	Args    []string      `json:"args,omitempty"`
	Env     []EnvVariable `json:"env,omitempty"`
	URL     string        `json:"url,omitempty"`
	Headers []HTTPHeader  `json:"headers,omitempty"`
}

// EnvVariable is a key-value environment variable.
type EnvVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// HTTPHeader is a key-value HTTP header.
type HTTPHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// NewSessionResult is the result of "session/new".
type NewSessionResult struct {
	SessionID string `json:"session_id"`
	CWD       string `json:"cwd"`
}

// PromptParams are the parameters for "session/prompt".
type PromptParams struct {
	Prompt    []ContentBlock `json:"prompt"`
	SessionID string         `json:"session_id"`
	MessageID string         `json:"message_id,omitempty"`
}

// ContentBlock is a union type for prompt content.
// For the MVP, only text content is supported.
type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// TextBlock creates a text content block.
func TextBlock(text string) ContentBlock {
	return ContentBlock{Type: "text", Text: text}
}

// PromptResult is the result of "session/prompt".
type PromptResult struct{}

// SessionUpdateParams are the parameters for "session/update" notifications.
type SessionUpdateParams struct {
	SessionID string `json:"session_id"`
	Update    any    `json:"update"`
}

// RequestPermissionParams are the parameters for "session/request_permission".
type RequestPermissionParams struct {
	SessionID string             `json:"session_id"`
	ToolCall  ToolCallUpdate     `json:"tool_call"`
	Options   []PermissionOption `json:"options"`
}

// ToolCallUpdate describes a tool call from the agent.
type ToolCallUpdate struct {
	ToolCallID string `json:"tool_call_id"`
	Name       string `json:"name,omitempty"`
}

// PermissionOption describes a permission choice.
type PermissionOption struct {
	OptionID string `json:"option_id,omitempty"`
	OptionId string `json:"optionId,omitempty"`
	Kind     string `json:"kind,omitempty"`
}

// GetID returns the option ID, handling both camelCase and snake_case.
func (o PermissionOption) GetID() string {
	if o.OptionID != "" {
		return o.OptionID
	}
	return o.OptionId
}

// PermissionResponse is the response to a permission request.
type PermissionResponse struct {
	Outcome any `json:"outcome"`
}

// AllowedOutcome represents an approved permission.
type AllowedOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

// DeniedOutcome represents a denied permission.
type DeniedOutcome struct {
	Outcome string `json:"outcome"`
}
