package skillactivation

import (
	"context"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
	"github.com/alaninnovates/maia/internal/skill"
)

func TestMiddlewareHookName(t *testing.T) {
	m := New(DefaultConfig())
	if m.HookName() != "skill_activation" {
		t.Errorf("HookName = %q", m.HookName())
	}
}

func TestMiddlewareEnabledNoStorage(t *testing.T) {
	m := New(Config{Enabled: true})
	if m.Enabled(context.Background()) {
		t.Error("should be disabled when no storage")
	}
}

func TestMiddlewareEnabledWithStorage(t *testing.T) {
	dir := t.TempDir()
	m := New(Config{Enabled: true, SkillsDir: dir})
	if !m.Enabled(context.Background()) {
		t.Error("should be enabled when storage is configured")
	}
}

func TestMiddlewareDisabled(t *testing.T) {
	dir := t.TempDir()
	m := New(Config{Enabled: false, SkillsDir: dir})
	if m.Enabled(context.Background()) {
		t.Error("should be disabled when config says so")
	}
}

func TestMiddlewareNoUserMessage(t *testing.T) {
	dir := t.TempDir()
	m := New(Config{Enabled: true, SkillsDir: dir})
	m.RefreshSkills(nil)

	called := false
	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		called = true
		return &model.Response{}, nil
	}

	req := &model.Request{
		Messages: []message.Message{
			message.NewSystemMessage("system prompt"),
		},
	}

	_, err := m.WrapModelCall(context.Background(), state.State{}, req, next)
	if err != nil {
		t.Fatalf("WrapModelCall: %v", err)
	}
	if !called {
		t.Error("next should have been called")
	}
}

func TestMiddlewareNoSlashCommand(t *testing.T) {
	dir := t.TempDir()
	m := New(Config{Enabled: true, SkillsDir: dir})
	m.RefreshSkills(nil)

	called := false
	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		called = true
		return &model.Response{}, nil
	}

	req := &model.Request{
		Messages: []message.Message{
			message.NewUserMessage("hello world"),
		},
	}

	_, err := m.WrapModelCall(context.Background(), state.State{}, req, next)
	if err != nil {
		t.Fatalf("WrapModelCall: %v", err)
	}
	if !called {
		t.Error("next should have been called")
	}
	if len(req.Messages) != 1 {
		t.Errorf("expected 1 message (no injection), got %d", len(req.Messages))
	}
}

func TestMiddlewareSlashCommandWithSkill(t *testing.T) {
	dir := t.TempDir()
	storage := skill.NewStorage(dir)

	// Install a skill.
	if err := storage.InstallSkill("deep-research", "Deep research skill", "# Deep Research\nFollow these steps."); err != nil {
		t.Fatal(err)
	}

	m := New(Config{Enabled: true, SkillsDir: dir})
	m.RefreshSkills(map[string]bool{"deep-research": true})

	var capturedReq *model.Request
	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		capturedReq = req
		return &model.Response{}, nil
	}

	req := &model.Request{
		Messages: []message.Message{
			message.NewUserMessage("/deep-research analyze AI trends"),
		},
	}

	_, err := m.WrapModelCall(context.Background(), state.State{}, req, next)
	if err != nil {
		t.Fatalf("WrapModelCall: %v", err)
	}

	// Should have injected a skill activation message.
	if capturedReq == nil {
		t.Fatal("next was not called")
	}
	if len(capturedReq.Messages) != 2 {
		t.Fatalf("expected 2 messages (activation + user), got %d", len(capturedReq.Messages))
	}

	// First message should be the skill activation.
	first := capturedReq.Messages[0]
	if first.Role != "system" {
		t.Errorf("activation message role = %q, want system", first.Role)
	}
	text := first.Text()
	if !containsStr(text, "slash_skill_activation") {
		t.Error("activation message should contain slash_skill_activation tag")
	}
	if !containsStr(text, "deep-research") {
		t.Error("activation message should contain skill name")
	}

	// Second message should be the original user message.
	second := capturedReq.Messages[1]
	if second.Role != "user" {
		t.Errorf("second message role = %q, want user", second.Role)
	}
}

func TestMiddlewareSlashCommandSkillNotFound(t *testing.T) {
	dir := t.TempDir()
	m := New(Config{Enabled: true, SkillsDir: dir})
	m.RefreshSkills(nil)

	var capturedReq *model.Request
	next := func(ctx context.Context, req *model.Request) (*model.Response, error) {
		capturedReq = req
		return &model.Response{}, nil
	}

	req := &model.Request{
		Messages: []message.Message{
			message.NewUserMessage("/nonexistent-skill do something"),
		},
	}

	_, err := m.WrapModelCall(context.Background(), state.State{}, req, next)
	if err != nil {
		t.Fatalf("WrapModelCall: %v", err)
	}

	// Should pass through unchanged.
	if len(capturedReq.Messages) != 1 {
		t.Errorf("expected 1 message (no injection for missing skill), got %d", len(capturedReq.Messages))
	}
}

func TestMiddlewareRefreshSkills(t *testing.T) {
	dir := t.TempDir()
	m := New(Config{Enabled: true, SkillsDir: dir})
	m.RefreshSkills(nil)

	// Should not panic and should have loaded 0 skills.
	if len(m.skills) != 0 {
		t.Errorf("expected 0 skills, got %d", len(m.skills))
	}
}

// helper
func containsStr(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
