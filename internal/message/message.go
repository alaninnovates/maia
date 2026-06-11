// Package message defines the immutable message model used throughout the agent
// system and the merge logic for applying message updates to state.
//
// Design notes:
//   - Messages are value types (structs, not interfaces) because they are
//     serialized/deserialized at API boundaries and stored in checkpoints.
//   - Content is modelled as a slice of ContentBlock so that multi-modal
//     messages (text + images + tool calls) are naturally represented.
//   - Merge follows the same semantics as the add_messages reducer:
//     append by default, patch-by-ID when a message has the same ID as an
//     existing one, and removal when a message's ID appears in RemoveIDs.
package message

import (
	"crypto/rand"
	"fmt"
	"slices"

	"github.com/alaninnovates/maia/pkg/types"
)

// ---------------------------------------------------------------------------
// Content blocks
// ---------------------------------------------------------------------------

// ContentBlock represents one atomic piece of content inside a message.
// Exactly one of the pointer fields must be non-nil.
type ContentBlock struct {
	Type string `json:"type"`

	// Text is set when Type == "text".
	Text string `json:"text,omitempty"`

	// Image is set when Type == "image".
	Image *ImageBlock `json:"image,omitempty"`

	// ToolUse is set when Type == "tool_use".
	ToolUse *ToolUseBlock `json:"tool_use,omitempty"`

	// ToolResult is set when Type == "tool_result".
	ToolResult *ToolResultBlock `json:"tool_result,omitempty"`
}

// ImageBlock represents an image content block (base64-encoded).
type ImageBlock struct {
	MimeType string `json:"mime_type"`
	Data     string `json:"data"` // base64-encoded image data
}

// ToolUseBlock represents a tool invocation requested by the model.
type ToolUseBlock struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Input any    `json:"input"`
}

// ToolResultBlock represents the output of a tool invocation.
type ToolResultBlock struct {
	ToolUseID string `json:"tool_use_id"`
	Content   string `json:"content"`
	IsError   bool   `json:"is_error,omitempty"`
}

// TextBlock is a convenience constructor for a text content block.
func TextBlock(text string) ContentBlock {
	return ContentBlock{Type: "text", Text: text}
}

// ToolUseContentBlock is a convenience constructor for a tool-use content block.
func ToolUseContentBlock(id, name string, input any) ContentBlock {
	return ContentBlock{
		Type:    "tool_use",
		ToolUse: &ToolUseBlock{ID: id, Name: name, Input: input},
	}
}

// ToolResultContentBlock is a convenience constructor for a tool-result content block.
func ToolResultContentBlock(toolUseID, content string, isError bool) ContentBlock {
	return ContentBlock{
		Type:       "tool_result",
		ToolResult: &ToolResultBlock{ToolUseID: toolUseID, Content: content, IsError: isError},
	}
}

// ImageContentBlock is a convenience constructor for an image content block.
func ImageContentBlock(mimeType, base64Data string) ContentBlock {
	return ContentBlock{
		Type:  "image",
		Image: &ImageBlock{MimeType: mimeType, Data: base64Data},
	}
}

// ---------------------------------------------------------------------------
// Message
// ---------------------------------------------------------------------------

// Message is an immutable value representing one turn in the conversation.
// Use the NewXxx constructors to create messages; the ID field is
// automatically populated when empty.
type Message struct {
	// ID uniquely identifies this message.  If empty on construction, a
	// random ID is generated.  The ID is used for merge-by-ID semantics.
	ID string `json:"id"`

	// Role is the author role (system, user, assistant, tool).
	Role types.Role `json:"role"`

	// Content holds the content blocks of the message.
	Content []ContentBlock `json:"content"`

	// Name is an optional sender name (used for tool messages to identify
	// which tool produced the result).
	Name string `json:"name,omitempty"`

	// ToolCallID is set on tool-result messages to correlate with the
	// tool_use block that triggered the call.
	ToolCallID string `json:"tool_call_id,omitempty"`

	// AdditionalKV stores arbitrary metadata that middleware or tools may
	// attach (e.g. "ephemeral": true, "dynamic_context_reminder": true).
	AdditionalKV map[string]any `json:"additional_kwargs,omitempty"`
}

// newID generates a random message ID with the given prefix.
func newID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s-%x", prefix, b)
}

// GenerateID generates a random message ID with the given prefix.
// This is the exported version of newID for use by other packages.
func GenerateID(prefix string) string {
	return newID(prefix)
}

// NewSystemMessage creates a system message with text content.
func NewSystemMessage(text string) Message {
	return Message{
		ID:      newID("sys"),
		Role:    types.RoleSystem,
		Content: []ContentBlock{TextBlock(text)},
	}
}

// NewUserMessage creates a user message with text content.
func NewUserMessage(text string) Message {
	return Message{
		ID:      newID("usr"),
		Role:    types.RoleUser,
		Content: []ContentBlock{TextBlock(text)},
	}
}

// NewUserMessageWithBlocks creates a user message with arbitrary content blocks.
func NewUserMessageWithBlocks(blocks ...ContentBlock) Message {
	return Message{
		ID:      newID("usr"),
		Role:    types.RoleUser,
		Content: blocks,
	}
}

// NewAssistantMessage creates an assistant message with the given content blocks.
func NewAssistantMessage(blocks ...ContentBlock) Message {
	return Message{
		ID:      newID("asst"),
		Role:    types.RoleAssistant,
		Content: blocks,
	}
}

// NewAssistantTextMessage creates an assistant message with a single text block.
func NewAssistantTextMessage(text string) Message {
	return NewAssistantMessage(TextBlock(text))
}

// NewToolMessage creates a tool-result message.
func NewToolMessage(toolCallID, content string, isError bool) Message {
	return Message{
		ID:         newID("tool"),
		Role:       types.RoleTool,
		ToolCallID: toolCallID,
		Content:    []ContentBlock{TextBlock(content)},
		AdditionalKV: map[string]any{
			"is_error": isError,
		},
	}
}

// Text extracts the concatenated text content from all text blocks.
// Returns empty string if no text blocks are present.
func (m Message) Text() string {
	var s string
	for _, b := range m.Content {
		if b.Type == "text" {
			s += b.Text
		}
	}
	return s
}

// ToolCalls returns all tool_use content blocks in order.
func (m Message) ToolCalls() []ToolUseBlock {
	var calls []ToolUseBlock
	for _, b := range m.Content {
		if b.Type == "tool_use" && b.ToolUse != nil {
			calls = append(calls, *b.ToolUse)
		}
	}
	return calls
}

// HasToolCalls reports whether the message contains any tool_use blocks.
func (m Message) HasToolCalls() bool {
	for _, b := range m.Content {
		if b.Type == "tool_use" {
			return true
		}
	}
	return false
}

// GetAdditional returns the value for the given key from AdditionalKV,
// or the provided default if the key is absent.
func (m Message) GetAdditional(key string, defaultVal any) any {
	if m.AdditionalKV == nil {
		return defaultVal
	}
	v, ok := m.AdditionalKV[key]
	if !ok {
		return defaultVal
	}
	return v
}

// SetAdditional returns a new Message with the key set in AdditionalKV.
// The original message is not mutated.
func (m Message) SetAdditional(key string, value any) Message {
	kv := make(map[string]any, len(m.AdditionalKV)+1)
	for k, v := range m.AdditionalKV {
		kv[k] = v
	}
	kv[key] = value
	m.AdditionalKV = kv
	return m
}

// Clone returns a deep copy of the message.
func (m Message) Clone() Message {
	cp := m
	cp.Content = slices.Clone(cp.Content)
	if cp.AdditionalKV != nil {
		cp.AdditionalKV = make(map[string]any, len(m.AdditionalKV))
		for k, v := range m.AdditionalKV {
			cp.AdditionalKV[k] = v
		}
	}
	return cp
}

// ---------------------------------------------------------------------------
// Merge (add_messages semantics)
// ---------------------------------------------------------------------------

// Merge applies the add_messages reducer semantics: messages are appended,
// except when an incoming message shares an ID with an existing one (patch),
// or when an incoming message appears in RemoveIDs (delete).
func Merge(existing, incoming []Message) []Message {
	if len(incoming) == 0 {
		return existing
	}

	// Build an index of existing messages by ID for O(1) patch lookup.
	idx := make(map[string]int, len(existing))
	for i, m := range existing {
		if m.ID != "" {
			idx[m.ID] = i
		}
	}

	// Collect IDs to remove.
	removeSet := make(map[string]struct{})
	for _, m := range incoming {
		if m.Role == "remove" {
			removeSet[m.ID] = struct{}{}
		}
	}

	result := make([]Message, 0, len(existing)+len(incoming))

	// Copy existing messages, skipping those in removeSet.
	for _, m := range existing {
		if _, ok := removeSet[m.ID]; ok {
			continue
		}
		result = append(result, m)
	}

	// Apply incoming messages.
	for _, m := range incoming {
		if m.Role == "remove" {
			continue
		}
		if pos, ok := idx[m.ID]; ok && m.ID != "" {
			// Patch in-place at the same position.
			result[pos] = m
		} else {
			result = append(result, m)
		}
	}

	return result
}
