package skill

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Storage loads and manages skills from the filesystem.
type Storage struct {
	publicDir string
	customDir string
}

// NewStorage creates a new skill storage rooted at the given base directory.
// Skills are expected at {baseDir}/public/ and {baseDir}/custom/.
func NewStorage(baseDir string) *Storage {
	return &Storage{
		publicDir: filepath.Join(baseDir, "public"),
		customDir: filepath.Join(baseDir, "custom"),
	}
}

// LoadSkills discovers and loads all skills from both categories.
// If enabledOnly is true, only enabled skills are returned.
// The enabled state is determined by the provided set of enabled skill names.
func (s *Storage) LoadSkills(enabledNames map[string]bool) []*Skill {
	var skills []*Skill
	skills = append(skills, s.loadCategory(s.publicDir, CategoryPublic, enabledNames)...)
	skills = append(skills, s.loadCategory(s.customDir, CategoryCustom, enabledNames)...)
	return skills
}

// loadCategory loads all skills from a single category directory.
func (s *Storage) loadCategory(dir string, category SkillCategory, enabledNames map[string]bool) []*Skill {
	var skills []*Skill

	entries, err := os.ReadDir(dir)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("skill directory read error", "dir", dir, "error", err)
		}
		return skills
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		skillFile := filepath.Join(dir, entry.Name(), SKILL_MD_FILE)
		relPath := entry.Name()

		skill := ParseSkillFile(skillFile, category, relPath)
		if skill == nil {
			continue
		}

		// Set enabled state from the config.
		if enabledNames != nil {
			skill.Enabled = enabledNames[skill.Name]
		}

		skills = append(skills, skill)
	}

	return skills
}

// GetSkill returns a specific skill by name and category.
func (s *Storage) GetSkill(name string, category SkillCategory, enabledNames map[string]bool) *Skill {
	var dir string
	switch category {
	case CategoryPublic:
		dir = s.publicDir
	case CategoryCustom:
		dir = s.customDir
	default:
		return nil
	}

	// Walk the directory looking for a matching skill.
	skills := s.loadCategory(dir, category, enabledNames)
	for _, skill := range skills {
		if skill.Name == name {
			return skill
		}
	}
	return nil
}

// InstallSkill installs a skill by writing a SKILL.md file to the custom directory.
func (s *Storage) InstallSkill(name, description, content string) error {
	if err := ValidateSkillName(name); err != nil {
		return err
	}

	skillDir := filepath.Join(s.customDir, name)
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		return err
	}

	// Build the SKILL.md file with frontmatter.
	var sb strings.Builder
	sb.WriteString("---\n")
	sb.WriteString("name: " + name + "\n")
	sb.WriteString("description: " + description + "\n")
	sb.WriteString("---\n\n")
	sb.WriteString(content)

	skillFile := filepath.Join(skillDir, SKILL_MD_FILE)
	if err := os.WriteFile(skillFile, []byte(sb.String()), 0o644); err != nil {
		return err
	}

	// Record history.
	s.AppendHistory(name, HistoryEntry{
		Action:      "create",
		NewContent:  sb.String(),
		TriggeredBy: "user",
	})
	return nil
}

// DeleteSkill removes a custom skill by name.
func (s *Storage) DeleteSkill(name string) error {
	skillDir := filepath.Join(s.customDir, name)
	if _, err := os.Stat(skillDir); os.IsNotExist(err) {
		return os.ErrNotExist
	}

	// Record history before deleting (so we can rollback).
	prevContent := s.readSkillContent(name)
	s.AppendHistory(name, HistoryEntry{
		Action:      "delete",
		PrevContent: prevContent,
		TriggeredBy: "user",
	})

	return os.RemoveAll(skillDir)
}

// UpdateSkill updates a custom skill's description and/or content.
func (s *Storage) UpdateSkill(name, description, content string) error {
	skillDir := filepath.Join(s.customDir, name)
	if _, err := os.Stat(skillDir); os.IsNotExist(err) {
		return os.ErrNotExist
	}

	// Capture previous content for history.
	prevContent := s.readSkillContent(name)

	// Rebuild the SKILL.md file with frontmatter.
	var sb strings.Builder
	sb.WriteString("---\n")
	sb.WriteString("name: " + name + "\n")
	sb.WriteString("description: " + description + "\n")
	sb.WriteString("---\n\n")
	sb.WriteString(content)

	skillFile := filepath.Join(skillDir, SKILL_MD_FILE)
	if err := os.WriteFile(skillFile, []byte(sb.String()), 0o644); err != nil {
		return err
	}

	// Record history.
	s.AppendHistory(name, HistoryEntry{
		Action:      "update",
		PrevContent: prevContent,
		NewContent:  sb.String(),
		TriggeredBy: "user",
	})
	return nil
}

// PublicDir returns the path to the public skills directory.
func (s *Storage) PublicDir() string { return s.publicDir }

// CustomDir returns the path to the custom skills directory.
func (s *Storage) CustomDir() string { return s.customDir }

// ---------------------------------------------------------------------------
// Skill History
// ---------------------------------------------------------------------------

// HistoryEntry represents a single skill history record.
type HistoryEntry struct {
	Timestamp  string `json:"ts"`
	Action     string `json:"action"`      // "create", "update", "delete"
	PrevContent string `json:"prev_content,omitempty"` // Snapshot before the change
	NewContent  string `json:"new_content,omitempty"`  // Snapshot after the change (for create/update)
	TriggeredBy string `json:"triggered_by,omitempty"` // "user", "agent"
}

// HistoryFile returns the path to the JSONL history file for a skill.
// The history file is at {customDir}/.history/{name}.jsonl.
func (s *Storage) HistoryFile(name string) string {
	return filepath.Join(s.customDir, ".history", name+".jsonl")
}

// AppendHistory appends a history entry for a skill.
func (s *Storage) AppendHistory(name string, entry HistoryEntry) error {
	if err := ValidateSkillName(name); err != nil {
		return err
	}

	historyPath := s.HistoryFile(name)
	if err := os.MkdirAll(filepath.Dir(historyPath), 0o755); err != nil {
		return fmt.Errorf("create history dir: %w", err)
	}

	entry.Timestamp = time.Now().UTC().Format(time.RFC3339)
	payload, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("marshal history entry: %w", err)
	}

	f, err := os.OpenFile(historyPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open history file: %w", err)
	}
	defer f.Close()

	if _, err := f.Write(append(payload, '\n')); err != nil {
		return fmt.Errorf("write history entry: %w", err)
	}
	return nil
}

// ReadHistory returns all history entries for a skill, oldest first.
func (s *Storage) ReadHistory(name string) ([]HistoryEntry, error) {
	if err := ValidateSkillName(name); err != nil {
		return nil, err
	}

	historyPath := s.HistoryFile(name)
	f, err := os.Open(historyPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("open history file: %w", err)
	}
	defer f.Close()

	var entries []HistoryEntry
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var entry HistoryEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			slog.Warn("invalid history entry", "skill", name, "error", err)
			continue
		}
		entries = append(entries, entry)
	}
	return entries, scanner.Err()
}

// readSkillContent reads the current SKILL.md content for a custom skill.
func (s *Storage) readSkillContent(name string) string {
	skillFile := filepath.Join(s.customDir, name, SKILL_MD_FILE)
	data, err := os.ReadFile(skillFile)
	if err != nil {
		return ""
	}
	return string(data)
}

// RollbackSkill restores a custom skill to a previous version from its history.
// The version parameter is a 0-based index into the history entries; version 0
// is the earliest recorded state.  The function finds the most recent entry
// at or before the given version that has prev_content, and restores it.
func (s *Storage) RollbackSkill(name string, version int) error {
	if err := ValidateSkillName(name); err != nil {
		return err
	}

	entries, err := s.ReadHistory(name)
	if err != nil {
		return fmt.Errorf("read history: %w", err)
	}
	if len(entries) == 0 {
		return fmt.Errorf("no history found for skill %q", name)
	}
	if version < 0 || version >= len(entries) {
		return fmt.Errorf("version %d out of range (0-%d)", version, len(entries)-1)
	}

	// Use the prev_content from the entry at the given version.
	// If it's a "delete" or "update" entry, prev_content has the content before the change.
	// If it's a "create" entry, we use new_content instead.
	entry := entries[version]
	var content string
	if entry.PrevContent != "" {
		content = entry.PrevContent
	} else if entry.NewContent != "" {
		content = entry.NewContent
	} else {
		return fmt.Errorf("version %d has no content to restore", version)
	}

	// Recreate the skill directory if it was deleted.
	skillDir := filepath.Join(s.customDir, name)
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		return fmt.Errorf("create skill dir: %w", err)
	}

	skillFile := filepath.Join(skillDir, SKILL_MD_FILE)
	if err := os.WriteFile(skillFile, []byte(content), 0o644); err != nil {
		return fmt.Errorf("write skill file: %w", err)
	}

	// Record the rollback in history.
	currentContent := s.readSkillContent(name)
	s.AppendHistory(name, HistoryEntry{
		Action:      "rollback",
		PrevContent: currentContent,
		NewContent:  content,
		TriggeredBy: "user",
	})
	return nil
}
