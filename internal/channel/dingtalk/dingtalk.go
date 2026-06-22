// Package dingtalk implements a DingTalk (钉钉) channel integration using the
// DingTalk Robot Webhook API.
//
// DingTalk robots can send messages via webhook URLs configured in the DingTalk
// developer console.  Incoming messages are received through the DingTalk
// callback interface.
//
// Configuration (in config.yaml under channels.dingtalk):
//
//	webhook_url: ...       # DingTalk Robot Webhook URL
//	secret: ...            # DingTalk Robot Secret (for sign verification)
//	keyword: ...           # Optional: keyword filter for security
package dingtalk

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/alaninnovates/maia/internal/channel"
)

// Config holds DingTalk channel configuration.
type Config struct {
	WebhookURL string `yaml:"webhook_url"`
	Secret     string `yaml:"secret"`
	Keyword    string `yaml:"keyword"`
}

// DingTalkChannel implements the channel.Channel interface for DingTalk.
type DingTalkChannel struct {
	cfg    Config
	client *http.Client
}

// New creates a new DingTalk channel.
func New(cfg Config) *DingTalkChannel {
	return &DingTalkChannel{
		cfg:    cfg,
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

// Name implements channel.Channel.
func (d *DingTalkChannel) Name() string { return "dingtalk" }

// HandleWebhook processes a DingTalk callback event.
// DingTalk sends robot outgoing messages as JSON callbacks.
func (d *DingTalkChannel) HandleWebhook(ctx context.Context, body []byte) (*channel.Message, error) {
	var payload struct {
		Msgtype    string `json:"msgtype"`
		MsgID      string `json:"msgId"`
		CreateAt   string `json:"createAt"`
		ConversationID string `json:"conversationId"`
		SenderStaffID  string `json:"senderStaffId"`
		SenderNick     string `json:"senderNick"`
		ChatbotUserID  string `json:"chatbotUserId"`
		Text       struct {
			Content string `json:"content"`
		} `json:"text"`
		// DingTalk also supports rich messages.
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("dingtalk: parse payload: %w", err)
	}

	text := strings.TrimSpace(payload.Text.Content)
	if text == "" {
		return nil, nil
	}

	// Strip the @bot mention prefix if present.
	text = stripMention(text)

	return &channel.Message{
		ChannelType: "dingtalk",
		ChannelID:   payload.ConversationID,
		UserID:      payload.SenderStaffID,
		UserName:    payload.SenderNick,
		Text:        text,
		MessageID:   payload.MsgID,
	}, nil
}

// SendMessage sends a text message via the DingTalk Robot Webhook.
func (d *DingTalkChannel) SendMessage(ctx context.Context, channelID, text string) error {
	if d.cfg.WebhookURL == "" {
		return fmt.Errorf("dingtalk: webhook_url not configured")
	}

	// Build the webhook URL with sign if secret is configured.
	webhookURL := d.cfg.WebhookURL
	if d.cfg.Secret != "" {
		ts := time.Now().UnixMilli()
		sign := computeSign(ts, d.cfg.Secret)
		// Append sign parameters.
		u, err := url.Parse(webhookURL)
		if err == nil {
			q := u.Query()
			q.Set("timestamp", fmt.Sprintf("%d", ts))
			q.Set("sign", sign)
			u.RawQuery = q.Encode()
			webhookURL = u.String()
		}
	}

	payload := map[string]any{
		"msgtype": "text",
		"text": map[string]string{
			"content": text,
		},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("dingtalk: marshal message: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("dingtalk: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := d.client.Do(req)
	if err != nil {
		return fmt.Errorf("dingtalk: send message: %w", err)
	}
	defer resp.Body.Close()

	var result struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		io.Copy(io.Discard, resp.Body)
		return fmt.Errorf("dingtalk: decode response: %w", err)
	}
	if result.ErrCode != 0 {
		return fmt.Errorf("dingtalk: API error (%d): %s", result.ErrCode, result.ErrMsg)
	}

	return nil
}

// EditMessage is not supported by DingTalk — webhook messages cannot be edited.
func (d *DingTalkChannel) EditMessage(ctx context.Context, channelID, messageID, text string) error {
	return channel.EditNotSupported
}

// computeSign generates the DingTalk webhook sign.
// Sign = base64(hmac_sha256(timestamp + "\n" + secret, ""))
func computeSign(timestamp int64, secret string) string {
	stringToSign := fmt.Sprintf("%d\n%s", timestamp, secret)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(stringToSign))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// stripMention removes @bot mentions from the beginning of text.
func stripMention(text string) string {
	// DingTalk mentions look like: @用户ID content
	// We strip any leading @ mentions.
	for strings.HasPrefix(text, "@") {
		// Find the end of the mention (space or end of string).
		if idx := strings.IndexByte(text, ' '); idx >= 0 {
			text = strings.TrimSpace(text[idx+1:])
		} else {
			break
		}
	}
	return strings.TrimSpace(text)
}
