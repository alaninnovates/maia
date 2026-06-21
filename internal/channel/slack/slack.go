// Package slack implements a Slack channel integration using the Slack Events API.
//
// The channel receives events via webhook (URL verification + message events)
// and sends messages using the Slack Web API (chat.postMessage).
//
// Configuration (in config.yaml under channels.slack):
//
//	bot_token: xoxb-...       # Slack Bot User OAuth Token
//	signing_secret: ...        # Slack App Signing Secret (for request verification)
//	allowed_channels: [...]    # Optional: restrict to specific channel IDs
package slack

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/alaninnovates/maia/internal/channel"
)

// Config holds Slack channel configuration.
type Config struct {
	BotToken        string   `yaml:"bot_token"`
	SigningSecret   string   `yaml:"signing_secret"`
	AllowedChannels []string `yaml:"allowed_channels"`
}

// SlackChannel implements the channel.Channel interface for Slack.
type SlackChannel struct {
	cfg    Config
	client *http.Client
}

// New creates a new Slack channel.
func New(cfg Config) *SlackChannel {
	return &SlackChannel{
		cfg:    cfg,
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

// Name implements channel.Channel.
func (s *SlackChannel) Name() string { return "slack" }

// HandleWebhook implements channel.Channel.
// It processes Slack Events API payloads:
//   - URL verification: responds with the challenge string
//   - Event callbacks: extracts message text and returns a channel.Message
func (s *SlackChannel) HandleWebhook(ctx context.Context, body []byte) (*channel.Message, error) {
	var payload struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
		Token     string `json:"token"`
		Event     struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			User    string `json:"user"`
			Channel string `json:"channel"`
			TS      string `json:"ts"`
			BotID   string `json:"bot_id"` // present for bot messages
		} `json:"event"`
	}

	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("slack: parse payload: %w", err)
	}

	// URL verification handshake.
	if payload.Type == "url_verification" {
		// Return the challenge as a special message that the gateway can handle.
		return &channel.Message{
			ChannelType: "slack",
			Text:        payload.Challenge,
			ThreadID:    "__url_verification__",
		}, nil
	}

	// Event callback.
	if payload.Type != "event_callback" {
		return nil, nil
	}

	// Skip non-message events.
	if payload.Event.Type != "message" {
		return nil, nil
	}

	// Skip bot messages.
	if payload.Event.BotID != "" {
		return nil, nil
	}

	// Filter by allowed channels if configured.
	if len(s.cfg.AllowedChannels) > 0 {
		allowed := false
		for _, ch := range s.cfg.AllowedChannels {
			if ch == payload.Event.Channel {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, nil
		}
	}

	return &channel.Message{
		ChannelType: "slack",
		ChannelID:   payload.Event.Channel,
		UserID:      payload.Event.User,
		Text:        payload.Event.Text,
		ThreadID:    payload.Event.TS,
		MessageID:   payload.Event.TS,
	}, nil
}

// SendMessage implements channel.Channel.
// It posts a message to a Slack channel using the Web API.
// Returns the message timestamp (ts) which can be used as messageID for EditMessage.
func (s *SlackChannel) SendMessage(ctx context.Context, channelID, text string) error {
	_, err := s.sendMessageAPI(ctx, channelID, "", text)
	return err
}

// SendMessageWithThread posts a message to a Slack channel as a thread reply.
func (s *SlackChannel) SendMessageWithThread(ctx context.Context, channelID, threadTS, text string) error {
	if s.cfg.BotToken == "" {
		return fmt.Errorf("slack: bot_token not configured")
	}

	payload := map[string]string{
		"channel":   channelID,
		"text":      text,
		"thread_ts": threadTS,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("slack: marshal message: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://slack.com/api/chat.postMessage", bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("slack: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.cfg.BotToken)

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("slack: send message: %w", err)
	}
	defer resp.Body.Close()

	// Consume body to reuse connection.
	io.Copy(io.Discard, resp.Body)

	return nil
}

// EditMessage updates an existing Slack message in-place using chat.update.
// The messageID is the timestamp (ts) of the original message.
func (s *SlackChannel) EditMessage(ctx context.Context, channelID, messageID, text string) error {
	if s.cfg.BotToken == "" {
		return fmt.Errorf("slack: bot_token not configured")
	}

	payload := map[string]string{
		"channel": channelID,
		"ts":      messageID,
		"text":    text,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("slack: marshal edit message: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://slack.com/api/chat.update", bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("slack: create edit request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.cfg.BotToken)

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("slack: edit message: %w", err)
	}
	defer resp.Body.Close()

	var result struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("slack: decode edit response: %w", err)
	}
	if !result.OK {
		return fmt.Errorf("slack: edit API error: %s", result.Error)
	}

	return nil
}

// sendMessageAPI posts a message and returns the message timestamp.
func (s *SlackChannel) sendMessageAPI(ctx context.Context, channelID, threadTS, text string) (string, error) {
	if s.cfg.BotToken == "" {
		return "", fmt.Errorf("slack: bot_token not configured")
	}

	payload := map[string]string{
		"channel": channelID,
		"text":    text,
	}
	if threadTS != "" {
		payload["thread_ts"] = threadTS
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("slack: marshal message: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://slack.com/api/chat.postMessage", bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("slack: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.cfg.BotToken)

	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("slack: send message: %w", err)
	}
	defer resp.Body.Close()

	var result struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		TS    string `json:"ts"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("slack: decode response: %w", err)
	}
	if !result.OK {
		return "", fmt.Errorf("slack: API error: %s", result.Error)
	}

	return result.TS, nil
}

// VerifySignature verifies the Slack request signature.
// This should be called by the gateway before processing the webhook body.
func (s *SlackChannel) VerifySignature(timestamp, signature string, body []byte) bool {
	if s.cfg.SigningSecret == "" {
		return true // No signing secret configured; skip verification.
	}

	// Reject timestamps older than 5 minutes.
	if tsInt := parseTimestamp(timestamp); tsInt > 0 {
		if time.Since(time.Unix(tsInt, 0)) > 5*time.Minute {
			return false
		}
	}

	// Compute HMAC-SHA256.
	mac := hmac.New(sha256.New, []byte(s.cfg.SigningSecret))
	mac.Write([]byte("v0:" + timestamp + ":"))
	mac.Write(body)
	expectedMAC := hex.EncodeToString(mac.Sum(nil))
	expectedSig := "v0=" + expectedMAC

	return hmac.Equal([]byte(signature), []byte(expectedSig))
}

func parseTimestamp(s string) int64 {
	var ts int64
	fmt.Sscanf(s, "%d", &ts)
	return ts
}

// IsURLVerification checks if a webhook payload is a URL verification challenge.
func IsURLVerification(body []byte) bool {
	var payload struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return false
	}
	return payload.Type == "url_verification"
}

// GetChallenge extracts the challenge string from a URL verification payload.
func GetChallenge(body []byte) string {
	var payload struct {
		Challenge string `json:"challenge"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	return payload.Challenge
}

// Helper for Slack message formatting.
func escapeSlackText(text string) string {
	return strings.ReplaceAll(text, "&", "&amp;")
}
