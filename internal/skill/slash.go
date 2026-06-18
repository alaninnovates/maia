package skill

import (
	"regexp"
	"strings"
)

// ReservedSlashNames are slash commands reserved for system use.
var ReservedSlashNames = map[string]bool{
	"bootstrap": true,
	"help":      true,
	"memory":    true,
	"models":    true,
	"new":       true,
	"status":    true,
}

// slashSkillRe matches "/skill-name" at the start of a message.
var slashSkillRe = regexp.MustCompile(`^/([a-z0-9]+(?:-[a-z0-9]+)*)(?:\s+|$)`)

// SlashSkillReference represents a parsed slash-skill command.
type SlashSkillReference struct {
	Name          string // The skill name (without the leading /).
	RemainingText string // Text after the skill name.
}

// ParseSlashSkillReference parses strict "/skill-name task" syntax,
// returning nil if the text doesn't match or the name is reserved.
func ParseSlashSkillReference(text string) *SlashSkillReference {
	match := slashSkillRe.FindStringSubmatch(text)
	if match == nil {
		return nil
	}
	name := match[1]
	if ReservedSlashNames[name] {
		return nil
	}
	remaining := strings.TrimSpace(text[len(match[0]):])
	return &SlashSkillReference{
		Name:          name,
		RemainingText: remaining,
	}
}

// ResolveSlashSkill resolves a slash skill reference against available skills.
// Returns nil if the skill is not found or not enabled.
func ResolveSlashSkill(text string, skills []*Skill, availableSkills map[string]bool, containerBasePath string) *ResolvedSlashSkill {
	ref := ParseSlashSkillReference(text)
	if ref == nil {
		return nil
	}
	if availableSkills != nil && !availableSkills[ref.Name] {
		return nil
	}

	for _, s := range skills {
		if s.Name == ref.Name && s.Enabled {
			return &ResolvedSlashSkill{
				Skill:             s,
				RemainingText:     ref.RemainingText,
				ContainerFilePath: s.ContainerFilePath(containerBasePath),
			}
		}
	}
	return nil
}

// ResolvedSlashSkill is a slash skill resolved against enabled skills.
type ResolvedSlashSkill struct {
	Skill             *Skill
	RemainingText     string
	ContainerFilePath string
}
