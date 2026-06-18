// Package skill implements the skills system for extending agent capabilities.
//
// A skill is a Markdown file (SKILL.md) with YAML frontmatter that provides
// specialized knowledge, workflows, or instructions to the agent.  Skills are
// activated via slash commands (e.g. "/deep-research analyze AI trends") or
// automatically by the skill activation middleware.
//
// Skills are organized into two categories:
//   - Public: built-in skills bundled with the platform (read-only)
//   - Custom: user-authored skills that can be edited or deleted
package skill

import "path/filepath"

// SkillCategory indicates where a skill comes from.
type SkillCategory string

const (
	CategoryPublic SkillCategory = "public"
	CategoryCustom SkillCategory = "custom"
)

// Skill represents a parsed skill with its metadata and content.
type Skill struct {
	// Name is the skill identifier (e.g. "deep-research").
	Name string

	// Description is a short description of what the skill does.
	Description string

	// License is an optional license identifier.
	License string

	// Category is "public" or "custom".
	Category SkillCategory

	// DirPath is the absolute path to the skill directory.
	DirPath string

	// FilePath is the absolute path to the SKILL.md file.
	FilePath string

	// RelativePath is the path relative to the category root.
	RelativePath string

	// AllowedTools restricts which tools this skill can use (nil = all tools).
	AllowedTools []string

	// Enabled indicates whether the skill is currently active.
	Enabled bool

	// Content is the full Markdown body (after frontmatter).
	Content string
}

// SkillPath returns the relative path from the category root to this skill's directory.
func (s *Skill) SkillPath() string {
	if s.RelativePath != "" {
		return s.RelativePath
	}
	return filepath.Base(s.DirPath)
}

// ContainerPath returns the path where this skill is mounted in a container.
func (s *Skill) ContainerPath(base string) string {
	catBase := filepath.Join(base, string(s.Category))
	sp := s.SkillPath()
	if sp == "" || sp == "." {
		return catBase
	}
	return filepath.Join(catBase, sp)
}

// ContainerFilePath returns the path to SKILL.md in a container.
func (s *Skill) ContainerFilePath(base string) string {
	return filepath.Join(s.ContainerPath(base), "SKILL.md")
}

// SKILL_MD_FILE is the standard filename for skill definitions.
const SKILL_MD_FILE = "SKILL.md"
