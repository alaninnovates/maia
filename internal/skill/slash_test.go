package skill

import (
	"testing"
)

func TestParseSlashSkillReference(t *testing.T) {
	tests := []struct {
		name          string
		input         string
		wantName      string
		wantRemaining string
		wantNil       bool
	}{
		{"valid", "/deep-research analyze AI trends", "deep-research", "analyze AI trends", false},
		{"valid simple", "/search find files", "search", "find files", false},
		{"valid no args", "/deep-research", "deep-research", "", false},
		{"no slash", "deep-research", "", "", true},
		{"reserved help", "/help", "", "", true},
		{"reserved new", "/new thread", "", "", true},
		{"reserved bootstrap", "/bootstrap", "", "", true},
		{"uppercase slash", "/Deep-Research", "", "", true},
		{"just text", "hello world", "", "", true},
		{"slash at end", "/search ", "search", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ref := ParseSlashSkillReference(tt.input)
			if tt.wantNil {
				if ref != nil {
					t.Errorf("expected nil, got %+v", ref)
				}
				return
			}
			if ref == nil {
				t.Fatal("expected reference, got nil")
			}
			if ref.Name != tt.wantName {
				t.Errorf("Name = %q, want %q", ref.Name, tt.wantName)
			}
			if ref.RemainingText != tt.wantRemaining {
				t.Errorf("RemainingText = %q, want %q", ref.RemainingText, tt.wantRemaining)
			}
		})
	}
}

func TestResolveSlashSkill(t *testing.T) {
	skills := []*Skill{
		{Name: "deep-research", Category: CategoryPublic, Enabled: true, DirPath: "/skills/public/deep-research"},
		{Name: "ppt-generation", Category: CategoryPublic, Enabled: true, DirPath: "/skills/public/ppt-generation"},
		{Name: "disabled-skill", Category: CategoryCustom, Enabled: false, DirPath: "/skills/custom/disabled-skill"},
	}

	t.Run("found", func(t *testing.T) {
		resolved := ResolveSlashSkill("/deep-research analyze AI", skills, nil, "/mnt/skills")
		if resolved == nil {
			t.Fatal("expected resolved skill, got nil")
		}
		if resolved.Skill.Name != "deep-research" {
			t.Errorf("Name = %q", resolved.Skill.Name)
		}
		if resolved.RemainingText != "analyze AI" {
			t.Errorf("RemainingText = %q", resolved.RemainingText)
		}
	})

	t.Run("not found", func(t *testing.T) {
		resolved := ResolveSlashSkill("/nonexistent task", skills, nil, "/mnt/skills")
		if resolved != nil {
			t.Errorf("expected nil for missing skill, got %+v", resolved)
		}
	})

	t.Run("disabled skill", func(t *testing.T) {
		resolved := ResolveSlashSkill("/disabled-skill task", skills, nil, "/mnt/skills")
		if resolved != nil {
			t.Errorf("expected nil for disabled skill, got %+v", resolved)
		}
	})

	t.Run("not in available set", func(t *testing.T) {
		available := map[string]bool{"ppt-generation": true}
		resolved := ResolveSlashSkill("/deep-research task", skills, available, "/mnt/skills")
		if resolved != nil {
			t.Errorf("expected nil for skill not in available set, got %+v", resolved)
		}
	})

	t.Run("in available set", func(t *testing.T) {
		available := map[string]bool{"deep-research": true}
		resolved := ResolveSlashSkill("/deep-research task", skills, available, "/mnt/skills")
		if resolved == nil {
			t.Fatal("expected resolved skill, got nil")
		}
	})
}
