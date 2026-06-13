package state

import (
	"testing"

	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/pkg/types"
)

func TestApplyMessages(t *testing.T) {
	s := State{
		Messages: []message.Message{message.NewUserMessage("hello")},
	}
	u := StateUpdate{
		Messages: []message.Message{message.NewAssistantTextMessage("world")},
	}
	next := s.Apply(u)
	if len(next.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(next.Messages))
	}
	// Original should not be mutated.
	if len(s.Messages) != 1 {
		t.Fatal("original state should not be mutated")
	}
}

func TestApplyTitle(t *testing.T) {
	s := State{}
	u := StateUpdate{Title: "My Thread"}
	next := s.Apply(u)
	if next.Title != "My Thread" {
		t.Fatalf("expected title 'My Thread', got %q", next.Title)
	}
}

func TestApplyArtifactsAppend(t *testing.T) {
	s := State{Artifacts: []string{"/out/a.md"}}
	u := StateUpdate{Artifacts: []string{"/out/b.md"}}
	next := s.Apply(u)
	if len(next.Artifacts) != 2 {
		t.Fatalf("expected 2 artifacts, got %d", len(next.Artifacts))
	}
	if next.Artifacts[0] != "/out/a.md" || next.Artifacts[1] != "/out/b.md" {
		t.Fatalf("unexpected artifacts: %v", next.Artifacts)
	}
}

func TestIsFirstExchange(t *testing.T) {
	tests := []struct {
		name string
		msgs []message.Message
		want bool
	}{
		{
			name: "single exchange",
			msgs: []message.Message{
				message.NewUserMessage("q"),
				message.NewAssistantTextMessage("a"),
			},
			want: true,
		},
		{
			name: "two exchanges",
			msgs: []message.Message{
				message.NewUserMessage("q1"),
				message.NewAssistantTextMessage("a1"),
				message.NewUserMessage("q2"),
				message.NewAssistantTextMessage("a2"),
			},
			want: false,
		},
		{
			name: "with dynamic context reminder",
			msgs: []message.Message{
				message.NewUserMessage("reminder").SetAdditional("dynamic_context_reminder", true),
				message.NewUserMessage("q"),
				message.NewAssistantTextMessage("a"),
			},
			want: true,
		},
		{
			name: "only user message",
			msgs: []message.Message{
				message.NewUserMessage("q"),
			},
			want: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := State{Messages: tc.msgs}
			if got := s.IsFirstExchange(); got != tc.want {
				t.Fatalf("IsFirstExchange() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLastMessage(t *testing.T) {
	s := State{Messages: []message.Message{
		message.NewUserMessage("a"),
		message.NewAssistantTextMessage("b"),
	}}
	last := s.LastMessage()
	if last == nil || last.Text() != "b" {
		t.Fatalf("expected last message 'b', got %v", last)
	}

	empty := State{}
	if empty.LastMessage() != nil {
		t.Fatal("expected nil for empty state")
	}
}

func TestUserAndAssistantFilters(t *testing.T) {
	s := State{Messages: []message.Message{
		{Role: types.RoleSystem, Content: []message.ContentBlock{message.TextBlock("sys")}},
		{Role: types.RoleUser, Content: []message.ContentBlock{message.TextBlock("u1")}},
		{Role: types.RoleAssistant, Content: []message.ContentBlock{message.TextBlock("a1")}},
		{Role: types.RoleUser, Content: []message.ContentBlock{message.TextBlock("u2")}},
	}}

	users := s.UserMessages()
	if len(users) != 2 {
		t.Fatalf("expected 2 user messages, got %d", len(users))
	}
	assistants := s.AssistantMessages()
	if len(assistants) != 1 {
		t.Fatalf("expected 1 assistant message, got %d", len(assistants))
	}
}
