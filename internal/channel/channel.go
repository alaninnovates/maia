// Package channel defines the interface for IM channel integrations.
//
// IM channels (Feishu, Slack, Telegram, etc.) bridge external chat
// platforms into the Maia agent.  Messages received from a channel are
// forwarded to the agent, and the agent's responses are sent back to
// the channel.
//
// Built-in commands (/help, /new, /status) are handled by the channel
// layer without involving the agent.  Regular messages are forwarded
// to the agent for processing.
package channel

import (
	"context"
	"fmt"
	"strings"
)

// Message represents a message from an IM channel.
type Message struct {
	// ChannelType identifies the source channel (e.g. "feishu", "slack").
	ChannelType string `json:"channel_type"`

	// ChannelID is the channel/conversation identifier.
	ChannelID string `json:"channel_id"`

	// UserID is the sender's identifier.
	UserID string `json:"user_id"`

	// UserName is the sender's display name.
	UserName string `json:"user_name"`

	// Text is the message content.
	Text string `json:"text"`

	// ThreadID maps the channel conversation to a Maia thread (optional).
	ThreadID string `json:"thread_id,omitempty"`

	// MessageID is the platform-specific message identifier (e.g. Slack ts,
	// Telegram message_id, Feishu message_id). Used for edit-in-place.
	MessageID string `json:"message_id,omitempty"`
}

// Channel is the interface that IM channel integrations must implement.
type Channel interface {
	// Name returns the channel type identifier (e.g. "feishu").
	Name() string

	// HandleWebhook processes an incoming webhook request from the IM platform.
	// Returns the parsed message or an error.
	HandleWebhook(ctx context.Context, body []byte) (*Message, error)

	// SendMessage sends a response back to the IM channel.
	SendMessage(ctx context.Context, channelID, text string) error

	// EditMessage updates an existing message in-place.  Returns an error if
	// the channel does not support editing (e.g. the platform has no edit API).
	// The messageID is the platform-specific identifier returned by SendMessage.
	EditMessage(ctx context.Context, channelID, messageID, text string) error
}

// PersistentChannel is an optional interface for channels that maintain a
// persistent connection (e.g. WhatsApp via whatsmeow) rather than receiving
// messages via HTTP webhooks.
//
// When a channel implements PersistentChannel, the gateway calls Start()
// after registration.  Incoming messages are delivered through the onMessage
// callback instead of the HandleWebhook method.
type PersistentChannel interface {
	Channel

	// Start connects to the messaging platform and begins receiving messages.
	// The onMessage callback is called for each incoming message and should
	// route it through the gateway's normal handling pipeline.
	Start(ctx context.Context, onMessage func(msg *Message)) error

	// Stop disconnects from the messaging platform and cleans up resources.
	Stop()
}

// EditNotSupported is returned by channels that do not support message editing.
var EditNotSupported = fmt.Errorf("channel does not support message editing")

// CommandHandler handles slash commands received from IM channels.
// Commands are short instructions (e.g. /help, /new, /status) that
// are handled locally without invoking the agent.
type CommandHandler struct {
	channels *Registry
}

// NewCommandHandler creates a command handler for the given channel registry.
func NewCommandHandler(registry *Registry) *CommandHandler {
	return &CommandHandler{channels: registry}
}

// HandleCommand checks if a message is a slash command and handles it.
// Returns (response, true) if the message was a command, ("", false) otherwise.
func (h *CommandHandler) HandleCommand(msg *Message) (string, bool) {
	text := strings.TrimSpace(msg.Text)
	if !strings.HasPrefix(text, "/") {
		return "", false
	}

	// Split command and arguments.
	parts := strings.SplitN(text, " ", 2)
	cmd := strings.ToLower(parts[0])
	arg := ""
	if len(parts) > 1 {
		arg = strings.TrimSpace(parts[1])
	}

	switch cmd {
	case "/help":
		return h.handleHelp(), true
	case "/new":
		return h.handleNew(msg, arg), true
	case "/status":
		return h.handleStatus(msg), true
	default:
		return fmt.Sprintf("Unknown command: %s\nType /help for available commands.", cmd), true
	}
}

func (h *CommandHandler) handleHelp() string {
	return `Available commands:
  /help    — Show this help message
  /new     — Start a new conversation (clears current thread)
  /status  — Show current conversation status

Just type a message to chat with Maia!`
}

func (h *CommandHandler) handleNew(msg *Message, arg string) string {
	// Clear the thread association — the next message from this channel
	// will create a new thread.
	if msg.ThreadID != "" {
		return fmt.Sprintf("✅ Starting a new conversation. Previous thread: %s", msg.ThreadID)
	}
	return "✅ Starting a new conversation."
}

func (h *CommandHandler) handleStatus(msg *Message) string {
	if msg.ThreadID == "" {
		return "📋 No active conversation. Type a message to start one!"
	}
	return fmt.Sprintf("📋 Active conversation: %s", msg.ThreadID)
}

// Registry manages channel connections.
type Registry struct {
	channels map[string]Channel
}

// NewRegistry creates an empty channel registry.
func NewRegistry() *Registry {
	return &Registry{channels: make(map[string]Channel)}
}

// Register adds a channel to the registry.
func (r *Registry) Register(ch Channel) {
	r.channels[ch.Name()] = ch
}

// Get returns a channel by name.
func (r *Registry) Get(name string) (Channel, bool) {
	ch, ok := r.channels[name]
	return ch, ok
}

// List returns all registered channel names.
func (r *Registry) List() []string {
	names := make([]string, 0, len(r.channels))
	for name := range r.channels {
		names = append(names, name)
	}
	return names
}
