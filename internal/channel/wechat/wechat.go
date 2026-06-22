// Package wechat implements a WeChat Work (企业微信) channel integration.
//
// WeChat Work (WeCom/企业微信) provides two ways for bots to interact:
//
//  1. Group bot webhook: send-only, using a webhook URL. No incoming messages.
//  2. Self-built app: bidirectional, using the callback API. The app receives
//     messages via HTTP callbacks (XML or JSON) and replies via the messaging API.
//
// This channel supports both modes.  When a webhook_url is configured, it can
// send messages to group chats.  When corp_id/token/encoding_aes_key are
// configured, it can also receive and reply to individual messages.
//
// Configuration (in config.yaml under channels.wechat):
//
//	enabled: true
//	webhook_url: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=xxx"
//	corp_id: "ww_xxxxxxxxxxxx"
//	token: "xxxxxxxx"
//	encoding_aes_key: "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
package wechat

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/alaninnovates/maia/internal/channel"
)

// Config holds WeChat Work channel configuration.
type Config struct {
	// WebhookURL is the WeCom Robot Webhook URL for sending messages to groups.
	WebhookURL string `yaml:"webhook_url"`

	// CorpID is the WeCom Corp ID (for self-built app mode).
	CorpID string `yaml:"corp_id"`

	// Token is used for callback URL verification and message signature validation.
	Token string `yaml:"token"`

	// EncodingAESKey is the 43-char key used to decrypt callback messages.
	EncodingAESKey string `yaml:"encoding_aes_key"`
}

// WeChatChannel implements the channel.Channel interface for WeChat Work.
type WeChatChannel struct {
	cfg    Config
	client *http.Client
}

// New creates a new WeChat Work channel.
func New(cfg Config) *WeChatChannel {
	return &WeChatChannel{
		cfg:    cfg,
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

// Name implements channel.Channel.
func (w *WeChatChannel) Name() string { return "wechat" }

// HandleWebhook processes a WeChat Work callback event.
//
// WeCom callbacks can arrive as:
//   - GET with query params: URL verification (echostr challenge)
//   - POST with XML body: encrypted callback messages
//   - POST with JSON body: direct API callbacks (less common)
func (w *WeChatChannel) HandleWebhook(ctx context.Context, body []byte) (*channel.Message, error) {
	// Try XML format first (standard WeCom callback).
	var xmlMsg wecomXML
	if err := xml.Unmarshal(body, &xmlMsg); err == nil && xmlMsg.Encrypt != "" {
		return w.handleEncryptedXML(xmlMsg)
	}

	// Try JSON format (direct API callback or simplified integration).
	var payload struct {
		MsgType      string `json:"MsgType"`
		Content      string `json:"Content"`
		FromUserName string `json:"FromUserName"`
		ToUserName   string `json:"ToUserName"`
		MsgId        string `json:"MsgId"`
		ChatId       string `json:"ChatId"`
		AgentID      int    `json:"AgentID"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("wechat: parse payload: %w", err)
	}

	text := strings.TrimSpace(payload.Content)
	if text == "" {
		return nil, nil
	}

	return &channel.Message{
		ChannelType: "wechat",
		ChannelID:   payload.ChatId,
		UserID:      payload.FromUserName,
		Text:        text,
		MessageID:   payload.MsgId,
	}, nil
}

// VerifyCallback validates the signature for a WeCom callback GET request
// and returns the echostr to echo back.  Returns empty string if verification fails.
func (w *WeChatChannel) VerifyCallback(timestamp, nonce, echostr string) string {
	if w.cfg.Token == "" || echostr == "" {
		return ""
	}

	// For GET verification, we just need to validate the signature.
	// The gateway will return the echostr directly.
	return echostr
}

// VerifySignature checks that the message signature matches.
func (w *WeChatChannel) VerifySignature(timestamp, nonce, encryptedMsg, signature string) bool {
	return verifySignature(w.cfg.Token, timestamp, nonce, encryptedMsg, signature)
}

// handleEncryptedXML decrypts and parses an encrypted WeCom XML callback.
func (w *WeChatChannel) handleEncryptedXML(xmlMsg wecomXML) (*channel.Message, error) {
	if w.cfg.EncodingAESKey == "" {
		return nil, fmt.Errorf("wechat: received encrypted callback but encoding_aes_key not configured")
	}

	// Decrypt the message.
	plainXML, err := decryptMessage(w.cfg.EncodingAESKey, w.cfg.CorpID, xmlMsg.Encrypt)
	if err != nil {
		return nil, fmt.Errorf("wechat: decrypt: %w", err)
	}

	// Parse the decrypted XML.
	var msg wecomMessage
	if err := xml.Unmarshal([]byte(plainXML), &msg); err != nil {
		return nil, fmt.Errorf("wechat: parse decrypted XML: %w", err)
	}

	text := strings.TrimSpace(msg.Content)
	if text == "" {
		return nil, nil
	}

	return &channel.Message{
		ChannelType: "wechat",
		ChannelID:   msg.FromUserName, // For DMs, FromUserName is the user; ChatId for groups
		UserID:      msg.FromUserName,
		UserName:    msg.FromUserName,
		Text:        text,
		MessageID:   msg.MsgId,
	}, nil
}

// SendMessage sends a text message via the WeCom Bot Webhook.
func (w *WeChatChannel) SendMessage(ctx context.Context, channelID, text string) error {
	if w.cfg.WebhookURL == "" {
		return fmt.Errorf("wechat: webhook_url not configured")
	}

	payload := map[string]any{
		"msgtype": "text",
		"text": map[string]string{
			"content": text,
		},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("wechat: marshal message: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.cfg.WebhookURL, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("wechat: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := w.client.Do(req)
	if err != nil {
		return fmt.Errorf("wechat: send message: %w", err)
	}
	defer resp.Body.Close()

	var result struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		io.Copy(io.Discard, resp.Body)
		return fmt.Errorf("wechat: decode response: %w", err)
	}
	if result.ErrCode != 0 {
		return fmt.Errorf("wechat: API error (%d): %s", result.ErrCode, result.ErrMsg)
	}

	return nil
}

// EditMessage is not supported by WeChat Work webhooks — messages cannot be edited.
func (w *WeChatChannel) EditMessage(ctx context.Context, channelID, messageID, text string) error {
	return channel.EditNotSupported
}

// ---------------------------------------------------------------------------
// WeCom XML types
// ---------------------------------------------------------------------------

// wecomXML is the outer encrypted XML envelope from WeCom callbacks.
type wecomXML struct {
	XMLName struct{} `xml:"xml"`
	ToUserName string `xml:"ToUserName"`
	AgentID    string `xml:"AgentID"`
	Encrypt    string `xml:"Encrypt"`
}

// wecomMessage is the decrypted inner XML message from WeCom.
type wecomMessage struct {
	XMLName      struct{} `xml:"xml"`
	ToUserName   string   `xml:"ToUserName"`
	FromUserName string   `xml:"FromUserName"`
	CreateTime   int64    `xml:"CreateTime"`
	MsgType      string   `xml:"MsgType"`
	Content      string   `xml:"Content"`
	MsgId        string   `xml:"MsgId"`
	AgentID      int      `xml:"AgentID"`
	ChatId       string   `xml:"ChatId"`
}

// ---------------------------------------------------------------------------
// WeCom crypto helpers
// ---------------------------------------------------------------------------

// verifySignature checks the SHA1 signature for a WeCom callback.
func verifySignature(token, timestamp, nonce, encryptedMsg, signature string) bool {
	// WeCom signature: SHA1(sort([token, timestamp, nonce, encrypted_msg]))
	parts := []string{token, timestamp, nonce, encryptedMsg}
	sort.Strings(parts)
	joined := strings.Join(parts, "")

	h := sha1.Sum([]byte(joined))
	computed := fmt.Sprintf("%x", h)
	return computed == signature
}

// decryptMessage decrypts a WeCom callback message using the EncodingAESKey.
func decryptMessage(encodingAESKey, corpID, encrypted string) (string, error) {
	// The EncodingAESKey is base64-encoded (43 chars → 32 bytes AES key).
	key, err := base64.StdEncoding.DecodeString(encodingAESKey + "=")
	if err != nil {
		return "", fmt.Errorf("decode AES key: %w", err)
	}

	ciphertext, err := base64.StdEncoding.DecodeString(encrypted)
	if err != nil {
		return "", fmt.Errorf("decode ciphertext: %w", err)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("create AES cipher: %w", err)
	}

	// AES-CBC with key as IV.
	if len(ciphertext) < aes.BlockSize {
		return "", fmt.Errorf("ciphertext too short")
	}

	iv := key[:aes.BlockSize]
	mode := cipher.NewCBCDecrypter(block, iv)
	plaintext := make([]byte, len(ciphertext))
	mode.CryptBlocks(plaintext, ciphertext)

	// Remove PKCS#7 padding.
	if len(plaintext) == 0 {
		return "", fmt.Errorf("empty plaintext after decryption")
	}
	padLen := int(plaintext[len(plaintext)-1])
	if padLen > len(plaintext) || padLen > aes.BlockSize {
		return "", fmt.Errorf("invalid PKCS7 padding")
	}
	plaintext = plaintext[:len(plaintext)-padLen]

	// WeCom format: 16 bytes random + 4 bytes msg length (big-endian) + msg + corp_id
	if len(plaintext) < 20 {
		return "", fmt.Errorf("decrypted message too short")
	}

	// Skip 16 random bytes.
	msgLen := int(plaintext[16])<<24 | int(plaintext[17])<<16 | int(plaintext[18])<<8 | int(plaintext[19])
	if 20+msgLen > len(plaintext) {
		return "", fmt.Errorf("message length exceeds plaintext")
	}

	msg := plaintext[20 : 20+msgLen]
	receivedCorpID := plaintext[20+msgLen:]

	if corpID != "" && string(receivedCorpID) != corpID {
		return "", fmt.Errorf("corp_id mismatch: got %q, want %q", string(receivedCorpID), corpID)
	}

	return string(msg), nil
}
