package feishu

import (
	"context"
	"testing"

	"github.com/alaninnovates/maia/internal/channel"
)

func TestChannelName(t *testing.T) {
	ch := New(Config{AppID: "test", AppSecret: "test"})
	if ch.Name() != "feishu" {
		t.Errorf("Name() = %q, want feishu", ch.Name())
	}
}

func TestHandleWebhookURLVerification(t *testing.T) {
	ch := New(Config{VerificationToken: "test-token"})
	body := []byte(`{
		"type": "url_verification",
		"token": "test-token",
		"challenge": "challenge-string-123"
	}`)

	msg, err := ch.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg.Text != "challenge-string-123" {
		t.Errorf("challenge = %q, want challenge-string-123", msg.Text)
	}
}

func TestHandleWebhookInvalidToken(t *testing.T) {
	ch := New(Config{VerificationToken: "correct-token"})
	body := []byte(`{
		"type": "event_callback",
		"token": "wrong-token",
		"event": {}
	}`)

	_, err := ch.HandleWebhook(context.Background(), body)
	if err == nil {
		t.Error("expected error for wrong token")
	}
}

func TestHandleWebhookMessageEvent(t *testing.T) {
	ch := New(Config{VerificationToken: "test-token"})
	body := []byte(`{
		"type": "event_callback",
		"token": "test-token",
		"event": {
			"message": {
				"message_id": "msg-123",
				"chat_id": "chat-456",
				"chat_type": "group",
				"msg_type": "text",
				"content": "{\"text\":\"Hello from Feishu!\"}"
			},
			"sender": {
				"sender_id": {
					"user_id": "user-789",
					"name": "Alice"
				}
			}
		}
	}`)

	msg, err := ch.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg.ChannelType != "feishu" {
		t.Errorf("ChannelType = %q, want feishu", msg.ChannelType)
	}
	if msg.ChannelID != "chat-456" {
		t.Errorf("ChannelID = %q, want chat-456", msg.ChannelID)
	}
	if msg.Text != "Hello from Feishu!" {
		t.Errorf("Text = %q, want 'Hello from Feishu!'", msg.Text)
	}
	if msg.MessageID != "msg-123" {
		t.Errorf("MessageID = %q, want msg-123", msg.MessageID)
	}
}

func TestHandleWebhookInvalidJSON(t *testing.T) {
	ch := New(Config{})
	_, err := ch.HandleWebhook(context.Background(), []byte(`not json`))
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestExtractText(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{`{"text":"Hello"}`, "Hello"},
		{`{"text":"  spaced  "}`, "spaced"},
		{`not json`, "not json"},
	}
	for _, tc := range tests {
		got := extractText(tc.input)
		if got != tc.want {
			t.Errorf("extractText(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestRegistryIntegration(t *testing.T) {
	reg := channel.NewRegistry()
	ch := New(Config{AppID: "test", AppSecret: "test"})
	reg.Register(ch)

	got, ok := reg.Get("feishu")
	if !ok {
		t.Fatal("feishu channel should be registered")
	}
	if got.Name() != "feishu" {
		t.Errorf("Name() = %q, want feishu", got.Name())
	}

	names := reg.List()
	if len(names) != 1 || names[0] != "feishu" {
		t.Errorf("List() = %v, want [feishu]", names)
	}
}
