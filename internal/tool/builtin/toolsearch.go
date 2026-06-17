// Package builtin provides a tool_search tool that lets the agent discover
// available tools by description or keyword.  This is useful when the tool
// list is long or includes MCP tools with unfamiliar names.
package builtin

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
	"github.com/alaninnovates/maia/internal/tool"
)

// ToolSearchTool allows the agent to search for available tools.
type ToolSearchTool struct {
	registry *tool.Registry
}

// NewToolSearchTool creates a new tool search tool.
func NewToolSearchTool(registry *tool.Registry) *ToolSearchTool {
	return &ToolSearchTool{registry: registry}
}

func (t *ToolSearchTool) Name() string { return "tool_search" }

func (t *ToolSearchTool) Description() string {
	return "Search available tools by keyword or description. Use this when you're not sure which tool to use or want to discover tools that match a specific task."
}

func (t *ToolSearchTool) Definition() model.ToolDef {
	return model.ToolDef{
		Name:        "tool_search",
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "Search keywords describing what kind of tool you need (e.g. 'file', 'search', 'command').",
				},
			},
			"required": []string{"query"},
		},
	}
}

func (t *ToolSearchTool) Execute(ctx context.Context, _ state.State, input any) (message.Message, error) {
	params, ok := input.(map[string]any)
	if !ok {
		return message.NewToolMessage("", "Error: expected map input", true), nil
	}

	query, _ := params["query"].(string)
	if query == "" {
		return message.NewToolMessage("", "Error: query is required", true), nil
	}

	if t.registry == nil {
		return message.NewToolMessage("", "Error: tool registry not available", true), nil
	}

	// Search for matching tools.
	queryLower := strings.ToLower(query)
	tools := t.registry.List()

	type toolMatch struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Relevance   string `json:"relevance"` // "name" or "description"
	}

	var matches []toolMatch
	for _, tl := range tools {
		name := tl.Name()
		desc := tl.Definition().Description
		nameLower := strings.ToLower(name)
		descLower := strings.ToLower(desc)

		// Check name match (highest relevance).
		if strings.Contains(nameLower, queryLower) {
			matches = append(matches, toolMatch{
				Name:        name,
				Description: desc,
				Relevance:   "name",
			})
			continue
		}

		// Check description match.
		if strings.Contains(descLower, queryLower) {
			matches = append(matches, toolMatch{
				Name:        name,
				Description: desc,
				Relevance:   "description",
			})
			continue
		}

		// Check individual keywords.
		for _, kw := range strings.Fields(queryLower) {
			if strings.Contains(nameLower, kw) || strings.Contains(descLower, kw) {
				matches = append(matches, toolMatch{
					Name:        name,
					Description: desc,
					Relevance:   "keyword",
				})
				break
			}
		}
	}

	output := map[string]any{
		"query":  query,
		"total":  len(matches),
		"tools":  matches,
	}

	out, _ := json.MarshalIndent(output, "", "  ")
	return message.NewToolMessage("", string(out), false), nil
}
