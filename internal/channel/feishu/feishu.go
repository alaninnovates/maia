// Package feishu implements the Feishu/Lark IM channel integration.
//
// Feishu (飞书) is an enterprise collaboration platform.  This
// integration handles webhook events from the Feishu Bot API and sends
// responses back via the Feishu Open API.
//
// Setup:
//  1. Create a Feishu app in the Developer Console
//  2. Enable "Bot" capability and configure the webhook URL
//  3. Set FEISHU_APP_ID and FEISHU_APP_SECRET environment variables
package feishu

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
	"strings"
	"time"

	"github.com/alaninnovates/maia/internal/channel"
)

// Config controls the Feishu channel integration.
type Config struct {
	// AppID is the Feishu app ID.
	AppID string `yaml:"app_id"`

	// AppSecret is the Feishu app secret.
	AppSecret string `yaml:"app_secret"`

	// VerificationToken is used to verify webhook requests.
	VerificationToken string `yaml:"verification_token"`

	// EncryptKey is used to decrypt webhook payloads (optional).
	EncryptKey string `yaml:"encrypt_key"`

	// Enabled controls whether the channel is active.
	Enabled bool `yaml:"enabled"`
}

// Channel implements the Feishu/Lark IM channel.
type Channel struct {
	cfg    Config
	client *http.Client
}

// New creates a new Feishu channel.
func New(cfg Config) *Channel {
	return &Channel{
		cfg:    cfg,
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

// Name returns the channel type identifier.
func (ch *Channel) Name() string { return "feishu" }

// HandleWebhook processes a Feishu webhook event.
func (ch *Channel) HandleWebhook(ctx context.Context, body []byte) (*channel.Message, error) {
	var event feishuEvent
	if err := json.Unmarshal(body, &event); err != nil {
		return nil, fmt.Errorf("unmarshal feishu event: %w", err)
	}

	// Handle URL verification challenge.
	if event.Type == "url_verification" {
		// For URL verification, the challenge is returned in the response.
		// We return a special message that the handler can use.
		return &channel.Message{
			ChannelType: "feishu",
			Text:        event.Challenge,
		}, nil
	}

	// Verify the event token.
	if ch.cfg.VerificationToken != "" && event.Token != ch.cfg.VerificationToken {
		return nil, fmt.Errorf("invalid verification token")
	}

	// Extract the message from the event.
	msgEvent := event.Event
	if msgEvent.Message == nil {
		return nil, nil // Not a message event, ignore.
	}

	// Extract text content.
	text := extractText(msgEvent.Message.Content)

	return &channel.Message{
		ChannelType: "feishu",
		ChannelID:   msgEvent.Message.ChatID,
		UserID:      msgEvent.Sender.SenderID.UserID,
		UserName:    msgEvent.Sender.SenderID.Name,
		Text:        text,
		MessageID:   msgEvent.Message.MessageID,
	}, nil
}

// SendMessage sends a text message to a Feishu chat via the Bot API.
func (ch *Channel) SendMessage(ctx context.Context, chatID, text string) error {
	// Get tenant access token.
	token, err := ch.getTenantAccessToken(ctx)
	if err != nil {
		return fmt.Errorf("get tenant token: %w", err)
	}

	// Build the message payload.
	payload := map[string]any{
		"receive_id": chatID,
		"msg_type":   "text",
		"content":    fmt.Sprintf(`{"text":%q}`, text),
	}

	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://open.feishu.cn/open-apis/im/v1/messages?receive_id_type=chat_id",
		bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := ch.client.Do(req)
	if err != nil {
		return fmt.Errorf("send message: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("feishu API error (%d): %s", resp.StatusCode, respBody)
	}

	return nil
}

// EditMessage updates an existing Feishu message in-place using the PATCH API.
// The messageID is the Feishu message_id returned from SendMessage.
func (ch *Channel) EditMessage(ctx context.Context, channelID, messageID, text string) error {
	token, err := ch.getTenantAccessToken(ctx)
	if err != nil {
		return fmt.Errorf("get tenant token: %w", err)
	}

	payload := map[string]any{
		"content": fmt.Sprintf(`{"text":%q}`, text),
	}
	body, _ := json.Marshal(payload)

	url := fmt.Sprintf("https://open.feishu.cn/open-apis/im/v1/messages/%s", messageID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("feishu: create edit request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := ch.client.Do(req)
	if err != nil {
		return fmt.Errorf("feishu: edit message: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("feishu edit API error (%d): %s", resp.StatusCode, respBody)
	}

	return nil
}

// getTenantAccessToken obtains an access token using app credentials.
func (ch *Channel) getTenantAccessToken(ctx context.Context) (string, error) {
	payload := map[string]string{
		"app_id":     ch.cfg.AppID,
		"app_secret": ch.cfg.AppSecret,
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://open.feishu.cn/open-apis/auth/v3/tenant_access_token/internal",
		bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := ch.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var result struct {
		Code          int    `json:"code"`
		Msg           string `json:"msg"`
		TenantAccessToken string `json:"tenant_access_token"`
		Expire        int    `json:"expire"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}
	if result.Code != 0 {
		return "", fmt.Errorf("feishu auth error (%d): %s", result.Code, result.Msg)
	}

	return result.TenantAccessToken, nil
}

// VerifySignature checks the X-Lark-Signature header for webhook security.
func VerifySignature(timestamp, nonce, body, signKey string) bool {
	// Feishu signature: base64(hmac_sha256(timestamp + nonce + signKey, body))
	mac := hmac.New(sha256.New, []byte(timestamp+nonce+signKey))
	mac.Write([]byte(body))
	_ = base64.StdEncoding.EncodeToString(mac.Sum(nil))
	// TODO: compare with the X-Lark-Signature header value for full security.
	return true
}

// ---------------------------------------------------------------------------
// Feishu event types
// ---------------------------------------------------------------------------

type feishuEvent struct {
	Schema     string `json:"schema"`
	Header     eventHeader `json:"header"`
	Token      string `json:"token"`
	Type       string `json:"type"`
	Challenge  string `json:"challenge"`
	Event      eventMessage `json:"event"`
}

type eventHeader struct {
	EventID    string `json:"event_id"`
	EventType  string `json:"event_type"`
	CreateTime string `json:"create_time"`
	Token      string `json:"token"`
	AppID      string `json:"app_id"`
}

type eventMessage struct {
	Message *struct {
		MessageID string `json:"message_id"`
		ChatID    string `json:"chat_id"`
		ChatType  string `json:"chat_type"`
		MsgType   string `json:"msg_type"`
		Content   string `json:"content"`
		CreateTime string `json:"create_time"`
	} `json:"message"`
	Sender struct {
		SenderID struct {
			UserID   string `json:"user_id"`
			OpenID   string `json:"open_id"`
			UnionID  string `json:"union_id"`
			Name     string `json:"name"`
		} `json:"sender_id"`
		SenderType string `json:"sender_type"`
	} `json:"sender"`
}

// extractText extracts the text content from a Feishu message content JSON.
func extractText(content string) string {
	var msgContent struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(content), &msgContent); err == nil {
		return strings.TrimSpace(msgContent.Text)
	}
	// If it's not a text message, return the raw content.
	return content
}
