package skill

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseSkillContent(t *testing.T) {
	content := `---
name: deep-research
description: Use this skill for deep research tasks.
---

# Deep Research Skill

This skill provides systematic research methodology.
`
	s := ParseSkillContent(content, "/skills/public/deep-research/SKILL.md", CategoryPublic, "deep-research")
	if s == nil {
		t.Fatal("expected skill, got nil")
	}
	if s.Name != "deep-research" {
		t.Errorf("Name = %q, want deep-research", s.Name)
	}
	if s.Description != "Use this skill for deep research tasks." {
		t.Errorf("Description = %q", s.Description)
	}
	if s.Category != CategoryPublic {
		t.Errorf("Category = %q, want public", s.Category)
	}
	if s.Content == "" {
		t.Error("Content should not be empty")
	}
}

func TestParseSkillContentNoFrontmatter(t *testing.T) {
	content := "# Just a heading\nSome text."
	s := ParseSkillContent(content, "/skills/test/SKILL.md", CategoryCustom, "test")
	if s != nil {
		t.Errorf("expected nil for missing frontmatter, got %+v", s)
	}
}

func TestParseSkillContentMissingName(t *testing.T) {
	content := "---\ndescription: A skill without a name.\n---\n\nBody."
	s := ParseSkillContent(content, "/skills/test/SKILL.md", CategoryCustom, "test")
	if s != nil {
		t.Errorf("expected nil for missing name, got %+v", s)
	}
}

func TestParseSkillContentMissingDescription(t *testing.T) {
	content := "---\nname: test-skill\n---\n\nBody."
	s := ParseSkillContent(content, "/skills/test/SKILL.md", CategoryCustom, "test")
	if s != nil {
		t.Errorf("expected nil for missing description, got %+v", s)
	}
}

func TestParseSkillContentWithLicense(t *testing.T) {
	content := "---\nname: test\nlicense: MIT\ndescription: Test skill.\n---\n\nBody."
	s := ParseSkillContent(content, "/skills/test/SKILL.md", CategoryCustom, "test")
	if s == nil {
		t.Fatal("expected skill, got nil")
	}
	if s.License != "MIT" {
		t.Errorf("License = %q, want MIT", s.License)
	}
}

func TestParseSkillContentWithAllowedTools(t *testing.T) {
	content := "---\nname: test\ndescription: Test.\nallowed-tools:\n  - shell\n  - read_file\n---\n\nBody."
	s := ParseSkillContent(content, "/skills/test/SKILL.md", CategoryCustom, "test")
	if s == nil {
		t.Fatal("expected skill, got nil")
	}
	if len(s.AllowedTools) != 2 {
		t.Fatalf("AllowedTools = %d, want 2", len(s.AllowedTools))
	}
	if s.AllowedTools[0] != "shell" {
		t.Errorf("AllowedTools[0] = %q, want shell", s.AllowedTools[0])
	}
}

func TestParseSkillFile(t *testing.T) {
	// Create a temporary skill file.
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "test-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}

	content := "---\nname: test-skill\ndescription: A test skill.\n---\n\n# Test Skill\nBody."
	skillFile := filepath.Join(skillDir, SKILL_MD_FILE)
	if err := os.WriteFile(skillFile, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	s := ParseSkillFile(skillFile, CategoryCustom, "test-skill")
	if s == nil {
		t.Fatal("expected skill, got nil")
	}
	if s.Name != "test-skill" {
		t.Errorf("Name = %q", s.Name)
	}
}

func TestParseSkillFileNotSkillMD(t *testing.T) {
	s := ParseSkillFile("/some/path/README.md", CategoryCustom, "test")
	if s != nil {
		t.Errorf("expected nil for non-SKILL.md file, got %+v", s)
	}
}

func TestParseSkillFileNonexistent(t *testing.T) {
	s := ParseSkillFile("/nonexistent/SKILL.md", CategoryCustom, "test")
	if s != nil {
		t.Errorf("expected nil for nonexistent file, got %+v", s)
	}
}

func TestValidateSkillName(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{"valid", "deep-research", false},
		{"valid simple", "search", false},
		{"valid with numbers", "gpt-4-tool", false},
		{"empty", "", true},
		{"uppercase", "Deep-Research", true},
		{"spaces", "deep research", true},
		{"underscores", "deep_research", true},
		{"starts with hyphen", "-research", true},
		{"ends with hyphen", "research-", true},
		{"special chars", "deep@research", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSkillName(tt.input)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateSkillName(%q) = %v, wantErr %v", tt.input, err, tt.wantErr)
			}
		})
	}
}

func TestSkillContainerPath(t *testing.T) {
	s := &Skill{
		Category:     CategoryPublic,
		RelativePath: "deep-research",
		DirPath:      "/skills/public/deep-research",
	}
	if got := s.ContainerPath("/mnt/skills"); got != "/mnt/skills/public/deep-research" {
		t.Errorf("ContainerPath = %q", got)
	}
	if got := s.ContainerFilePath("/mnt/skills"); got != "/mnt/skills/public/deep-research/SKILL.md" {
		t.Errorf("ContainerFilePath = %q", got)
	}
}
