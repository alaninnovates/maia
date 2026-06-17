package builtin

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/skill"
)

func TestSkillManageToolName(t *testing.T) {
	tool := NewSkillManageTool(SkillManageConfig{})
	if tool.Name() != "skill_manage" {
		t.Errorf("Name() = %q", tool.Name())
	}
}

func TestSkillManageNoStorage(t *testing.T) {
	tool := NewSkillManageTool(SkillManageConfig{})
	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{"action": "list"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if msg.Text() == "" {
		t.Error("expected non-empty message")
	}
}

func TestSkillManageListEmpty(t *testing.T) {
	dir := t.TempDir()
	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir})
	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{"action": "list"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "No skills available") {
		t.Errorf("expected 'No skills available', got %q", msg.Text())
	}
}

func TestSkillManageList(t *testing.T) {
	dir := t.TempDir()
	storage := skill.NewStorage(dir)
	if err := storage.InstallSkill("test-skill", "A test skill", "# Test"); err != nil {
		t.Fatal(err)
	}

	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir, EnabledNames: []string{"test-skill"}})
	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{"action": "list"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "test-skill") {
		t.Errorf("expected skill name in output, got %q", msg.Text())
	}
}

func TestSkillManageSearch(t *testing.T) {
	dir := t.TempDir()
	storage := skill.NewStorage(dir)
	if err := storage.InstallSkill("deep-research", "Deep research skill", "# Deep"); err != nil {
		t.Fatal(err)
	}
	if err := storage.InstallSkill("ppt-gen", "PPT generation skill", "# PPT"); err != nil {
		t.Fatal(err)
	}

	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir, EnabledNames: []string{"deep-research", "ppt-gen"}})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{"action": "search", "query": "research"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "deep-research") {
		t.Errorf("expected deep-research in search results, got %q", msg.Text())
	}
}

func TestSkillManageInfo(t *testing.T) {
	dir := t.TempDir()
	storage := skill.NewStorage(dir)
	if err := storage.InstallSkill("my-skill", "My skill", "# My Skill"); err != nil {
		t.Fatal(err)
	}

	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir, EnabledNames: []string{"my-skill"}})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{"action": "info", "query": "my-skill"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "my-skill") {
		t.Errorf("expected my-skill in info, got %q", msg.Text())
	}
}

func TestSkillManageInfoNotFound(t *testing.T) {
	dir := t.TempDir()
	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{"action": "info", "query": "nonexistent"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "not found") {
		t.Errorf("expected 'not found', got %q", msg.Text())
	}
}

func TestSkillManageUnknownAction(t *testing.T) {
	dir := t.TempDir()
	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{"action": "invalid"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "Unknown action") {
		t.Errorf("expected 'Unknown action', got %q", msg.Text())
	}
}

func TestSkillManageSearchNoQuery(t *testing.T) {
	dir := t.TempDir()
	storage := skill.NewStorage(dir)
	_ = storage // just need non-nil

	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{"action": "search"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "Error") {
		t.Errorf("expected error for missing query, got %q", msg.Text())
	}
}

// ---------------------------------------------------------------------------
// Tests: create, update, delete
// ---------------------------------------------------------------------------

func TestSkillManageCreate(t *testing.T) {
	dir := t.TempDir()
	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"action":      "create",
		"name":        "my-workflow",
		"description": "A custom workflow skill",
		"content":     "# My Workflow\n1. Step one\n2. Step two",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "created") {
		t.Errorf("expected 'created', got %q", msg.Text())
	}
	if !contains(msg.Text(), "my-workflow") {
		t.Errorf("expected skill name in output, got %q", msg.Text())
	}

	// Verify the skill was created.
	storage := skill.NewStorage(dir)
	s := storage.GetSkill("my-workflow", skill.CategoryCustom, map[string]bool{"my-workflow": true})
	if s == nil {
		t.Fatal("skill should exist after create")
	}
	if s.Description != "A custom workflow skill" {
		t.Errorf("Description = %q", s.Description)
	}
}

func TestSkillManageCreateMissingName(t *testing.T) {
	dir := t.TempDir()
	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"action":      "create",
		"description": "desc",
		"content":     "content",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "Error") {
		t.Errorf("expected error for missing name, got %q", msg.Text())
	}
}

func TestSkillManageCreateDuplicate(t *testing.T) {
	dir := t.TempDir()
	storage := skill.NewStorage(dir)
	storage.InstallSkill("existing", "Existing skill", "# Existing")

	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"action":      "create",
		"name":        "existing",
		"description": "Duplicate",
		"content":     "# Dup",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "already exists") {
		t.Errorf("expected 'already exists', got %q", msg.Text())
	}
}

func TestSkillManageCreateInvalidName(t *testing.T) {
	dir := t.TempDir()
	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"action":      "create",
		"name":        "INVALID",
		"description": "Bad name",
		"content":     "# Bad",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "Error") {
		t.Errorf("expected error for invalid name, got %q", msg.Text())
	}
}

func TestSkillManageUpdate(t *testing.T) {
	dir := t.TempDir()
	storage := skill.NewStorage(dir)
	storage.InstallSkill("my-skill", "Original", "# Original")

	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"action":      "update",
		"name":        "my-skill",
		"description": "Updated desc",
		"content":     "# Updated content",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "updated") {
		t.Errorf("expected 'updated', got %q", msg.Text())
	}

	// Verify the skill was updated.
	s := storage.GetSkill("my-skill", skill.CategoryCustom, nil)
	if s == nil {
		t.Fatal("skill should still exist after update")
	}
	if s.Description != "Updated desc" {
		t.Errorf("Description = %q, want Updated desc", s.Description)
	}
	if s.Content != "# Updated content" {
		t.Errorf("Content = %q, want # Updated content", s.Content)
	}
}

func TestSkillManageUpdatePartial(t *testing.T) {
	dir := t.TempDir()
	storage := skill.NewStorage(dir)
	storage.InstallSkill("my-skill", "Original", "# Original content")

	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir})

	// Update only description, keep content.
	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"action":      "update",
		"name":        "my-skill",
		"description": "New desc only",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "updated") {
		t.Errorf("expected 'updated', got %q", msg.Text())
	}

	s := storage.GetSkill("my-skill", skill.CategoryCustom, nil)
	if s.Description != "New desc only" {
		t.Errorf("Description = %q, want New desc only", s.Description)
	}
	if s.Content != "# Original content" {
		t.Errorf("Content should be preserved, got %q", s.Content)
	}
}

func TestSkillManageUpdatePublicSkill(t *testing.T) {
	dir := t.TempDir()
	publicDir := filepath.Join(dir, "public", "builtin-skill")
	os.MkdirAll(publicDir, 0o755)
	os.WriteFile(filepath.Join(publicDir, "SKILL.md"), []byte("---\nname: builtin-skill\ndescription: A builtin skill\n---\n\n# Builtin"), 0o644)

	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"action":  "update",
		"name":    "builtin-skill",
		"content": "# Hacked",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "cannot update public skill") {
		t.Errorf("expected 'cannot update public skill', got %q", msg.Text())
	}
}

func TestSkillManageUpdateNotFound(t *testing.T) {
	dir := t.TempDir()
	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"action": "update",
		"name":   "nonexistent",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "not found") {
		t.Errorf("expected 'not found', got %q", msg.Text())
	}
}

func TestSkillManageDelete(t *testing.T) {
	dir := t.TempDir()
	storage := skill.NewStorage(dir)
	storage.InstallSkill("to-delete", "Will be deleted", "# Delete me")

	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"action": "delete",
		"name":   "to-delete",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "deleted") {
		t.Errorf("expected 'deleted', got %q", msg.Text())
	}

	// Verify the skill was deleted.
	s := storage.GetSkill("to-delete", skill.CategoryCustom, nil)
	if s != nil {
		t.Error("skill should not exist after delete")
	}
}

func TestSkillManageDeletePublicSkill(t *testing.T) {
	dir := t.TempDir()
	publicDir := filepath.Join(dir, "public", "builtin-skill")
	os.MkdirAll(publicDir, 0o755)
	os.WriteFile(filepath.Join(publicDir, "SKILL.md"), []byte("---\nname: builtin-skill\ndescription: A builtin skill\n---\n\n# Builtin"), 0o644)

	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"action": "delete",
		"name":   "builtin-skill",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "cannot delete public skill") {
		t.Errorf("expected 'cannot delete public skill', got %q", msg.Text())
	}
}

func TestSkillManageDeleteNotFound(t *testing.T) {
	dir := t.TempDir()
	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"action": "delete",
		"name":   "nonexistent",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "Error") {
		t.Errorf("expected error for deleting nonexistent skill, got %q", msg.Text())
	}
}

// Setup helper that creates a skill directory structure for testing.
func TestSkillManageWithPublicSkills(t *testing.T) {
	dir := t.TempDir()
	publicDir := filepath.Join(dir, "public", "demo-skill")
	if err := os.MkdirAll(publicDir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: demo-skill\ndescription: A demo skill.\n---\n\n# Demo"
	if err := os.WriteFile(filepath.Join(publicDir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	tool := NewSkillManageTool(SkillManageConfig{SkillsDir: dir, EnabledNames: []string{"demo-skill"}})

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{"action": "list"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !contains(msg.Text(), "demo-skill") {
		t.Errorf("expected demo-skill in list, got %q", msg.Text())
	}
}
