package wechat

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/alaninnovates/maia/internal/channel"
)

// computeSignature computes the WeCom SHA1 signature for testing.
func computeSignature(token, timestamp, nonce, encryptedMsg string) string {
	parts := []string{token, timestamp, nonce, encryptedMsg}
	sort.Strings(parts)
	joined := strings.Join(parts, "")
	h := sha1.Sum([]byte(joined))
	return fmt.Sprintf("%x", h)
}

func TestWeChatName(t *testing.T) {
	w := New(Config{})
	if w.Name() != "wechat" {
		t.Errorf("Name() = %q, want wechat", w.Name())
	}
}

func TestWeChatHandleWebhookJSON(t *testing.T) {
	w := New(Config{})

	body, _ := json.Marshal(map[string]any{
		"MsgType":     "text",
		"Content":     "Hello from WeChat!",
		"FromUserName": "user-1",
		"ToUserName":   "bot",
		"MsgId":       "msg-123",
		"ChatId":      "chat-456",
	})

	msg, err := w.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg == nil {
		t.Fatal("expected message, got nil")
	}
	if msg.Text != "Hello from WeChat!" {
		t.Errorf("Text = %q", msg.Text)
	}
	if msg.ChannelType != "wechat" {
		t.Errorf("ChannelType = %q", msg.ChannelType)
	}
	if msg.ChannelID != "chat-456" {
		t.Errorf("ChannelID = %q", msg.ChannelID)
	}
	if msg.UserID != "user-1" {
		t.Errorf("UserID = %q", msg.UserID)
	}
	if msg.MessageID != "msg-123" {
		t.Errorf("MessageID = %q", msg.MessageID)
	}
}

func TestWeChatHandleWebhookEmptyContent(t *testing.T) {
	w := New(Config{})

	body, _ := json.Marshal(map[string]any{
		"MsgType": "text",
		"Content": "   ",
	})

	msg, err := w.HandleWebhook(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleWebhook: %v", err)
	}
	if msg != nil {
		t.Errorf("expected nil for empty content, got %+v", msg)
	}
}

func TestWeChatSendMessageNoWebhook(t *testing.T) {
	w := New(Config{})
	err := w.SendMessage(context.Background(), "chat-1", "Hello")
	if err == nil {
		t.Error("expected error when webhook_url is empty")
	}
}

func TestWeChatEditMessageNotSupported(t *testing.T) {
	w := New(Config{})
	err := w.EditMessage(context.Background(), "chat-1", "msg-1", "Updated")
	if err != channel.EditNotSupported {
		t.Errorf("expected EditNotSupported, got %v", err)
	}
}

func TestWeChatHandleWebhookXMLEncryptedNoKey(t *testing.T) {
	// When receiving encrypted XML but no encoding_aes_key configured,
	// should return an error.
	w := New(Config{})

	xmlBody := []byte(`<xml>
<ToUserName><![CDATA[CorpID]]></ToUserName>
<AgentID>1</AgentID>
<Encrypt><![CDATA[some-encrypted-data]]></Encrypt>
</xml>`)

	_, err := w.HandleWebhook(context.Background(), xmlBody)
	if err == nil {
		t.Error("expected error for encrypted XML without encoding_aes_key")
	}
	if err != nil && err.Error() == "" {
		t.Error("error should have a message")
	}
}

func TestVerifySignature(t *testing.T) {
	// Test with known values — WeCom signature is SHA1(sort([token, timestamp, nonce, encrypted_msg])).
	token := "test_token"
	timestamp := "1234567890"
	nonce := "abc123"
	encrypted := "encrypted_msg_here"

	// Compute expected signature.
	result := verifySignature(token, timestamp, nonce, encrypted, "")
	// Without matching signature, should return false.
	if result {
		t.Error("expected false for non-matching signature")
	}

	// Compute the actual signature and verify it matches.
	sig := computeSignature(token, timestamp, nonce, encrypted)
	if !verifySignature(token, timestamp, nonce, encrypted, sig) {
		t.Error("expected true for matching signature")
	}
}

func TestDecryptMessageInvalidKey(t *testing.T) {
	_, err := decryptMessage("invalid_key", "corp_id", "encrypted")
	if err == nil {
		t.Error("expected error for invalid AES key")
	}
}

// Ensure WeChatChannel implements channel.Channel.
var _ channel.Channel = (*WeChatChannel)(nil)
