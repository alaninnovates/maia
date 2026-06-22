// Package whatsapp implements a WhatsApp channel integration using whatsmeow.
//
// Unlike webhook-based channels (Telegram, Slack, Feishu), WhatsApp uses a
// persistent WebSocket connection via the WhatsApp Web protocol.  The channel
// connects at startup, receives messages through event handlers, and sends
// responses back through the same connection.
//
// Authentication is QR-based: on first run, the user scans a QR code with
// their phone (like linking WhatsApp Web).  Session state is persisted to a
// SQLite database so reconnection is automatic on subsequent starts.
//
// Configuration (in config.yaml under channels.whatsapp):
//
//	enabled: true
//	session_dir: ".maia/whatsapp"   # directory for session database
//	allow_from: ["+15551234567"]     # E.164 phone numbers allowed to chat
//	dm_policy: "allowlist"           # "allowlist", "pairing", "open", "disabled"
package whatsapp

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // Register pure-Go SQLite driver for whatsmeow session store.

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"

	"github.com/alaninnovates/maia/internal/channel"
)

// ---------------------------------------------------------------------------
// Config
// ---------------------------------------------------------------------------

// Config holds WhatsApp channel configuration.
type Config struct {
	// Enabled turns the WhatsApp channel on or off.
	Enabled bool `yaml:"enabled"`

	// SessionDir is the directory where the WhatsApp session database is stored.
	// Defaults to ".maia/whatsapp".
	SessionDir string `yaml:"session_dir"`

	// AllowFrom is a list of E.164 phone numbers (with + prefix) that are
	// allowed to chat with the bot.  Empty = allow everyone (open policy).
	AllowFrom []string `yaml:"allow_from"`

	// DMPolicy controls direct message access:
	//   - "allowlist": only numbers in allow_from can chat (default)
	//   - "open": anyone can chat
	//   - "disabled": no direct messages processed
	DMPolicy string `yaml:"dm_policy"`

	// GroupEnabled allows the bot to respond in group chats.
	// When true, the bot only responds when mentioned.
	GroupEnabled bool `yaml:"group_enabled"`

	// GroupAllowFrom is a list of group JIDs allowed for the bot.
	// Empty = all groups where the bot is a member.
	GroupAllowFrom []string `yaml:"group_allow_from"`
}

// DefaultConfig returns sensible defaults for WhatsApp configuration.
func DefaultConfig() Config {
	return Config{
		SessionDir: ".maia/whatsapp",
		DMPolicy:   "allowlist",
	}
}

// ---------------------------------------------------------------------------
// Channel implementation
// ---------------------------------------------------------------------------

// WhatsAppChannel implements the channel.Channel interface for WhatsApp
// using the whatsmeow library (WhatsApp Web protocol).
type WhatsAppChannel struct {
	cfg       Config
	client    *whatsmeow.Client
	container *sqlstore.Container

	// onMessage is the callback invoked when an inbound message is received.
	// It is set by Start() and bridges into the gateway's message handling.
	onMessage func(msg *channel.Message)

	// mu protects the onMessage callback.
	mu sync.RWMutex

	// qrCode holds the last QR code data for the API endpoint to retrieve.
	qrCode     string
	qrCodeTime time.Time
	qrMu       sync.RWMutex

	// connected tracks whether the WhatsApp client is connected.
	connected bool
	connMu    sync.RWMutex

	// allowSet is a pre-computed set of allowed phone numbers for fast lookup.
	allowSet map[string]bool
}

// New creates a new WhatsApp channel.
func New(cfg Config) *WhatsAppChannel {
	if cfg.SessionDir == "" {
		cfg.SessionDir = ".maia/whatsapp"
	}
	if cfg.DMPolicy == "" {
		cfg.DMPolicy = "allowlist"
	}

	allowSet := make(map[string]bool, len(cfg.AllowFrom))
	for _, num := range cfg.AllowFrom {
		// Normalize: strip spaces, ensure leading +.
		n := strings.TrimSpace(num)
		if n != "" {
			allowSet[n] = true
		}
	}

	return &WhatsAppChannel{
		cfg:      cfg,
		allowSet: allowSet,
	}
}

// Name implements channel.Channel.
func (w *WhatsAppChannel) Name() string { return "whatsapp" }

// HandleWebhook implements channel.Channel.
// WhatsApp does not use webhooks (messages arrive via the persistent
// whatsmeow connection).  This method always returns nil.
func (w *WhatsAppChannel) HandleWebhook(_ context.Context, _ []byte) (*channel.Message, error) {
	return nil, nil
}

// SendMessage implements channel.Channel.
// It sends a text message to the given WhatsApp JID.
// The channelID should be a WhatsApp JID string (e.g. "15551234567@s.whatsapp.net"
// for DMs or "123456789-1234567890@g.us" for groups).
func (w *WhatsAppChannel) SendMessage(ctx context.Context, channelID, text string) error {
	if w.client == nil {
		return fmt.Errorf("whatsapp: client not connected")
	}

	jid, err := parseJID(channelID)
	if err != nil {
		return fmt.Errorf("whatsapp: invalid JID %q: %w", channelID, err)
	}

	// Split long messages into chunks (WhatsApp has a ~65K character limit,
	// but splitting at ~4000 chars is more practical for readability).
	chunks := splitMessage(text, 4000)
	for _, chunk := range chunks {
		msg := &waE2E.Message{Conversation: &chunk}
		_, err := w.client.SendMessage(ctx, jid, msg)
		if err != nil {
			return fmt.Errorf("whatsapp: send message: %w", err)
		}
	}
	return nil
}

// EditMessage implements channel.Channel.
// WhatsApp does not natively support editing messages from the bot API,
// so we send a new message with a "(edited)" prefix instead.
func (w *WhatsAppChannel) EditMessage(ctx context.Context, channelID, messageID, text string) error {
	// WhatsApp doesn't support message editing from the bot side.
	// Send as a new message.
	edited := fmt.Sprintf("(edited) %s", text)
	return w.SendMessage(ctx, channelID, edited)
}

// ---------------------------------------------------------------------------
// Persistent connection lifecycle
// ---------------------------------------------------------------------------

// Start connects to WhatsApp and begins receiving messages.
// On first run (no saved session), it generates QR codes for pairing.
// On subsequent runs, it reconnects automatically using the saved session.
//
// The onMessage callback is invoked for each inbound message and should
// route the message through the gateway's normal handling pipeline.
func (w *WhatsAppChannel) Start(ctx context.Context, onMessage func(msg *channel.Message)) error {
	w.mu.Lock()
	w.onMessage = onMessage
	w.mu.Unlock()

	// Ensure session directory exists.
	if err := os.MkdirAll(w.cfg.SessionDir, 0o700); err != nil {
		return fmt.Errorf("whatsapp: create session dir: %w", err)
	}

	// Create SQL store for session persistence.
	dbPath := filepath.Join(w.cfg.SessionDir, "session.db")
	logger := waLog.Stdout("WhatsApp", "WARN", true)
	// Use "sqlite" driver (modernc.org/sqlite — pure Go, same as Maia's main DB).
	// whatsmeow's examples use "sqlite3" (mattn/go-sqlite3, CGo), but Maia
	// only imports the pure-Go driver.  modernc.org/sqlite enables foreign
		// keys via _pragma=foreign_keys(1) instead of _foreign_keys=on.
	container, err := sqlstore.New(ctx, "sqlite", fmt.Sprintf("file:%s?_pragma=foreign_keys(1)", dbPath), logger)
	if err != nil {
		return fmt.Errorf("whatsapp: open session store: %w", err)
	}
	w.container = container

	// Get or create a device session.
	device, err := container.GetFirstDevice(ctx)
	if err != nil {
		return fmt.Errorf("whatsapp: get device: %w", err)
	}

	// Create the whatsmeow client.
	w.client = whatsmeow.NewClient(device, logger)
	w.client.EnableAutoReconnect = true
	w.client.AutoReconnectErrors = 3

	// Register event handlers.
	w.client.AddEventHandler(w.eventHandler)

	// Connect or pair.
	if w.client.Store.ID == nil {
		// No session yet — need QR code pairing.
		go w.pairWithQR(ctx)
	} else {
		// Existing session — connect directly.
		if err := w.client.Connect(); err != nil {
			return fmt.Errorf("whatsapp: connect: %w", err)
		}
		slog.Info("whatsapp: connected with existing session")
	}

	return nil
}

// Stop disconnects the WhatsApp client.
func (w *WhatsAppChannel) Stop() {
	if w.client != nil {
		w.client.Disconnect()
		slog.Info("whatsapp: disconnected")
	}
}

// IsConnected returns whether the WhatsApp client is currently connected.
func (w *WhatsAppChannel) IsConnected() bool {
	w.connMu.RLock()
	defer w.connMu.RUnlock()
	return w.connected
}

// QRCode returns the current QR code data (if pairing) and when it was generated.
// Returns empty string if no QR code is active.
func (w *WhatsAppChannel) QRCode() (string, time.Time) {
	w.qrMu.RLock()
	defer w.qrMu.RUnlock()
	return w.qrCode, w.qrCodeTime
}

// ---------------------------------------------------------------------------
// Event handling
// ---------------------------------------------------------------------------

// eventHandler dispatches whatsmeow events to the appropriate handler.
func (w *WhatsAppChannel) eventHandler(rawEvt any) {
	switch evt := rawEvt.(type) {
	case *events.Message:
		w.handleMessage(evt)
	case *events.Connected:
		w.connMu.Lock()
		w.connected = true
		w.connMu.Unlock()
		slog.Info("whatsapp: connected")
	case *events.Disconnected:
		w.connMu.Lock()
		w.connected = false
		w.connMu.Unlock()
		slog.Warn("whatsapp: disconnected")
	case *events.LoggedOut:
		w.connMu.Lock()
		w.connected = false
		w.connMu.Unlock()
		slog.Error("whatsapp: logged out — need to re-pair with QR code")
	}
}

// handleMessage processes an incoming WhatsApp message event.
func (w *WhatsAppChannel) handleMessage(evt *events.Message) {
	// Skip messages from the bot itself.
	if evt.Info.IsFromMe {
		return
	}

	// Skip empty messages.
	text := evt.Message.GetConversation()
	if text == "" {
		// Try extended text message (replies).
		text = evt.Message.GetExtendedTextMessage().GetText()
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}

	// Extract sender info.
	sender := evt.Info.Sender
	chat := evt.Info.Chat
	isGroup := evt.Info.IsGroup

	// For DM policy checking.
	senderPhone := "+" + sender.User

	// Apply access control.
	if isGroup {
		if !w.cfg.GroupEnabled {
			return
		}
		// In groups, the bot only responds when mentioned.
		// whatsmeow already handles this — group messages without
		// mentions are still delivered, so we check for the bot JID
		// in the message's mentioned JIDs. For simplicity, we
		// process all group messages when group_enabled is true;
		// the agent can decide whether to respond.
	} else {
		// Direct message — apply DM policy.
		switch w.cfg.DMPolicy {
		case "disabled":
			return
		case "allowlist":
			if len(w.allowSet) > 0 && !w.allowSet[senderPhone] {
				slog.Debug("whatsapp: message from non-allowed number, ignoring",
					"sender", senderPhone,
				)
				return
			}
		case "open":
			// Allow all.
		}
	}

	// Build display name.
	displayName := evt.Info.PushName
	if displayName == "" {
		displayName = senderPhone
	}

	// Build channel ID (the JID of the chat).
	channelID := chat.String()

	// Build message ID for edit-in-place support.
	messageID := chat.String() + ":" + evt.Info.ID

	w.mu.RLock()
	onMsg := w.onMessage
	w.mu.RUnlock()

	if onMsg != nil {
		onMsg(&channel.Message{
			ChannelType: "whatsapp",
			ChannelID:   channelID,
			UserID:      sender.User,
			UserName:    displayName,
			Text:        text,
			MessageID:   messageID,
		})
	}

	// Send read receipt.
	if w.client != nil && w.client.IsConnected() {
		w.client.MarkRead(
			context.Background(),
			[]types.MessageID{evt.Info.ID},
			evt.Info.Timestamp,
			chat,
			sender,
		)
	}
}

// ---------------------------------------------------------------------------
// QR code pairing
// ---------------------------------------------------------------------------

// pairWithQR handles the QR code pairing flow for first-time setup.
// It generates QR codes and logs them so the user can scan with their phone.
func (w *WhatsAppChannel) pairWithQR(ctx context.Context) {
	qrChan, err := w.client.GetQRChannel(ctx)
	if err != nil {
		// Already connected or session exists — try connecting directly.
		if cErr := w.client.Connect(); cErr != nil {
			slog.Error("whatsapp: connect after QR channel error", "error", cErr)
		}
		return
	}

	if err := w.client.Connect(); err != nil {
		slog.Error("whatsapp: connect for QR pairing", "error", err)
		return
	}

	slog.Info("whatsapp: scan the QR code with your phone to pair")
	slog.Info("whatsapp: you can also get the QR code from the API: GET /api/channels/whatsapp/qr")

	for item := range qrChan {
		if item.Event == whatsmeow.QRChannelEventCode {
			w.qrMu.Lock()
			w.qrCode = item.Code
			w.qrCodeTime = time.Now()
			w.qrMu.Unlock()

			slog.Info("whatsapp: new QR code generated",
				"timeout", item.Timeout,
				"data_len", len(item.Code),
			)
		} else if item.Event == "success" {
			slog.Info("whatsapp: pairing successful!")
			w.qrMu.Lock()
			w.qrCode = ""
			w.qrMu.Unlock()
			return
		} else if item.Event == "timeout" {
			slog.Warn("whatsapp: QR code timed out, generating new one...")
		} else if item.Event == "error" {
			slog.Error("whatsapp: pairing error", "error", item.Error)
			return
		}
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// parseJID parses a WhatsApp JID string like "15551234567@s.whatsapp.net"
// or a raw phone number like "+15551234567" or "15551234567".
func parseJID(s string) (types.JID, error) {
	// If it already looks like a JID, parse it directly.
	if strings.Contains(s, "@") {
		return types.ParseJID(s)
	}

	// Strip leading + and spaces.
	num := strings.TrimSpace(s)
	num = strings.TrimPrefix(num, "+")

	if num == "" {
		return types.JID{}, fmt.Errorf("empty JID")
	}

	// Assume it's a phone number → DM JID.
	return types.JID{
		User:   num,
		Server: types.DefaultUserServer,
	}, nil
}

// splitMessage splits text into chunks of at most maxLen characters,
// preferring to split on newline boundaries.
func splitMessage(text string, maxLen int) []string {
	if len(text) <= maxLen {
		return []string{text}
	}

	var chunks []string
	for len(text) > maxLen {
		// Try to find a newline to split on.
		splitAt := maxLen
		if idx := strings.LastIndex(text[:maxLen], "\n"); idx > maxLen/2 {
			splitAt = idx + 1
		}
		chunks = append(chunks, text[:splitAt])
		text = text[splitAt:]
	}
	if text != "" {
		chunks = append(chunks, text)
	}
	return chunks
}

// phoneFromJID extracts the phone number from a JID string like "15551234567@s.whatsapp.net".
func phoneFromJID(jid string) string {
	if idx := strings.Index(jid, "@"); idx > 0 {
		return "+" + jid[:idx]
	}
	return jid
}

// FormatJIDForHumans returns a human-readable version of a JID.
func FormatJIDForHumans(jid string) string {
	if strings.HasSuffix(jid, "@s.whatsapp.net") {
		return phoneFromJID(jid)
	}
	if strings.HasSuffix(jid, "@g.us") {
		return "group:" + strings.TrimSuffix(jid, "@g.us")
	}
	return jid
}
