package dingtalk

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/alaninnovates/maia/internal/channel"
)

func TestDingTalkName(t *testing.T) {
	d := New(Config{})
	if d.Name() != "dingtalk" {
		t.Errorf("Name() = %q, want dingtalk", d.Name())
	}
}

func TestDingTalkHandleWebhook(t *testing.T) {
	d := New(Config{})

	body, _ := json.Marshal(map[string]any{
		"msgtype":        "text",
		"msgId":          "msg-123",
		"conversationId": "conv-456",
		"senderStaffId":  "staff-789",
		"senderNick":     "Alice",
		"text": map[string]string{
			"content": "Hello from DingTalk!",
		},
	})

	msg, err := d.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg == nil {
		t.Fatal("expected message, got nil")
	}
	if msg.Text != "Hello from DingTalk!" {
		t.Errorf("Text = %q", msg.Text)
	}
	if msg.ChannelType != "dingtalk" {
		t.Errorf("ChannelType = %q", msg.ChannelType)
	}
	if msg.ChannelID != "conv-456" {
		t.Errorf("ChannelID = %q", msg.ChannelID)
	}
	if msg.UserID != "staff-789" {
		t.Errorf("UserID = %q", msg.UserID)
	}
	if msg.MessageID != "msg-123" {
		t.Errorf("MessageID = %q", msg.MessageID)
	}
}

func TestDingTalkHandleWebhookEmptyContent(t *testing.T) {
	d := New(Config{})

	body, _ := json.Marshal(map[string]any{
		"msgtype": "text",
		"text": map[string]string{
			"content": "   ",
		},
	})

	msg, err := d.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg != nil {
		t.Errorf("expected nil for empty content, got %+v", msg)
	}
}

func TestDingTalkHandleWebhookMention(t *testing.T) {
	d := New(Config{})

	body, _ := json.Marshal(map[string]any{
		"msgtype":        "text",
		"conversationId": "conv-1",
		"senderStaffId":  "staff-1",
		"senderNick":     "Alice",
		"msgId":          "msg-1",
		"text": map[string]string{
			"content": "@bot user message",
		},
	})

	msg, err := d.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg == nil {
		t.Fatal("expected message, got nil")
	}
	if msg.Text != "user message" {
		t.Errorf("Text = %q, want 'user message' (mention stripped)", msg.Text)
	}
}

func TestDingTalkSendMessageNoWebhook(t *testing.T) {
	d := New(Config{})
	err := d.SendMessage(context.Background(), "conv-1", "Hello")
	if err == nil {
		t.Error("expected error when webhook_url is empty")
	}
}

func TestDingTalkEditMessageNotSupported(t *testing.T) {
	d := New(Config{})
	err := d.EditMessage(context.Background(), "conv-1", "msg-1", "Updated")
	if err != channel.EditNotSupported {
		t.Errorf("expected EditNotSupported, got %v", err)
	}
}

func TestDingTalkComputeSign(t *testing.T) {
	// Just verify sign generation doesn't panic and produces a non-empty result.
	sign := computeSign(1234567890000, "test-secret")
	if sign == "" {
		t.Error("sign should not be empty")
	}
}

func TestDingTalkStripMention(t *testing.T) {
	tests := []struct {
		input  string
		want   string
	}{
		{"@bot hello world", "hello world"},
		{"hello world", "hello world"},
		{"@user1 @user2 hello", "hello"},
		{"", ""},
	}
	for _, tt := range tests {
		got := stripMention(tt.input)
		if got != tt.want {
			t.Errorf("stripMention(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

// Ensure DingTalkChannel implements channel.Channel.
var _ channel.Channel = (*DingTalkChannel)(nil)
