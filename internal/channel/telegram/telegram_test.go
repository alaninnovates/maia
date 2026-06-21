package telegram

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/alaninnovates/maia/internal/channel"
)

func TestTelegramName(t *testing.T) {
	tg := New(Config{})
	if tg.Name() != "telegram" {
		t.Errorf("Name() = %q, want telegram", tg.Name())
	}
}

func TestTelegramHandleWebhookMessage(t *testing.T) {
	tg := New(Config{})

	body, _ := json.Marshal(map[string]any{
		"update_id": 123,
		"message": map[string]any{
			"message_id": 456,
			"from": map[string]any{
				"id":         789,
				"is_bot":     false,
				"first_name": "John",
				"last_name":  "Doe",
			},
			"chat": map[string]any{
				"id":   -1001234567890,
				"type": "group",
			},
			"text": "Hello from Telegram!",
		},
	})

	msg, err := tg.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg == nil {
		t.Fatal("expected message, got nil")
	}
	if msg.Text != "Hello from Telegram!" {
		t.Errorf("Text = %q", msg.Text)
	}
	if msg.ChannelType != "telegram" {
		t.Errorf("ChannelType = %q", msg.ChannelType)
	}
	if msg.UserID != "789" {
		t.Errorf("UserID = %q", msg.UserID)
	}
	if msg.UserName != "John Doe" {
		t.Errorf("UserName = %q", msg.UserName)
	}
	if msg.ChannelID != "-1001234567890" {
		t.Errorf("ChannelID = %q", msg.ChannelID)
	}
}

func TestTelegramHandleWebhookBotMessage(t *testing.T) {
	tg := New(Config{})

	body, _ := json.Marshal(map[string]any{
		"update_id": 123,
		"message": map[string]any{
			"message_id": 456,
			"from": map[string]any{
				"id":     999,
				"is_bot": true,
			},
			"chat": map[string]any{"id": 123, "type": "private"},
			"text": "Bot message",
		},
	})

	msg, err := tg.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg != nil {
		t.Errorf("expected nil for bot message, got %+v", msg)
	}
}

func TestTelegramHandleWebhookAllowedUsers(t *testing.T) {
	tg := New(Config{
		AllowedUsers: []string{"111", "222"},
	})

	// Message from allowed user.
	body, _ := json.Marshal(map[string]any{
		"update_id": 1,
		"message": map[string]any{
			"message_id": 2,
			"from":       map[string]any{"id": 111, "is_bot": false, "first_name": "Alice"},
			"chat":       map[string]any{"id": 111, "type": "private"},
			"text":       "Hello!",
		},
	})
	msg, err := tg.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg == nil {
		t.Error("expected message from allowed user")
	}

	// Message from disallowed user.
	body2, _ := json.Marshal(map[string]any{
		"update_id": 2,
		"message": map[string]any{
			"message_id": 3,
			"from":       map[string]any{"id": 333, "is_bot": false, "first_name": "Eve"},
			"chat":       map[string]any{"id": 333, "type": "private"},
			"text":       "Hello!",
		},
	})
	msg2, err := tg.HandleWebhook(context.Background(), body2)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg2 != nil {
		t.Errorf("expected nil for disallowed user, got %+v", msg2)
	}
}

func TestTelegramHandleWebhookEmptyMessage(t *testing.T) {
	tg := New(Config{})

	body, _ := json.Marshal(map[string]any{
		"update_id": 1,
		"message": map[string]any{
			"message_id": 2,
			"from":       map[string]any{"id": 111, "is_bot": false, "first_name": "Alice"},
			"chat":       map[string]any{"id": 111, "type": "private"},
			"text":       "   ",
		},
	})
	msg, err := tg.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg != nil {
		t.Errorf("expected nil for empty message, got %+v", msg)
	}
}

func TestTelegramHandleWebhookNoMessage(t *testing.T) {
	tg := New(Config{})

	body, _ := json.Marshal(map[string]any{
		"update_id": 1,
	})
	msg, err := tg.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg != nil {
		t.Errorf("expected nil for update without message, got %+v", msg)
	}
}

func TestTelegramSendMessageNoToken(t *testing.T) {
	tg := New(Config{})
	err := tg.SendMessage(context.Background(), "123", "Hello")
	if err == nil {
		t.Error("expected error when bot_token is empty")
	}
}

func TestTelegramEditMessageNoToken(t *testing.T) {
	tg := New(Config{})
	err := tg.EditMessage(context.Background(), "123", "123:456", "Updated")
	if err == nil {
		t.Error("expected error when bot_token is empty")
	}
}

func TestTelegramEditMessageInvalidMessageID(t *testing.T) {
	tg := New(Config{BotToken: "test-token"})
	err := tg.EditMessage(context.Background(), "123", "invalid", "Updated")
	if err == nil {
		t.Error("expected error for invalid message_id format")
	}
}

func TestTelegramHandleWebhookMessageID(t *testing.T) {
	tg := New(Config{})

	body, _ := json.Marshal(map[string]any{
		"update_id": 123,
		"message": map[string]any{
			"message_id": 456,
			"from": map[string]any{
				"id":         789,
				"is_bot":     false,
				"first_name": "John",
			},
			"chat": map[string]any{
				"id":   -1001234567890,
				"type": "group",
			},
			"text": "Hello!",
		},
	})

	msg, err := tg.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg.MessageID != "-1001234567890:456" {
		t.Errorf("MessageID = %q, want -1001234567890:456", msg.MessageID)
	}
}

func TestSplitMessage(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		maxLen int
		count  int
	}{
		{"short", "hello", 10, 1},
		{"exact", "hello", 5, 1},
		{"split", "hello world foo", 6, 3},
		{"newline", "hello\nworld\nfoo", 7, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chunks := splitMessage(tt.input, tt.maxLen)
			if len(chunks) != tt.count {
				t.Errorf("splitMessage = %d chunks, want %d", len(chunks), tt.count)
			}
			// Verify no chunk exceeds maxLen.
			for i, chunk := range chunks {
				if len(chunk) > tt.maxLen {
					t.Errorf("chunk %d exceeds maxLen: %d > %d", i, len(chunk), tt.maxLen)
				}
			}
		})
	}
}

// Ensure TelegramChannel implements channel.Channel.
var _ channel.Channel = (*TelegramChannel)(nil)
