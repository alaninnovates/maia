package skill

import (
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// frontMatterRe matches YAML front-matter between leading --- fences.
var frontMatterRe = regexp.MustCompile(`(?s)^---\s*\n(.*?)\n---\s*\n`)

// skillFrontmatter represents the YAML front-matter of a SKILL.md file.
type skillFrontmatter struct {
	Name         string   `yaml:"name"`
	Description  string   `yaml:"description"`
	License      string   `yaml:"license"`
	AllowedTools []string `yaml:"allowed-tools"`
}

// ParseSkillFile parses a SKILL.md file and returns a Skill object.
// Returns nil if the file doesn't exist, isn't a SKILL.md, or has invalid frontmatter.
func ParseSkillFile(path string, category SkillCategory, relativePath string) *Skill {
	if !strings.HasSuffix(path, SKILL_MD_FILE) {
		return nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		slog.Debug("skill file read error", "path", path, "error", err)
		return nil
	}

	return ParseSkillContent(string(data), path, category, relativePath)
}

// ParseSkillContent parses skill content and returns a Skill object.
func ParseSkillContent(content, filePath string, category SkillCategory, relativePath string) *Skill {
	// Extract front-matter.
	match := frontMatterRe.FindStringSubmatch(content)
	if match == nil {
		slog.Debug("skill file has no frontmatter", "path", filePath)
		return nil
	}

	fmText := match[1]
	var fm skillFrontmatter
	if err := yaml.Unmarshal([]byte(fmText), &fm); err != nil {
		slog.Error("skill frontmatter YAML error", "path", filePath, "error", err)
		return nil
	}

	// Validate required fields.
	name := strings.TrimSpace(fm.Name)
	description := strings.TrimSpace(fm.Description)
	if name == "" || description == "" {
		slog.Debug("skill missing name or description", "path", filePath)
		return nil
	}

	// Body content is everything after the frontmatter.
	body := content[len(match[0]):]

	// Clean up allowed-tools (trim whitespace, drop empties).
	var allowedTools []string
	for _, t := range fm.AllowedTools {
		t = strings.TrimSpace(t)
		if t != "" {
			allowedTools = append(allowedTools, t)
		}
	}

	license := strings.TrimSpace(fm.License)

	// Determine directory path and relative path.
	dirPath := filePath
	if idx := strings.LastIndex(filePath, "/"); idx >= 0 {
		dirPath = filePath[:idx]
	}
	if relativePath == "" {
		relativePath = filepathBase(dirPath)
	}

	return &Skill{
		Name:         name,
		Description:  description,
		License:      license,
		Category:     category,
		DirPath:      dirPath,
		FilePath:     filePath,
		RelativePath: relativePath,
		AllowedTools: allowedTools,
		Enabled:      true, // Actual state comes from extensions config.
		Content:      body,
	}
}

// ValidateSkillName checks that a skill name is valid: lowercase alphanumeric + hyphens.
func ValidateSkillName(name string) error {
	if name == "" {
		return fmt.Errorf("skill name cannot be empty")
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-') {
			return fmt.Errorf("skill name %q contains invalid character %q (only lowercase a-z, 0-9, and hyphens allowed)", name, string(r))
		}
	}
	if name[0] == '-' || name[len(name)-1] == '-' {
		return fmt.Errorf("skill name %q cannot start or end with a hyphen", name)
	}
	return nil
}

// filepathBase is a simple base equivalent that doesn't import path/filepath
// to avoid the import (we already use it for the type).
func filepathBase(p string) string {
	if idx := strings.LastIndex(p, "/"); idx >= 0 {
		return p[idx+1:]
	}
	return p
}
