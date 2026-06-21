// Package telegram implements a Telegram channel integration using the
// Telegram Bot API.
//
// The channel receives messages via webhook and sends responses using the
// Telegram Bot API (sendMessage).
//
// Configuration (in config.yaml under channels.telegram):
//
//	bot_token: 123456:ABC...    # Telegram Bot API token from @BotFather
//	allowed_users: [...]        # Optional: restrict to specific Telegram user IDs
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/alaninnovates/maia/internal/channel"
)

// Config holds Telegram channel configuration.
type Config struct {
	BotToken     string   `yaml:"bot_token"`
	AllowedUsers []string `yaml:"allowed_users"`
}

// TelegramChannel implements the channel.Channel interface for Telegram.
type TelegramChannel struct {
	cfg    Config
	client *http.Client
}

// New creates a new Telegram channel.
func New(cfg Config) *TelegramChannel {
	return &TelegramChannel{
		cfg:    cfg,
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

// Name implements channel.Channel.
func (t *TelegramChannel) Name() string { return "telegram" }

// HandleWebhook implements channel.Channel.
// It processes Telegram update payloads, extracting message text.
func (t *TelegramChannel) HandleWebhook(ctx context.Context, body []byte) (*channel.Message, error) {
	var update struct {
		UpdateID int `json:"update_id"`
		Message  *struct {
			MessageID int `json:"message_id"`
			From      struct {
				ID       int    `json:"id"`
				IsBot    bool   `json:"is_bot"`
				FirstName string `json:"first_name"`
				LastName  string `json:"last_name"`
				Username  string `json:"username"`
			} `json:"from"`
			Chat struct {
				ID    int64  `json:"id"`
				Type  string `json:"type"`
				Title string `json:"title"`
			} `json:"chat"`
			Text string `json:"text"`
		} `json:"message"`
	}

	if err := json.Unmarshal(body, &update); err != nil {
		return nil, fmt.Errorf("telegram: parse update: %w", err)
	}

	if update.Message == nil {
		return nil, nil
	}

	msg := update.Message

	// Skip bot messages.
	if msg.From.IsBot {
		return nil, nil
	}

	// Filter by allowed users if configured.
	if len(t.cfg.AllowedUsers) > 0 {
		userID := strconv.Itoa(msg.From.ID)
		allowed := false
		for _, uid := range t.cfg.AllowedUsers {
			if uid == userID {
				allowed = true
				break
			}
		}
		if !allowed {
			// Message from non-allowed user, skip
			return nil, nil
		}
	}

	// Skip empty messages.
	if strings.TrimSpace(msg.Text) == "" {
		return nil, nil
	}

	// Build display name.
	displayName := msg.From.FirstName
	if msg.From.LastName != "" {
		displayName += " " + msg.From.LastName
	}

	return &channel.Message{
		ChannelType: "telegram",
		ChannelID:   strconv.FormatInt(msg.Chat.ID, 10),
		UserID:      strconv.Itoa(msg.From.ID),
		UserName:    displayName,
		Text:        msg.Text,
		ThreadID:    strconv.Itoa(msg.MessageID),
		MessageID:   strconv.FormatInt(msg.Chat.ID, 10) + ":" + strconv.Itoa(msg.MessageID),
	}, nil
}

// SendMessage implements channel.Channel.
// It sends a text message using the Telegram Bot API.
func (t *TelegramChannel) SendMessage(ctx context.Context, chatID, text string) error {
	if t.cfg.BotToken == "" {
		return fmt.Errorf("telegram: bot_token not configured")
	}

	// Telegram has a 4096 character limit per message.
	chunks := splitMessage(text, 4096)
	for _, chunk := range chunks {
		if err := t.sendChunk(ctx, chatID, chunk); err != nil {
			return err
		}
	}
	return nil
}

// EditMessage updates an existing Telegram message in-place using editMessageText.
// The messageID must be in the format "chat_id:message_id" (e.g. "123456:42").
func (t *TelegramChannel) EditMessage(ctx context.Context, channelID, messageID, text string) error {
	if t.cfg.BotToken == "" {
		return fmt.Errorf("telegram: bot_token not configured")
	}

	// Parse messageID into chat_id and message_id.
	// Format: "chatID:msgID"
	parts := strings.SplitN(messageID, ":", 2)
	if len(parts) != 2 {
		return fmt.Errorf("telegram: invalid message_id format, expected 'chat_id:message_id'")
	}

	// Telegram has a 4096 character limit per message.
	chunks := splitMessage(text, 4096)
	for i, chunk := range chunks {
		payload := map[string]any{
			"chat_id":    channelID,
			"message_id": parts[1],
			"text":       chunk,
		}
		// Only the first chunk uses editMessageText; subsequent chunks
		// are sent as new messages since Telegram can't edit into multiple.
		if i == 0 {
			if err := t.doEdit(ctx, payload); err != nil {
				return err
			}
		} else {
			if err := t.sendChunk(ctx, channelID, chunk); err != nil {
				return err
			}
		}
	}
	return nil
}

// doEdit sends an editMessageText request to the Telegram Bot API.
func (t *TelegramChannel) doEdit(ctx context.Context, payload map[string]any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("telegram: marshal edit message: %w", err)
	}

	url := fmt.Sprintf("https://api.telegram.org/bot%s/editMessageText", t.cfg.BotToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("telegram: create edit request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := t.client.Do(req)
	if err != nil {
		return fmt.Errorf("telegram: edit message: %w", err)
	}
	defer resp.Body.Close()

	var result struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		io.Copy(io.Discard, resp.Body)
		return fmt.Errorf("telegram: decode edit response: %w", err)
	}
	if !result.OK {
		return fmt.Errorf("telegram: edit API error: %s", result.Description)
	}

	return nil
}

// SendMessageAsReply sends a message as a reply to a specific message.
func (t *TelegramChannel) SendMessageAsReply(ctx context.Context, chatID, replyToMessageID, text string) error {
	if t.cfg.BotToken == "" {
		return fmt.Errorf("telegram: bot_token not configured")
	}

	chunks := splitMessage(text, 4096)
	for i, chunk := range chunks {
		payload := map[string]any{
			"chat_id": chatID,
			"text":    chunk,
		}
		// Only reply to the original message for the first chunk.
		if i == 0 && replyToMessageID != "" {
			if msgID, err := strconv.Atoi(replyToMessageID); err == nil {
				payload["reply_to_message_id"] = msgID
			}
		}

		if err := t.doSend(ctx, payload); err != nil {
			return err
		}
	}
	return nil
}

func (t *TelegramChannel) sendChunk(ctx context.Context, chatID, text string) error {
	payload := map[string]any{
		"chat_id": chatID,
		"text":    text,
	}
	return t.doSend(ctx, payload)
}

func (t *TelegramChannel) doSend(ctx context.Context, payload map[string]any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("telegram: marshal message: %w", err)
	}

	url := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", t.cfg.BotToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("telegram: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := t.client.Do(req)
	if err != nil {
		return fmt.Errorf("telegram: send message: %w", err)
	}
	defer resp.Body.Close()

	var result struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		// Still consume the body.
		io.Copy(io.Discard, resp.Body)
		return fmt.Errorf("telegram: decode response: %w", err)
	}
	if !result.OK {
		return fmt.Errorf("telegram: API error: %s", result.Description)
	}

	return nil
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

// SetWebhook configures the Telegram webhook URL.
func (t *TelegramChannel) SetWebhook(ctx context.Context, webhookURL string) error {
	if t.cfg.BotToken == "" {
		return fmt.Errorf("telegram: bot_token not configured")
	}

	payload := map[string]string{
		"url": webhookURL,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("telegram: marshal webhook payload: %w", err)
	}

	url := fmt.Sprintf("https://api.telegram.org/bot%s/setWebhook", t.cfg.BotToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("telegram: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := t.client.Do(req)
	if err != nil {
		return fmt.Errorf("telegram: set webhook: %w", err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)

	return nil
}
