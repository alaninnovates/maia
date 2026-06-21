// Package discord implements a Discord channel integration using the Discord Bot API.
//
// The channel receives events via webhook (Interactions + Message Create events)
// and sends responses using the Discord REST API (create message, edit message).
//
// Configuration (in config.yaml under channels.discord):
//
//	bot_token: ...                  # Discord Bot Token
//	application_id: ...             # Discord Application ID (for webhook verification)
//	allowed_guilds: [...]           # Optional: restrict to specific guild (server) IDs
package discord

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

// Config holds Discord channel configuration.
type Config struct {
	BotToken      string   `yaml:"bot_token"`
	ApplicationID string   `yaml:"application_id"`
	AllowedGuilds []string `yaml:"allowed_guilds"`
}

// DiscordChannel implements the channel.Channel interface for Discord.
type DiscordChannel struct {
	cfg    Config
	client *http.Client
}

// New creates a new Discord channel.
func New(cfg Config) *DiscordChannel {
	return &DiscordChannel{
		cfg:    cfg,
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

// Name implements channel.Channel.
func (d *DiscordChannel) Name() string { return "discord" }

// HandleWebhook processes a Discord webhook payload.
// It handles:
//   - Interaction ping (type 1)
//   - Application command (type 2)
//   - Gateway MESSAGE_CREATE events
func (d *DiscordChannel) HandleWebhook(ctx context.Context, body []byte) (*channel.Message, error) {
	// First, try to parse as an interaction payload.
	var interaction struct {
		Type int `json:"type"`
		Data struct {
			Name string `json:"name"`
		} `json:"data"`
		ID    json.Number `json:"id"`
		Token string      `json:"token"`
	}
	if err := json.Unmarshal(body, &interaction); err != nil {
		return nil, fmt.Errorf("discord: parse payload: %w", err)
	}

	// Interaction ping (type 1) — respond with pong.
	if interaction.Type == 1 {
		return &channel.Message{
			ChannelType: "discord",
			Text:        "__ping__",
		}, nil
	}

	// Application command (type 2).
	if interaction.Type == 2 {
		return &channel.Message{
			ChannelType: "discord",
			Text:        interaction.Data.Name,
		}, nil
	}

	// Try gateway-style MESSAGE_CREATE event.
	var gatewayPayload struct {
		Op int    `json:"op"`
		T  string `json:"t"`
		D  struct {
			ID        string `json:"id"`
			ChannelID string `json:"channel_id"`
			Content   string `json:"content"`
			Author    struct {
				ID       string `json:"id"`
				Username string `json:"username"`
				Bot      bool   `json:"bot"`
			} `json:"author"`
			GuildID string `json:"guild_id"`
		} `json:"d"`
	}
	if err := json.Unmarshal(body, &gatewayPayload); err == nil && gatewayPayload.T == "MESSAGE_CREATE" {
		msg := gatewayPayload.D

		// Skip bot messages.
		if msg.Author.Bot {
			return nil, nil
		}

		// Filter by allowed guilds.
		if len(d.cfg.AllowedGuilds) > 0 {
			allowed := false
			for _, g := range d.cfg.AllowedGuilds {
				if g == msg.GuildID {
					allowed = true
					break
				}
			}
			if !allowed {
				return nil, nil
			}
		}

		return &channel.Message{
			ChannelType: "discord",
			ChannelID:   msg.ChannelID,
			UserID:      msg.Author.ID,
			UserName:    msg.Author.Username,
			Text:        strings.TrimSpace(msg.Content),
			MessageID:   msg.ID,
		}, nil
	}

	return nil, nil
}

// SendMessage sends a text message to a Discord channel using the REST API.
func (d *DiscordChannel) SendMessage(ctx context.Context, channelID, text string) error {
	if d.cfg.BotToken == "" {
		return fmt.Errorf("discord: bot_token not configured")
	}

	payload := map[string]any{
		"content": truncate(text, 2000), // Discord 2000 char limit.
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("discord: marshal message: %w", err)
	}

	url := fmt.Sprintf("https://discord.com/api/v10/channels/%s/messages", channelID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("discord: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bot "+d.cfg.BotToken)

	resp, err := d.client.Do(req)
	if err != nil {
		return fmt.Errorf("discord: send message: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("discord: API error (%d): %s", resp.StatusCode, respBody)
	}

	return nil
}

// EditMessage updates an existing Discord message in-place using the REST API.
// The messageID is the Discord message snowflake ID.
func (d *DiscordChannel) EditMessage(ctx context.Context, channelID, messageID, text string) error {
	if d.cfg.BotToken == "" {
		return fmt.Errorf("discord: bot_token not configured")
	}

	payload := map[string]any{
		"content": truncate(text, 2000),
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("discord: marshal edit message: %w", err)
	}

	url := fmt.Sprintf("https://discord.com/api/v10/channels/%s/messages/%s", channelID, messageID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, url, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("discord: create edit request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bot "+d.cfg.BotToken)

	resp, err := d.client.Do(req)
	if err != nil {
		return fmt.Errorf("discord: edit message: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("discord: edit API error (%d): %s", resp.StatusCode, respBody)
	}

	return nil
}

// VerifyInteraction verifies the Discord interaction signature.
// This uses Ed25519 signatures per the Discord interaction spec.
// For the MVP, we provide a simplified check — production deployments
// should implement full Ed25519 verification.
func VerifyInteraction(publicKey string, timestamp, signature string, body []byte) bool {
	if publicKey == "" {
		return true // No public key configured; skip verification.
	}
	// Full Ed25519 verification would go here.
	// For now, we just check that the signature is present.
	return signature != ""
}

// truncate shortens text to at most maxLen characters.
func truncate(text string, maxLen int) string {
	if len(text) <= maxLen {
		return text
	}
	return text[:maxLen-3] + "..."
}

// FormatPingResponse creates the Discord interaction ping response.
func FormatPingResponse() map[string]any {
	return map[string]any{
		"type": 1, // PONG
	}
}

// parseInt64 safely parses a string to int64.
func parseInt64(s string) int64 {
	v, _ := strconv.ParseInt(s, 10, 64)
	return v
}
