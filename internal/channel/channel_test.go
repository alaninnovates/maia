package channel

import (
	"strings"
	"testing"
)

func TestCommandHandlerHelp(t *testing.T) {
	reg := NewRegistry()
	h := NewCommandHandler(reg)

	msg := &Message{Text: "/help", ChannelType: "feishu", ChannelID: "chat-1", UserID: "u1"}
	resp, handled := h.HandleCommand(msg)

	if !handled {
		t.Error("/help should be handled")
	}
	if !strings.Contains(resp, "/help") {
		t.Error("help response should list /help")
	}
	if !strings.Contains(resp, "/new") {
		t.Error("help response should list /new")
	}
	if !strings.Contains(resp, "/status") {
		t.Error("help response should list /status")
	}
}

func TestCommandHandlerNew(t *testing.T) {
	reg := NewRegistry()
	h := NewCommandHandler(reg)

	msg := &Message{Text: "/new", ChannelType: "feishu", ChannelID: "chat-1", UserID: "u1", ThreadID: "thread-42"}
	resp, handled := h.HandleCommand(msg)

	if !handled {
		t.Error("/new should be handled")
	}
	if !strings.Contains(resp, "new conversation") {
		t.Errorf("response should mention new conversation, got: %s", resp)
	}
	if !strings.Contains(resp, "thread-42") {
		t.Errorf("response should mention previous thread, got: %s", resp)
	}

	msg2 := &Message{Text: "/new", ChannelType: "feishu", ChannelID: "chat-2", UserID: "u2"}
	resp2, _ := h.HandleCommand(msg2)
	if !strings.Contains(resp2, "new conversation") {
		t.Errorf("response should mention new conversation, got: %s", resp2)
	}
}

func TestCommandHandlerStatus(t *testing.T) {
	reg := NewRegistry()
	h := NewCommandHandler(reg)

	msg := &Message{Text: "/status", ChannelType: "feishu", ChannelID: "chat-1", UserID: "u1", ThreadID: "thread-42"}
	resp, handled := h.HandleCommand(msg)

	if !handled {
		t.Error("/status should be handled")
	}
	if !strings.Contains(resp, "thread-42") {
		t.Errorf("status should show thread ID, got: %s", resp)
	}

	msg2 := &Message{Text: "/status", ChannelType: "feishu", ChannelID: "chat-2", UserID: "u2"}
	resp2, _ := h.HandleCommand(msg2)
	if !strings.Contains(resp2, "No active conversation") {
		t.Errorf("status without thread should say 'No active', got: %s", resp2)
	}
}

func TestCommandHandlerUnknown(t *testing.T) {
	reg := NewRegistry()
	h := NewCommandHandler(reg)

	msg := &Message{Text: "/unknown", ChannelType: "feishu", ChannelID: "chat-1", UserID: "u1"}
	resp, handled := h.HandleCommand(msg)

	if !handled {
		t.Error("unknown /command should still be handled")
	}
	if !strings.Contains(resp, "Unknown command") {
		t.Errorf("response should mention 'Unknown command', got: %s", resp)
	}
}

func TestCommandHandlerNotACommand(t *testing.T) {
	reg := NewRegistry()
	h := NewCommandHandler(reg)

	msg := &Message{Text: "hello there", ChannelType: "feishu", ChannelID: "chat-1", UserID: "u1"}
	_, handled := h.HandleCommand(msg)

	if handled {
		t.Error("regular text should not be handled as a command")
	}
}

func TestCommandHandlerCaseInsensitive(t *testing.T) {
	reg := NewRegistry()
	h := NewCommandHandler(reg)

	msg := &Message{Text: "/HELP", ChannelType: "feishu", ChannelID: "chat-1", UserID: "u1"}
	resp, handled := h.HandleCommand(msg)

	if !handled {
		t.Error("/HELP should be handled (case-insensitive)")
	}
	if !strings.Contains(resp, "/help") {
		t.Error("response should contain command help")
	}
}

func TestCommandHandlerTrimSpace(t *testing.T) {
	reg := NewRegistry()
	h := NewCommandHandler(reg)

	msg := &Message{Text: "  /help  ", ChannelType: "feishu", ChannelID: "chat-1", UserID: "u1"}
	_, handled := h.HandleCommand(msg)

	if !handled {
		t.Error("/help with surrounding whitespace should be handled")
	}
}

func TestEditNotSupported(t *testing.T) {
	if EditNotSupported.Error() == "" {
		t.Error("EditNotSupported should have a non-empty error message")
	}
}

func TestMessageMessageID(t *testing.T) {
	msg := &Message{
		ChannelType: "slack",
		ChannelID:   "C123",
		UserID:      "U456",
		Text:        "hello",
		ThreadID:    "1234567890.123456",
		MessageID:   "1234567890.123456",
	}
	if msg.MessageID != "1234567890.123456" {
		t.Errorf("MessageID = %q, want 1234567890.123456", msg.MessageID)
	}
}
