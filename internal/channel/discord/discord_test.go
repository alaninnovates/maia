package discord

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/alaninnovates/maia/internal/channel"
)

func TestDiscordName(t *testing.T) {
	d := New(Config{})
	if d.Name() != "discord" {
		t.Errorf("Name() = %q, want discord", d.Name())
	}
}

func TestDiscordHandleWebhookPing(t *testing.T) {
	d := New(Config{})

	body, _ := json.Marshal(map[string]any{"type": 1})
	msg, err := d.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg == nil {
		t.Fatal("expected message for ping, got nil")
	}
	if msg.Text != "__ping__" {
		t.Errorf("Text = %q, want __ping__", msg.Text)
	}
}

func TestDiscordHandleWebhookMessageCreate(t *testing.T) {
	d := New(Config{})

	body, _ := json.Marshal(map[string]any{
		"op": 0,
		"t":  "MESSAGE_CREATE",
		"d": map[string]any{
			"id":        "999",
			"channel_id": "channel-1",
			"content":   "Hello from Discord!",
			"author": map[string]any{
				"id":       "user-1",
				"username": "Alice",
				"bot":      false,
			},
			"guild_id": "guild-1",
		},
	})

	msg, err := d.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg == nil {
		t.Fatal("expected message, got nil")
	}
	if msg.Text != "Hello from Discord!" {
		t.Errorf("Text = %q", msg.Text)
	}
	if msg.ChannelType != "discord" {
		t.Errorf("ChannelType = %q", msg.ChannelType)
	}
	if msg.ChannelID != "channel-1" {
		t.Errorf("ChannelID = %q", msg.ChannelID)
	}
	if msg.UserID != "user-1" {
		t.Errorf("UserID = %q", msg.UserID)
	}
	if msg.MessageID != "999" {
		t.Errorf("MessageID = %q", msg.MessageID)
	}
}

func TestDiscordHandleWebhookBotMessage(t *testing.T) {
	d := New(Config{})

	body, _ := json.Marshal(map[string]any{
		"op": 0,
		"t":  "MESSAGE_CREATE",
		"d": map[string]any{
			"id":        "999",
			"channel_id": "channel-1",
			"content":   "Bot message",
			"author": map[string]any{
				"id":       "bot-1",
				"username": "Bot",
				"bot":      true,
			},
		},
	})

	msg, err := d.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg != nil {
		t.Errorf("expected nil for bot message, got %+v", msg)
	}
}

func TestDiscordHandleWebhookGuildFilter(t *testing.T) {
	d := New(Config{AllowedGuilds: []string{"guild-allowed"}})

	body, _ := json.Marshal(map[string]any{
		"op": 0,
		"t":  "MESSAGE_CREATE",
		"d": map[string]any{
			"id":        "999",
			"channel_id": "channel-1",
			"content":   "Hello!",
			"author": map[string]any{
				"id":       "user-1",
				"username": "Alice",
				"bot":      false,
			},
			"guild_id": "guild-blocked",
		},
	})

	msg, err := d.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg != nil {
		t.Errorf("expected nil for disallowed guild, got %+v", msg)
	}
}

func TestDiscordSendMessageNoToken(t *testing.T) {
	d := New(Config{})
	err := d.SendMessage(context.Background(), "channel-1", "Hello")
	if err == nil {
		t.Error("expected error when bot_token is empty")
	}
}

func TestDiscordEditMessageNoToken(t *testing.T) {
	d := New(Config{})
	err := d.EditMessage(context.Background(), "channel-1", "msg-1", "Updated")
	if err == nil {
		t.Error("expected error when bot_token is empty")
	}
}

func TestDiscordTruncate(t *testing.T) {
	tests := []struct {
		input  string
		maxLen int
		want   int
	}{
		{"short", 10, 5},
		{"exactly10c", 10, 10},
		{"this is a very long string that exceeds the limit", 20, 20},
	}
	for _, tt := range tests {
		result := truncate(tt.input, tt.maxLen)
		if len(result) > tt.maxLen {
			t.Errorf("truncate(%q, %d) = %q (len %d), want len <= %d", tt.input, tt.maxLen, result, len(result), tt.maxLen)
		}
	}
}

func TestFormatPingResponse(t *testing.T) {
	resp := FormatPingResponse()
	if resp["type"] != 1 {
		t.Errorf("ping response type = %v, want 1", resp["type"])
	}
}

// Ensure DiscordChannel implements channel.Channel.
var _ channel.Channel = (*DiscordChannel)(nil)
