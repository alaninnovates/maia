package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
	"github.com/alaninnovates/maia/internal/skill"
)

// SkillManageTool lets the agent list, search, inspect, create, update, and
// delete skills.  Create, update, and delete only work on custom skills —
// public (built-in) skills are read-only.
type SkillManageTool struct {
	storage      *skill.Storage
	enabledNames map[string]bool
}

// SkillManageConfig configures the skill manage tool.
type SkillManageConfig struct {
	Enabled      bool
	SkillsDir    string
	EnabledNames []string
}

// NewSkillManageTool creates a new skill management tool.
func NewSkillManageTool(cfg SkillManageConfig) *SkillManageTool {
	enabledNames := make(map[string]bool, len(cfg.EnabledNames))
	for _, n := range cfg.EnabledNames {
		enabledNames[n] = true
	}

	var storage *skill.Storage
	if cfg.SkillsDir != "" {
		storage = skill.NewStorage(cfg.SkillsDir)
	}

	return &SkillManageTool{
		storage:      storage,
		enabledNames: enabledNames,
	}
}

// Name implements tool.Tool.
func (t *SkillManageTool) Name() string { return "skill_manage" }

// Description implements tool.Tool.
func (t *SkillManageTool) Description() string {
	return "List, search, inspect, create, update, and delete agent skills. " +
		"Skills extend the agent's capabilities with specialized knowledge and workflows. " +
		"Create, update, and delete only work on custom skills (public skills are read-only). " +
		"Use 'create' to write a new skill, 'update' to improve an existing one, or 'delete' to remove one."
}

// Definition implements tool.Tool.
func (t *SkillManageTool) Definition() model.ToolDef {
	return model.ToolDef{
		Name:        "skill_manage",
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type":        "string",
					"enum":        []string{"list", "search", "info", "create", "update", "delete"},
					"description": "Action: 'list' all skills, 'search' by keyword, 'info' for details, 'create' a new custom skill, 'update' an existing custom skill, or 'delete' a custom skill.",
				},
				"query": map[string]any{
					"type":        "string",
					"description": "Search query or skill name (for search/info/update/delete actions).",
				},
				"name": map[string]any{
					"type":        "string",
					"description": "Skill name for create/update actions. Must be lowercase alphanumeric with hyphens (e.g. 'my-workflow').",
				},
				"description": map[string]any{
					"type":        "string",
					"description": "Short description of the skill (for create/update actions).",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "Markdown content of the skill (for create/update actions). Should contain clear instructions for the agent.",
				},
			},
			"required": []string{"action"},
		},
	}
}

// Execute implements tool.Tool.
func (t *SkillManageTool) Execute(ctx context.Context, _ state.State, input any) (message.Message, error) {
	if t.storage == nil {
		return message.NewToolMessage("", "No skills directory configured.", false), nil
	}

	args, err := toMapAny(input)
	if err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error parsing arguments: %v", err), true), nil
	}

	action, _ := args["action"].(string)
	query, _ := args["query"].(string)
	name, _ := args["name"].(string)
	desc, _ := args["description"].(string)
	content, _ := args["content"].(string)

	skills := t.storage.LoadSkills(t.enabledNames)

	switch action {
	case "list":
		return t.listSkills(skills)
	case "search":
		return t.searchSkills(skills, query)
	case "info":
		return t.skillInfo(skills, query)
	case "create":
		return t.createSkill(name, desc, content)
	case "update":
		return t.updateSkill(name, desc, content)
	case "delete":
		return t.deleteSkill(name)
	default:
		return message.NewToolMessage("", fmt.Sprintf("Unknown action %q. Use list, search, info, create, update, or delete.", action), true), nil
	}
}

func (t *SkillManageTool) listSkills(skills []*skill.Skill) (message.Message, error) {
	if len(skills) == 0 {
		return message.NewToolMessage("", "No skills available.", false), nil
	}

	type skillEntry struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Category    string `json:"category"`
		Enabled     bool   `json:"enabled"`
	}

	entries := make([]skillEntry, len(skills))
	for i, s := range skills {
		entries[i] = skillEntry{
			Name:        s.Name,
			Description: s.Description,
			Category:    string(s.Category),
			Enabled:     s.Enabled,
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })

	data, _ := json.MarshalIndent(map[string]any{"skills": entries, "total": len(entries)}, "", "  ")
	return message.NewToolMessage("", string(data), false), nil
}

func (t *SkillManageTool) searchSkills(skills []*skill.Skill, query string) (message.Message, error) {
	if query == "" {
		return message.NewToolMessage("", "Error: query is required for search action.", true), nil
	}

	lower := strings.ToLower(query)
	var matches []*skill.Skill
	for _, s := range skills {
		if strings.Contains(strings.ToLower(s.Name), lower) ||
			strings.Contains(strings.ToLower(s.Description), lower) {
			matches = append(matches, s)
		}
	}

	if len(matches) == 0 {
		return message.NewToolMessage("", fmt.Sprintf("No skills matching %q.", query), false), nil
	}

	type skillEntry struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Category    string `json:"category"`
	}

	entries := make([]skillEntry, len(matches))
	for i, s := range matches {
		entries[i] = skillEntry{Name: s.Name, Description: s.Description, Category: string(s.Category)}
	}

	data, _ := json.MarshalIndent(map[string]any{"skills": entries, "total": len(entries)}, "", "  ")
	return message.NewToolMessage("", string(data), false), nil
}

func (t *SkillManageTool) skillInfo(skills []*skill.Skill, name string) (message.Message, error) {
	if name == "" {
		return message.NewToolMessage("", "Error: query (skill name) is required for info action.", true), nil
	}

	for _, s := range skills {
		if s.Name == name {
			data, _ := json.MarshalIndent(map[string]any{
				"name":         s.Name,
				"description":  s.Description,
				"category":     string(s.Category),
				"enabled":      s.Enabled,
				"license":      s.License,
				"allowed_tools": s.AllowedTools,
			}, "", "  ")
			return message.NewToolMessage("", string(data), false), nil
		}
	}

	return message.NewToolMessage("", fmt.Sprintf("Skill %q not found.", name), false), nil
}

// createSkill creates a new custom skill.
func (t *SkillManageTool) createSkill(name, description, content string) (message.Message, error) {
	if name == "" {
		return message.NewToolMessage("", "Error: name is required for create action.", true), nil
	}
	if description == "" {
		return message.NewToolMessage("", "Error: description is required for create action.", true), nil
	}
	if content == "" {
		return message.NewToolMessage("", "Error: content is required for create action.", true), nil
	}

	// Check if skill already exists in any category.
	skills := t.storage.LoadSkills(nil)
	for _, s := range skills {
		if s.Name == name {
			return message.NewToolMessage("", fmt.Sprintf("Error: skill %q already exists (category: %s). Use 'update' action to modify it.", name, s.Category), true), nil
		}
	}

	if err := t.storage.InstallSkill(name, description, content); err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error creating skill: %v", err), true), nil
	}

	data, _ := json.MarshalIndent(map[string]any{
		"status":     "created",
		"name":       name,
		"category":   "custom",
		"description": description,
	}, "", "  ")
	return message.NewToolMessage("", string(data), false), nil
}

// updateSkill updates an existing custom skill's description and/or content.
func (t *SkillManageTool) updateSkill(name, description, content string) (message.Message, error) {
	if name == "" {
		return message.NewToolMessage("", "Error: name is required for update action.", true), nil
	}

	// Find the existing skill.
	skills := t.storage.LoadSkills(nil)
	var existing *skill.Skill
	for _, s := range skills {
		if s.Name == name {
			existing = s
			break
		}
	}
	if existing == nil {
		return message.NewToolMessage("", fmt.Sprintf("Error: skill %q not found.", name), true), nil
	}
	if existing.Category == skill.CategoryPublic {
		return message.NewToolMessage("", fmt.Sprintf("Error: cannot update public skill %q. Only custom skills can be modified.", name), true), nil
	}

	// Use existing values if not provided.
	if description == "" {
		description = existing.Description
	}
	if content == "" {
		content = existing.Content
	}

	if err := t.storage.UpdateSkill(name, description, content); err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error updating skill: %v", err), true), nil
	}

	data, _ := json.MarshalIndent(map[string]any{
		"status":     "updated",
		"name":       name,
		"category":   "custom",
		"description": description,
	}, "", "  ")
	return message.NewToolMessage("", string(data), false), nil
}

// deleteSkill removes a custom skill.
func (t *SkillManageTool) deleteSkill(name string) (message.Message, error) {
	if name == "" {
		return message.NewToolMessage("", "Error: name is required for delete action.", true), nil
	}

	// Check if it's a public skill.
	skills := t.storage.LoadSkills(nil)
	for _, s := range skills {
		if s.Name == name && s.Category == skill.CategoryPublic {
			return message.NewToolMessage("", fmt.Sprintf("Error: cannot delete public skill %q. Only custom skills can be removed.", name), true), nil
		}
	}

	if err := t.storage.DeleteSkill(name); err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error deleting skill: %v", err), true), nil
	}

	data, _ := json.MarshalIndent(map[string]any{
		"status": "deleted",
		"name":   name,
	}, "", "  ")
	return message.NewToolMessage("", string(data), false), nil
}

// toMapAny is a local helper to convert input to map[string]any.
func toMapAny(input any) (map[string]any, error) {
	if m, ok := input.(map[string]any); ok {
		return m, nil
	}
	data, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return map[string]any{}, nil
	}
	return m, nil
}
