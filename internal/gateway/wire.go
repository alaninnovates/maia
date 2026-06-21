// Package gateway implements the HTTP API server for the Maia agent system.
//
// This file defines the API wire-format types and conversion functions.
// The Maia frontend (MaiaClient) expects a specific JSON structure for
// threads, messages, runs, and SSE events.  The types here mirror that
// contract so that the frontend can connect to the gateway.
package gateway

import (
	"fmt"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/pkg/types"
)

// ---------------------------------------------------------------------------
// API wire types
// ---------------------------------------------------------------------------

// APIThread is the API Thread type.  The frontend expects this
// shape from GET /threads/{id} and POST /threads.
type APIThread struct {
	ThreadID   string         `json:"thread_id"`
	CreatedAt  string         `json:"created_at"`
	UpdatedAt  string         `json:"updated_at"`
	Metadata   map[string]any `json:"metadata"`
	Status     string         `json:"status"`
	Values     APIThreadValues `json:"values"`
	Interrupts map[string]any `json:"interrupts"`
}

// APIThreadValues is the "values" field of a API thread.
type APIThreadValues struct {
	Title     string           `json:"title"`
	Messages  []APIMessage      `json:"messages"`
	Artifacts []string         `json:"artifacts,omitempty"`
	Todos     []any            `json:"todos,omitempty"`
}

// APIThreadState is the API ThreadState type returned by
// GET /threads/{id}/state and GET /threads/{id}/history.
type APIThreadState struct {
	Values         APIThreadValues `json:"values"`
	Next           []string       `json:"next"`
	Checkpoint     APICheckpoint   `json:"checkpoint"`
	Metadata       map[string]any `json:"metadata"`
	CreatedAt      string         `json:"created_at"`
	ParentCheckpoint *APICheckpoint `json:"parent_checkpoint,omitempty"`
	Tasks          []APITask       `json:"tasks"`
}

// APICheckpoint represents a checkpoint reference in the API protocol.
type APICheckpoint struct {
	ThreadID     string         `json:"thread_id"`
	CheckpointNS string         `json:"checkpoint_ns"`
	CheckpointID string         `json:"checkpoint_id"`
	CheckpointMap map[string]any `json:"checkpoint_map,omitempty"`
}

// APITask represents a task in a thread state.
type APITask struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Error     string `json:"error,omitempty"`
}

// APIMessage is the API Message type.  Messages use "type" instead
// of "role" and have a specific structure for content, tool_calls, etc.
type APIMessage struct {
	Type             string          `json:"type"`
	Role             string          `json:"role,omitempty"` // Frontend sends "role" instead of "type"
	ID               string          `json:"id,omitempty"`
	Content          any             `json:"content"`
	Name             string          `json:"name,omitempty"`
	ToolCallID       string          `json:"tool_call_id,omitempty"`
	ToolCalls        []APIToolCall    `json:"tool_calls,omitempty"`
	AdditionalKwargs map[string]any  `json:"additional_kwargs,omitempty"`
	ResponseMetadata map[string]any  `json:"response_metadata,omitempty"`
	UsageMetadata    *APIUsageMetadata `json:"usage_metadata,omitempty"`
}

// APIToolCall is a single tool call within an AI message.
type APIToolCall struct {
	Name  string         `json:"name"`
	Args  map[string]any `json:"args"`
	ID    string         `json:"id,omitempty"`
	Type  string         `json:"type,omitempty"`
}

// APIUsageMetadata represents token usage metadata for an AI message.
type APIUsageMetadata struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

// APIRun is the API Run type.
type APIRun struct {
	RunID             string         `json:"run_id"`
	ThreadID          string         `json:"thread_id"`
	AssistantID       string         `json:"assistant_id"`
	CreatedAt         string         `json:"created_at"`
	UpdatedAt         string         `json:"updated_at"`
	Status            string         `json:"status"`
	Metadata          map[string]any `json:"metadata"`
	MultitaskStrategy string         `json:"multitask_strategy,omitempty"`
}

// ---------------------------------------------------------------------------
// Conversion: internal → wire format
// ---------------------------------------------------------------------------

// roleToAPIType converts an internal role to the API message type.
// API uses "human" for user messages and "ai" for assistant messages.
func roleToAPIType(role string) string {
	switch role {
	case "user":
		return "human"
	case "assistant":
		return "ai"
	case "system":
		return "system"
	case "tool":
		return "tool"
	default:
		return role
	}
}

// apiTypeToRole converts a API message type to an internal role.
func apiTypeToRole(typ string) string {
	switch typ {
	case "human":
		return "user"
	case "ai":
		return "assistant"
	case "system":
		return "system"
	case "tool":
		return "tool"
	case "remove":
		return "remove"
	default:
		return typ
	}
}

// stateToAPIThread converts an internal state + metadata to a API thread.
func stateToAPIThread(meta ThreadMeta, s state.State) APIThread {
	// Ensure metadata is never nil — the frontend expects {} not null.
	md := meta.Metadata
	if md == nil {
		md = map[string]any{}
	}

	return APIThread{
		ThreadID:  meta.ID,
		CreatedAt: meta.CreatedAt.UTC().Format("2006-01-02T15:04:05.000Z"),
		UpdatedAt: meta.UpdatedAt.UTC().Format("2006-01-02T15:04:05.000Z"),
		Metadata:  md,
		Status:    meta.Status,
		Values: APIThreadValues{
			Title:     s.Title,
			Messages:  messagesToAPI(s.Messages),
			Artifacts: s.Artifacts,
			Todos:     todosToAPI(s.Todos),
		},
		Interrupts: map[string]any{},
	}
}

// stateToAPIThreadState converts an internal state to a API thread state.
func stateToAPIThreadState(meta ThreadMeta, s state.State) APIThreadState {
	now := meta.UpdatedAt.UTC().Format("2006-01-02T15:04:05.000Z")
	return APIThreadState{
		Values: APIThreadValues{
			Title:     s.Title,
			Messages:  messagesToAPI(s.Messages),
			Artifacts: s.Artifacts,
			Todos:     todosToAPI(s.Todos),
		},
		Next: []string{}, // empty means thread is done
		Checkpoint: APICheckpoint{
			ThreadID:     meta.ID,
			CheckpointNS: "",
			CheckpointID: fmt.Sprintf("ckpt-%d", meta.UpdatedAt.UnixNano()),
		},
		Metadata: map[string]any{
			"source": "loop",
		},
		CreatedAt: now,
		Tasks:     []APITask{},
	}
}

// todosToAPI converts internal todo items to the API wire format.
func todosToAPI(todos []state.TodoItem) []any {
	if len(todos) == 0 {
		return []any{}
	}
	result := make([]any, len(todos))
	for i, t := range todos {
		result[i] = map[string]any{
			"content": t.Content,
			"status":  t.Status,
		}
	}
	return result
}

// messagesToAPI converts a slice of internal messages to the API wire format.
// It filters out internal/synthetic messages that should not be shown in the UI.
func messagesToAPI(msgs []message.Message) []APIMessage {
	var out []APIMessage
	for _, m := range msgs {
		// Skip dynamic context reminders — they are synthetic.
		if state.IsDynamicContextReminder(m) {
			continue
		}

		lgm := messageToAPI(m)
		out = append(out, lgm)
	}
	if out == nil {
		out = []APIMessage{}
	}
	return out
}

// messageToAPI converts a single internal message to the API wire format.
func messageToAPI(m message.Message) APIMessage {
	lgm := APIMessage{
		Type:             roleToAPIType(string(m.Role)),
		ID:               m.ID,
		Name:             m.Name,
		ToolCallID:       m.ToolCallID,
		AdditionalKwargs: m.AdditionalKV,
	}

	// Content conversion: if the message has only a single text block,
	// emit a plain string; otherwise emit an array of content parts.
	if len(m.Content) == 1 && m.Content[0].Type == "text" && !m.HasToolCalls() {
		lgm.Content = m.Content[0].Text
	} else if m.HasToolCalls() {
		// For AI messages with tool calls, content is the text part
		// and tool_calls are in a separate field.
		var textParts []any
		var toolCalls []APIToolCall
		for _, b := range m.Content {
			if b.Type == "text" && b.Text != "" {
				textParts = append(textParts, map[string]any{
					"type": "text",
					"text": b.Text,
				})
			}
			if b.Type == "tool_use" && b.ToolUse != nil {
				args, _ := b.ToolUse.Input.(map[string]any)
				if args == nil {
					args = map[string]any{}
				}
				toolCalls = append(toolCalls, APIToolCall{
					Name: b.ToolUse.Name,
					Args: args,
					ID:   b.ToolUse.ID,
					Type: "tool_call",
				})
			}
		}
		lgm.ToolCalls = toolCalls
		if len(textParts) == 0 {
			lgm.Content = ""
		} else if len(textParts) == 1 {
			lgm.Content = textParts[0].(map[string]any)["text"]
		} else {
			lgm.Content = textParts
		}
	} else if len(m.Content) > 0 {
		// Complex content (e.g. tool results with images).
		var parts []any
		for _, b := range m.Content {
			switch b.Type {
			case "text":
				parts = append(parts, map[string]any{
					"type": "text",
					"text": b.Text,
				})
			case "tool_result":
				parts = append(parts, map[string]any{
					"type":    "tool_result",
					"content": b.ToolResult.Content,
				})
			}
		}
		lgm.Content = parts
	} else {
		lgm.Content = ""
	}

	return lgm
}

// apiMessageToState converts a API message from the frontend
// submission into an internal message.
func apiMessageToState(lgm APIMessage) message.Message {
	// Frontend may send "role": "user" instead of "type": "human".
	typ := lgm.Type
	if typ == "" {
		typ = lgm.Role
	}
	role := apiTypeToRole(typ)

	m := message.Message{
		ID:               lgm.ID,
		Role:             types.Role(roleToInternal(role)),
		Name:             lgm.Name,
		ToolCallID:       lgm.ToolCallID,
		AdditionalKV:     lgm.AdditionalKwargs,
	}

	// Parse content.
	switch c := lgm.Content.(type) {
	case string:
		if c != "" {
			m.Content = []message.ContentBlock{message.TextBlock(c)}
		}
	case []any:
		for _, part := range c {
			p, ok := part.(map[string]any)
			if !ok {
				continue
			}
			typ, _ := p["type"].(string)
			switch typ {
			case "text":
				text, _ := p["text"].(string)
				m.Content = append(m.Content, message.TextBlock(text))
			}
		}
	case nil:
		// no content
	default:
		// Fallback: treat as string
		m.Content = []message.ContentBlock{message.TextBlock(fmt.Sprintf("%v", c))}
	}

	// Parse tool_calls from AI messages.
	if len(lgm.ToolCalls) > 0 {
		for _, tc := range lgm.ToolCalls {
			m.Content = append(m.Content, message.ToolUseContentBlock(tc.ID, tc.Name, tc.Args))
		}
	}

	// Generate an ID if missing.
	if m.ID == "" {
		m.ID = message.GenerateID(role)
	}

	return m
}

// roleToInternal converts a string role to the internal types.Role.
func roleToInternal(role string) string {
	switch role {
	case "user":
		return "user"
	case "assistant":
		return "assistant"
	case "system":
		return "system"
	case "tool":
		return "tool"
	case "remove":
		return "remove"
	default:
		return role
	}
}
