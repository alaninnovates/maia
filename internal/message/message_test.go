package message

import (
	"testing"

	"github.com/alaninnovates/maia/pkg/types"
)

func TestNewUserMessageGetsID(t *testing.T) {
	m := NewUserMessage("hello")
	if m.ID == "" {
		t.Fatal("expected non-empty ID")
	}
	if m.Role != types.RoleUser {
		t.Fatalf("expected role=user, got %s", m.Role)
	}
	if m.Text() != "hello" {
		t.Fatalf("expected text 'hello', got %q", m.Text())
	}
}

func TestTextExtractsConcatenatedText(t *testing.T) {
	m := Message{
		ID:   "test",
		Role: types.RoleAssistant,
		Content: []ContentBlock{
			TextBlock("hello "),
			TextBlock("world"),
			ToolUseContentBlock("t1", "search", nil),
			TextBlock("!"),
		},
	}
	if got := m.Text(); got != "hello world!" {
		t.Fatalf("expected 'hello world!', got %q", got)
	}
}

func TestToolCalls(t *testing.T) {
	m := NewAssistantMessage(
		TextBlock("let me search"),
		ToolUseContentBlock("t1", "search", map[string]any{"q": "golang"}),
		ToolUseContentBlock("t2", "read_file", map[string]any{"path": "/tmp/x"}),
	)
	calls := m.ToolCalls()
	if len(calls) != 2 {
		t.Fatalf("expected 2 tool calls, got %d", len(calls))
	}
	if calls[0].Name != "search" {
		t.Fatalf("expected first call 'search', got %q", calls[0].Name)
	}
	if !m.HasToolCalls() {
		t.Fatal("expected HasToolCalls to be true")
	}
}

func TestSetAdditionalImmutable(t *testing.T) {
	m := NewUserMessage("hello")
	m2 := m.SetAdditional("ephemeral", true)
	if v := m.GetAdditional("ephemeral", nil); v != nil {
		t.Fatal("original message should not be mutated")
	}
	if v := m2.GetAdditional("ephemeral", nil); v != true {
		t.Fatalf("expected ephemeral=true, got %v", v)
	}
}

func TestMergeAppend(t *testing.T) {
	existing := []Message{NewUserMessage("a"), NewAssistantTextMessage("b")}
	incoming := []Message{NewUserMessage("c")}
	result := Merge(existing, incoming)
	if len(result) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(result))
	}
	if result[2].Text() != "c" {
		t.Fatalf("expected last message 'c', got %q", result[2].Text())
	}
}

func TestMergePatchByID(t *testing.T) {
	original := NewUserMessage("old")
	original.ID = "msg-1"

	patched := NewUserMessage("updated")
	patched.ID = "msg-1"

	result := Merge([]Message{original}, []Message{patched})
	if len(result) != 1 {
		t.Fatalf("expected 1 message after patch, got %d", len(result))
	}
	if result[0].Text() != "updated" {
		t.Fatalf("expected patched text 'updated', got %q", result[0].Text())
	}
}

func TestMergeRemoveByID(t *testing.T) {
	keep := NewUserMessage("keep")
	keep.ID = "keep-1"
	remove := NewUserMessage("remove-me")
	remove.ID = "remove-1"

	removal := Message{ID: "remove-1", Role: "remove"}

	result := Merge([]Message{keep, remove}, []Message{removal})
	if len(result) != 1 {
		t.Fatalf("expected 1 message after removal, got %d", len(result))
	}
	if result[0].ID != "keep-1" {
		t.Fatalf("expected kept message, got %q", result[0].ID)
	}
}

func TestMergeEmptyIncoming(t *testing.T) {
	existing := []Message{NewUserMessage("a")}
	result := Merge(existing, nil)
	if len(result) != 1 {
		t.Fatalf("expected 1 message, got %d", len(result))
	}
}

func TestCloneDeepCopy(t *testing.T) {
	m := NewUserMessage("hello")
	m = m.SetAdditional("key", "value")
	cp := m.Clone()
	cp.Content[0] = TextBlock("mutated")
	if m.Text() != "hello" {
		t.Fatal("original should not be affected by clone mutation")
	}
}
