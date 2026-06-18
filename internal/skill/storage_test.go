package skill

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStorageLoadSkillsEmpty(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)
	skills := s.LoadSkills(nil)
	if len(skills) != 0 {
		t.Errorf("expected 0 skills from empty dir, got %d", len(skills))
	}
}

func TestStorageLoadSkillsFromPublic(t *testing.T) {
	dir := t.TempDir()
	publicDir := filepath.Join(dir, "public")
	skillDir := filepath.Join(publicDir, "test-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}

	content := "---\nname: test-skill\ndescription: A test.\n---\n\nBody."
	if err := os.WriteFile(filepath.Join(skillDir, SKILL_MD_FILE), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	s := NewStorage(dir)
	skills := s.LoadSkills(nil)
	if len(skills) != 1 {
		t.Fatalf("expected 1 skill, got %d", len(skills))
	}
	if skills[0].Name != "test-skill" {
		t.Errorf("Name = %q", skills[0].Name)
	}
	if skills[0].Category != CategoryPublic {
		t.Errorf("Category = %q", skills[0].Category)
	}
}

func TestStorageLoadSkillsEnabledFilter(t *testing.T) {
	dir := t.TempDir()
	publicDir := filepath.Join(dir, "public")

	for _, name := range []string{"skill-a", "skill-b"} {
		skillDir := filepath.Join(publicDir, name)
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			t.Fatal(err)
		}
		content := "---\nname: " + name + "\ndescription: " + name + ".\n---\n\nBody."
		if err := os.WriteFile(filepath.Join(skillDir, SKILL_MD_FILE), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	s := NewStorage(dir)
	enabledNames := map[string]bool{"skill-a": true}
	skills := s.LoadSkills(enabledNames)

	if len(skills) != 2 {
		t.Fatalf("expected 2 skills loaded, got %d", len(skills))
	}

	// Check enabled state.
	for _, sk := range skills {
		if sk.Name == "skill-a" && !sk.Enabled {
			t.Error("skill-a should be enabled")
		}
		if sk.Name == "skill-b" && sk.Enabled {
			t.Error("skill-b should not be enabled")
		}
	}
}

func TestStorageInstallSkill(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	if err := s.InstallSkill("my-skill", "My custom skill", "# My Skill\nDo stuff."); err != nil {
		t.Fatal(err)
	}

	// Verify the file exists.
	skillFile := filepath.Join(dir, "custom", "my-skill", SKILL_MD_FILE)
	if _, err := os.Stat(skillFile); os.IsNotExist(err) {
		t.Error("skill file should exist after install")
	}

	// Load and verify.
	skills := s.LoadSkills(map[string]bool{"my-skill": true})
	if len(skills) != 1 {
		t.Fatalf("expected 1 skill, got %d", len(skills))
	}
	if skills[0].Name != "my-skill" {
		t.Errorf("Name = %q", skills[0].Name)
	}
	if skills[0].Category != CategoryCustom {
		t.Errorf("Category = %q", skills[0].Category)
	}
}

func TestStorageInstallSkillInvalidName(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	err := s.InstallSkill("INVALID", "desc", "body")
	if err == nil {
		t.Error("expected error for invalid skill name")
	}
}

func TestStorageDeleteSkill(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	// Install first.
	if err := s.InstallSkill("to-delete", "desc", "body"); err != nil {
		t.Fatal(err)
	}

	// Delete.
	if err := s.DeleteSkill("to-delete"); err != nil {
		t.Fatal(err)
	}

	// Verify it's gone.
	skillDir := filepath.Join(dir, "custom", "to-delete")
	if _, err := os.Stat(skillDir); !os.IsNotExist(err) {
		t.Error("skill directory should not exist after delete")
	}
}

func TestStorageDeleteSkillNonexistent(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	err := s.DeleteSkill("nonexistent")
	if err == nil {
		t.Error("expected error for deleting nonexistent skill")
	}
}

func TestStorageGetSkill(t *testing.T) {
	dir := t.TempDir()
	publicDir := filepath.Join(dir, "public")
	skillDir := filepath.Join(publicDir, "find-me")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: find-me\ndescription: Find me.\n---\n\nBody."
	if err := os.WriteFile(filepath.Join(skillDir, SKILL_MD_FILE), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	s := NewStorage(dir)
	skill := s.GetSkill("find-me", CategoryPublic, map[string]bool{"find-me": true})
	if skill == nil {
		t.Fatal("expected skill, got nil")
	}
	if skill.Name != "find-me" {
		t.Errorf("Name = %q", skill.Name)
	}
}

func TestStoragePublicCustomDir(t *testing.T) {
	s := NewStorage("/base")
	if s.PublicDir() != "/base/public" {
		t.Errorf("PublicDir = %q", s.PublicDir())
	}
	if s.CustomDir() != "/base/custom" {
		t.Errorf("CustomDir = %q", s.CustomDir())
	}
}

func TestStorageUpdateSkill(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	// Install first.
	if err := s.InstallSkill("my-skill", "Original desc", "Original body"); err != nil {
		t.Fatal(err)
	}

	// Update the skill.
	if err := s.UpdateSkill("my-skill", "Updated desc", "Updated body"); err != nil {
		t.Fatal(err)
	}

	// Load and verify the update.
	skill := s.GetSkill("my-skill", CategoryCustom, map[string]bool{"my-skill": true})
	if skill == nil {
		t.Fatal("expected skill, got nil")
	}
	if skill.Description != "Updated desc" {
		t.Errorf("Description = %q, want %q", skill.Description, "Updated desc")
	}
	if skill.Content != "Updated body" {
		t.Errorf("Content = %q, want %q", skill.Content, "Updated body")
	}
}

func TestStorageUpdateSkillNonexistent(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	err := s.UpdateSkill("nonexistent", "desc", "body")
	if err == nil {
		t.Error("expected error for updating nonexistent skill")
	}
}

// ---------------------------------------------------------------------------
// Skill History tests
// ---------------------------------------------------------------------------

func TestSkillHistoryOnCreate(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	if err := s.InstallSkill("hist-skill", "A skill", "Content v1"); err != nil {
		t.Fatal(err)
	}

	entries, err := s.ReadHistory("hist-skill")
	if err != nil {
		t.Fatalf("ReadHistory: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 history entry, got %d", len(entries))
	}
	if entries[0].Action != "create" {
		t.Errorf("action = %q, want %q", entries[0].Action, "create")
	}
	if entries[0].NewContent == "" {
		t.Error("expected new_content in create entry")
	}
	if entries[0].Timestamp == "" {
		t.Error("expected timestamp in history entry")
	}
}

func TestSkillHistoryOnUpdate(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	s.InstallSkill("hist-skill", "V1", "Content v1")
	s.UpdateSkill("hist-skill", "V2", "Content v2")

	entries, err := s.ReadHistory("hist-skill")
	if err != nil {
		t.Fatalf("ReadHistory: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 history entries, got %d", len(entries))
	}
	if entries[0].Action != "create" {
		t.Errorf("entry[0] action = %q, want %q", entries[0].Action, "create")
	}
	if entries[1].Action != "update" {
		t.Errorf("entry[1] action = %q, want %q", entries[1].Action, "update")
	}
	if entries[1].PrevContent == "" {
		t.Error("expected prev_content in update entry")
	}
	if entries[1].NewContent == "" {
		t.Error("expected new_content in update entry")
	}
}

func TestSkillHistoryOnDelete(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	s.InstallSkill("hist-skill", "V1", "Content v1")
	s.DeleteSkill("hist-skill")

	entries, err := s.ReadHistory("hist-skill")
	if err != nil {
		t.Fatalf("ReadHistory: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 history entries, got %d", len(entries))
	}
	if entries[1].Action != "delete" {
		t.Errorf("entry[1] action = %q, want %q", entries[1].Action, "delete")
	}
	if entries[1].PrevContent == "" {
		t.Error("expected prev_content in delete entry")
	}
}

func TestSkillHistoryEmpty(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	entries, err := s.ReadHistory("nonexistent")
	if err != nil {
		t.Fatalf("ReadHistory: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("expected 0 entries for nonexistent skill, got %d", len(entries))
	}
}

func TestSkillHistoryInvalidName(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	_, err := s.ReadHistory("INVALID")
	if err == nil {
		t.Error("expected error for invalid skill name")
	}
}

func TestSkillRollback(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	// Create -> Update -> Rollback to version 0 (create).
	s.InstallSkill("rb-skill", "V1", "Content v1")
	s.UpdateSkill("rb-skill", "V2", "Content v2")

	if err := s.RollbackSkill("rb-skill", 0); err != nil {
		t.Fatalf("RollbackSkill: %v", err)
	}

	// Verify the content was restored.
	skill := s.GetSkill("rb-skill", CategoryCustom, map[string]bool{"rb-skill": true})
	if skill == nil {
		t.Fatal("expected skill after rollback")
	}
	if skill.Description != "V1" {
		t.Errorf("Description = %q, want %q", skill.Description, "V1")
	}
	if skill.Content != "Content v1" {
		t.Errorf("Content = %q, want %q", skill.Content, "Content v1")
	}

	// History should now include the rollback entry.
	entries, _ := s.ReadHistory("rb-skill")
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries after rollback, got %d", len(entries))
	}
	if entries[2].Action != "rollback" {
		t.Errorf("entry[2] action = %q, want %q", entries[2].Action, "rollback")
	}
}

func TestSkillRollbackAfterDelete(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	// Create -> Delete -> Rollback to version 0 (create).
	s.InstallSkill("rb-skill", "V1", "Content v1")
	s.DeleteSkill("rb-skill")

	// Skill directory should be gone.
	skillDir := filepath.Join(dir, "custom", "rb-skill")
	if _, err := os.Stat(skillDir); !os.IsNotExist(err) {
		t.Error("skill dir should not exist after delete")
	}

	// Rollback should recreate the skill.
	if err := s.RollbackSkill("rb-skill", 0); err != nil {
		t.Fatalf("RollbackSkill: %v", err)
	}

	// Verify the skill was restored.
	skill := s.GetSkill("rb-skill", CategoryCustom, map[string]bool{"rb-skill": true})
	if skill == nil {
		t.Fatal("expected skill after rollback from delete")
	}
	if skill.Description != "V1" {
		t.Errorf("Description = %q, want %q", skill.Description, "V1")
	}
}

func TestSkillRollbackVersionOutOfRange(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	s.InstallSkill("rb-skill", "V1", "Content v1")

	err := s.RollbackSkill("rb-skill", 5)
	if err == nil {
		t.Error("expected error for out-of-range version")
	}
}

func TestSkillRollbackNoHistory(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	err := s.RollbackSkill("no-history", 0)
	if err == nil {
		t.Error("expected error for skill with no history")
	}
}

func TestSkillHistoryFilePath(t *testing.T) {
	s := NewStorage("/base")
	expected := "/base/custom/.history/my-skill.jsonl"
	if s.HistoryFile("my-skill") != expected {
		t.Errorf("HistoryFile = %q, want %q", s.HistoryFile("my-skill"), expected)
	}
}
