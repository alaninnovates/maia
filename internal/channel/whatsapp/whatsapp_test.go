package whatsapp

import (
	"testing"
)

// ---------------------------------------------------------------------------
// Config defaults
// ---------------------------------------------------------------------------

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.SessionDir != ".maia/whatsapp" {
		t.Errorf("DefaultConfig.SessionDir = %q, want .maia/whatsapp", cfg.SessionDir)
	}
	if cfg.DMPolicy != "allowlist" {
		t.Errorf("DefaultConfig.DMPolicy = %q, want allowlist", cfg.DMPolicy)
	}
}

// ---------------------------------------------------------------------------
// New() constructor
// ---------------------------------------------------------------------------

func TestNewDefaultsApplied(t *testing.T) {
	cfg := Config{Enabled: true}
	ch := New(cfg)

	if ch.Name() != "whatsapp" {
		t.Errorf("Name() = %q, want whatsapp", ch.Name())
	}
	if ch.cfg.SessionDir != ".maia/whatsapp" {
		t.Errorf("SessionDir = %q, want .maia/whatsapp", ch.cfg.SessionDir)
	}
	if ch.cfg.DMPolicy != "allowlist" {
		t.Errorf("DMPolicy = %q, want allowlist", ch.cfg.DMPolicy)
	}
}

func TestNewAllowFromSet(t *testing.T) {
	cfg := Config{
		Enabled:   true,
		AllowFrom: []string{"+15551234567", "+15559876543"},
	}
	ch := New(cfg)

	if !ch.allowSet["+15551234567"] {
		t.Error("allowFrom should contain +15551234567")
	}
	if !ch.allowSet["+15559876543"] {
		t.Error("allowFrom should contain +15559876543")
	}
	if ch.allowSet["+15550000000"] {
		t.Error("allowFrom should not contain +15550000000")
	}
}

func TestNewAllowFromNormalization(t *testing.T) {
	cfg := Config{
		Enabled:   true,
		AllowFrom: []string{" +15551234567 ", "+15559876543"},
	}
	ch := New(cfg)

	if !ch.allowSet["+15551234567"] {
		t.Error("allowFrom should contain +15551234567 after trim")
	}
}

func TestNewEmptyAllowFrom(t *testing.T) {
	cfg := Config{Enabled: true}
	ch := New(cfg)

	if len(ch.allowSet) != 0 {
		t.Errorf("allowSet should be empty, got %d entries", len(ch.allowSet))
	}
}

// ---------------------------------------------------------------------------
// HandleWebhook (always returns nil for WhatsApp)
// ---------------------------------------------------------------------------

func TestHandleWebhook(t *testing.T) {
	ch := New(Config{Enabled: true})
	msg, err := ch.HandleWebhook(nil, []byte(`{}`))
	if err != nil {
		t.Errorf("HandleWebhook returned error: %v", err)
	}
	if msg != nil {
		t.Errorf("HandleWebhook returned message, want nil")
	}
}

// ---------------------------------------------------------------------------
// parseJID
// ---------------------------------------------------------------------------

func TestParseJID_FullJID(t *testing.T) {
	jid, err := parseJID("15551234567@s.whatsapp.net")
	if err != nil {
		t.Fatalf("parseJID error: %v", err)
	}
	if jid.User != "15551234567" {
		t.Errorf("User = %q, want 15551234567", jid.User)
	}
	if jid.Server != "s.whatsapp.net" {
		t.Errorf("Server = %q, want s.whatsapp.net", jid.Server)
	}
}

func TestParseJID_GroupJID(t *testing.T) {
	jid, err := parseJID("120363424282127706@g.us")
	if err != nil {
		t.Fatalf("parseJID error: %v", err)
	}
	if jid.User != "120363424282127706" {
		t.Errorf("User = %q, want 120363424282127706", jid.User)
	}
	if jid.Server != "g.us" {
		t.Errorf("Server = %q, want g.us", jid.Server)
	}
}

func TestParseJID_PhoneNumber(t *testing.T) {
	jid, err := parseJID("+15551234567")
	if err != nil {
		t.Fatalf("parseJID error: %v", err)
	}
	if jid.User != "15551234567" {
		t.Errorf("User = %q, want 15551234567", jid.User)
	}
	if jid.Server != "s.whatsapp.net" {
		t.Errorf("Server = %q, want s.whatsapp.net", jid.Server)
	}
}

func TestParseJID_RawNumber(t *testing.T) {
	jid, err := parseJID("15551234567")
	if err != nil {
		t.Fatalf("parseJID error: %v", err)
	}
	if jid.User != "15551234567" {
		t.Errorf("User = %q, want 15551234567", jid.User)
	}
}

func TestParseJID_Empty(t *testing.T) {
	_, err := parseJID("")
	if err == nil {
		t.Error("parseJID('') should return error")
	}
}

func TestParseJID_PlusOnly(t *testing.T) {
	_, err := parseJID("+")
	if err == nil {
		t.Error("parseJID('+') should return error")
	}
}

// ---------------------------------------------------------------------------
// splitMessage
// ---------------------------------------------------------------------------

func TestSplitMessage_Short(t *testing.T) {
	chunks := splitMessage("hello", 10)
	if len(chunks) != 1 {
		t.Fatalf("len(chunks) = %d, want 1", len(chunks))
	}
	if chunks[0] != "hello" {
		t.Errorf("chunks[0] = %q, want hello", chunks[0])
	}
}

func TestSplitMessage_ExactLimit(t *testing.T) {
	text := "abcdefghij" // exactly 10 chars
	chunks := splitMessage(text, 10)
	if len(chunks) != 1 {
		t.Fatalf("len(chunks) = %d, want 1", len(chunks))
	}
}

func TestSplitMessage_OverLimit(t *testing.T) {
	text := "abcdefghijk" // 11 chars, limit 10
	chunks := splitMessage(text, 10)
	if len(chunks) != 2 {
		t.Fatalf("len(chunks) = %d, want 2", len(chunks))
	}
	if chunks[0] != "abcdefghij" {
		t.Errorf("chunks[0] = %q", chunks[0])
	}
	if chunks[1] != "k" {
		t.Errorf("chunks[1] = %q", chunks[1])
	}
}

func TestSplitMessage_PreferNewline(t *testing.T) {
	// Text where the newline is at position 6, and maxLen is 10.
	// Since 6 > 10/2 = 5, splitMessage should prefer the newline.
	text := "hello!\nworld12345" // 17 chars, \n at index 7
	chunks := splitMessage(text, 10)
	if len(chunks) != 2 {
		t.Fatalf("len(chunks) = %d, want 2", len(chunks))
	}
	if chunks[0] != "hello!\n" {
		t.Errorf("chunks[0] = %q, want 'hello!\\n'", chunks[0])
	}
	if chunks[1] != "world12345" {
		t.Errorf("chunks[1] = %q", chunks[1])
	}
}

func TestSplitMessage_MultipleChunks(t *testing.T) {
	text := "line1\nline2\nline3\nline4"
	chunks := splitMessage(text, 8)
	if len(chunks) < 2 {
		t.Fatalf("len(chunks) = %d, want >= 2", len(chunks))
	}
	// Verify the concatenation equals the original.
	joined := ""
	for _, c := range chunks {
		joined += c
	}
	if joined != text {
		t.Errorf("joined chunks = %q, want %q", joined, text)
	}
}

// ---------------------------------------------------------------------------
// FormatJIDForHumans
// ---------------------------------------------------------------------------

func TestFormatJIDForHumans_DM(t *testing.T) {
	result := FormatJIDForHumans("15551234567@s.whatsapp.net")
	if result != "+15551234567" {
		t.Errorf("FormatJIDForHumans(DM) = %q, want +15551234567", result)
	}
}

func TestFormatJIDForHumans_Group(t *testing.T) {
	result := FormatJIDForHumans("120363424282127706@g.us")
	if result != "group:120363424282127706" {
		t.Errorf("FormatJIDForHumans(group) = %q, want group:120363424282127706", result)
	}
}

func TestFormatJIDForHumans_Other(t *testing.T) {
	result := FormatJIDForHumans("something@other.net")
	if result != "something@other.net" {
		t.Errorf("FormatJIDForHumans(other) = %q, want something@other.net", result)
	}
}

// ---------------------------------------------------------------------------
// phoneFromJID
// ---------------------------------------------------------------------------

func TestPhoneFromJID(t *testing.T) {
	result := phoneFromJID("15551234567@s.whatsapp.net")
	if result != "+15551234567" {
		t.Errorf("phoneFromJID = %q, want +15551234567", result)
	}
}

func TestPhoneFromJID_NoAt(t *testing.T) {
	result := phoneFromJID("15551234567")
	if result != "15551234567" {
		t.Errorf("phoneFromJID = %q, want 15551234567", result)
	}
}

// ---------------------------------------------------------------------------
// QR code API
// ---------------------------------------------------------------------------

func TestQRCode_InitiallyEmpty(t *testing.T) {
	ch := New(Config{Enabled: true})
	code, when := ch.QRCode()
	if code != "" {
		t.Errorf("QRCode() = %q, want empty", code)
	}
	if !when.IsZero() {
		t.Errorf("QRCode time should be zero, got %v", when)
	}
}

// ---------------------------------------------------------------------------
// IsConnected
// ---------------------------------------------------------------------------

func TestIsConnected_InitiallyFalse(t *testing.T) {
	ch := New(Config{Enabled: true})
	if ch.IsConnected() {
		t.Error("IsConnected() should be false before Start()")
	}
}

// ---------------------------------------------------------------------------
// EditMessage fallback
// ---------------------------------------------------------------------------

func TestEditMessage_SendNewMessage(t *testing.T) {
	// EditMessage on WhatsApp sends a new message with "(edited)" prefix
	// since WhatsApp doesn't support bot-side message editing.
	// We can't test the actual send without a real connection,
	// but we can verify the client-not-connected error path.
	ch := New(Config{Enabled: true})
	err := ch.EditMessage(nil, "15551234567@s.whatsapp.net", "msg123", "updated text")
	if err == nil {
		t.Error("EditMessage should return error when client not connected")
	}
	if err.Error() != "whatsapp: client not connected" {
		t.Errorf("EditMessage error = %q, want client not connected", err.Error())
	}
}

// ---------------------------------------------------------------------------
// SendMessage without connection
// ---------------------------------------------------------------------------

func TestSendMessage_NotConnected(t *testing.T) {
	ch := New(Config{Enabled: true})
	err := ch.SendMessage(nil, "15551234567@s.whatsapp.net", "hello")
	if err == nil {
		t.Error("SendMessage should return error when client not connected")
	}
	if err.Error() != "whatsapp: client not connected" {
		t.Errorf("SendMessage error = %q, want client not connected", err.Error())
	}
}

// ---------------------------------------------------------------------------
// DM policy
// ---------------------------------------------------------------------------

func TestDMPolicyDisabled(t *testing.T) {
	cfg := Config{
		Enabled:  true,
		DMPolicy: "disabled",
	}
	ch := New(cfg)
	if ch.cfg.DMPolicy != "disabled" {
		t.Errorf("DMPolicy = %q, want disabled", ch.cfg.DMPolicy)
	}
}

func TestDMPolicyOpen(t *testing.T) {
	cfg := Config{
		Enabled:  true,
		DMPolicy: "open",
	}
	ch := New(cfg)
	if ch.cfg.DMPolicy != "open" {
		t.Errorf("DMPolicy = %q, want open", ch.cfg.DMPolicy)
	}
}
