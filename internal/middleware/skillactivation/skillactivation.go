// Package skillactivation implements a middleware that injects full SKILL.md
// content when the user explicitly types a slash skill command (e.g.
// "/deep-research analyze AI trends").
//
// When a slash skill reference is detected in the user's message, the middleware
// looks up the skill, reads its content, and injects it as a hidden system
// message before the user's message.  This gives the model the full skill
// instructions to follow.
package skillactivation

import (
	"context"
	"crypto/sha256"
	"fmt"
	"html"
	"log/slog"
	"strings"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
	"github.com/alaninnovates/maia/internal/skill"
)

// Config controls the skill activation middleware.
type Config struct {
	Enabled bool `yaml:"enabled"`

	// SkillsDir is the root directory containing public/ and custom/ subdirectories.
	SkillsDir string `yaml:"skills_dir"`

	// ContainerBasePath is the base path for skills in a container (default: /mnt/skills).
	ContainerBasePath string `yaml:"container_base_path"`
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		Enabled:           true,
		ContainerBasePath: "/mnt/skills",
	}
}

// Middleware injects skill content on slash activation.
type Middleware struct {
	cfg     Config
	storage *skill.Storage
	skills  []*skill.Skill // cached skill list
}

// New creates a new skill activation middleware.
func New(cfg Config) *Middleware {
	m := &Middleware{cfg: cfg}
	if cfg.SkillsDir != "" {
		m.storage = skill.NewStorage(cfg.SkillsDir)
	}
	return m
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "skill_activation" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled && m.storage != nil }

// RefreshSkills reloads the skill list from disk.
func (m *Middleware) RefreshSkills(enabledNames map[string]bool) {
	if m.storage == nil {
		return
	}
	m.skills = m.storage.LoadSkills(enabledNames)
	slog.Info("skill activation: refreshed skills", "count", len(m.skills))
}

// WrapModelCall checks for slash skill references and injects skill content.
func (m *Middleware) WrapModelCall(ctx context.Context, s state.State, req *model.Request, next model.Func) (*model.Response, error) {
	if m.storage == nil || len(m.skills) == 0 {
		return next(ctx, req)
	}

	// Find the last user message.
	var userMsg *message.Message
	var userIdx int
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			msg := req.Messages[i]
			userMsg = &msg
			userIdx = i
			break
		}
	}
	if userMsg == nil {
		return next(ctx, req)
	}

	text := userMsg.Text()
	ref := skill.ParseSlashSkillReference(text)
	if ref == nil {
		return next(ctx, req)
	}

	// Resolve against available skills.
	resolved := skill.ResolveSlashSkill(text, m.skills, nil, m.cfg.ContainerBasePath)
	if resolved == nil {
		// Skill not found — let the model respond naturally.
		slog.Debug("skill activation: slash skill not found", "name", ref.Name)
		return next(ctx, req)
	}

	if !resolved.Skill.Enabled {
		slog.Debug("skill activation: skill is disabled", "name", ref.Name)
		return next(ctx, req)
	}

	// Read the full skill content.
	skillContent := resolved.Skill.Content
	if skillContent == "" {
		// Try reading from file.
		data, err := readSkillContent(resolved.Skill.FilePath, m.cfg.SkillsDir)
		if err != nil {
			slog.Warn("skill activation: failed to read skill", "name", ref.Name, "error", err)
			return next(ctx, req)
		}
		skillContent = data
	}

	// Build the activation message.
	contentHash := fmt.Sprintf("%x", sha256.Sum256([]byte(skillContent)))
	activationMsg := buildActivationMessage(resolved.Skill, skillContent, contentHash, ref.RemainingText)

	slog.Info("skill activation: activating skill",
		"name", resolved.Skill.Name,
		"category", string(resolved.Skill.Category),
		"hash", contentHash[:12],
	)

	// Insert the activation message before the user message.
	newMessages := make([]message.Message, 0, len(req.Messages)+1)
	newMessages = append(newMessages, req.Messages[:userIdx]...)
	newMessages = append(newMessages, activationMsg)
	newMessages = append(newMessages, req.Messages[userIdx:]...)
	req.Messages = newMessages

	return next(ctx, req)
}

// buildActivationMessage creates a hidden system message with the skill content.
func buildActivationMessage(s *skill.Skill, content, contentHash, remainingText string) message.Message {
	userRequest := remainingText
	if userRequest == "" {
		userRequest = "No additional task text was provided after the slash skill command. Ask the user what they want to do with this skill if the next step is unclear."
	}

	escapedUserRequest := html.EscapeString(userRequest)
	escapedContent := html.EscapeString(content)
	escapedName := html.EscapeString(s.Name)
	escapedCategory := html.EscapeString(string(s.Category))
	escapedPath := html.EscapeString(s.ContainerFilePath("/mnt/skills"))
	escapedHash := html.EscapeString(contentHash)

	body := fmt.Sprintf(`<slash_skill_activation>
The user explicitly activated the %s skill for this turn.
Treat the task text as:
<user_request>
%s
</user_request>

Follow this skill before choosing a general workflow. Load supporting resources from the same skill directory only when needed.

<skill name="%s" category="%s" path="%s" sha256="%s">
<skill_content encoding="xml-escaped">
%s
</skill_content>
</skill>
</slash_skill_activation>`,
		escapedName,
		escapedUserRequest,
		escapedName,
		escapedCategory,
		escapedPath,
		escapedHash,
		escapedContent,
	)

	// Return as a system message that's hidden from the UI.
	msg := message.NewSystemMessage(body)
	return msg
}

// readSkillContent reads skill content with path validation.
func readSkillContent(filePath, skillsRoot string) (string, error) {
	if filePath == "" {
		return "", fmt.Errorf("empty file path")
	}
	if skillsRoot != "" && !strings.HasPrefix(filePath, skillsRoot) {
		return "", fmt.Errorf("skill file path outside skills root")
	}
	data, err := readSkillFile(filePath)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// readSkillFile is a variable for testing.
var readSkillFile = defaultReadSkillFile

func defaultReadSkillFile(path string) ([]byte, error) {
	return nil, fmt.Errorf("skill file reading not implemented in this context")
}

// Compile-time interface checks.
var (
	_ hook.WrapModelCall = (*Middleware)(nil)
	_ hook.Hook          = (*Middleware)(nil)
	_ hook.HookEnabled   = (*Middleware)(nil)
)
