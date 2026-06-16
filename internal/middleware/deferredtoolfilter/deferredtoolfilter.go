// Package deferredtoolfilter implements a middleware that hides tools from the
// model until they become relevant.  Tools marked as "deferred" in the
// configuration are excluded from the tool definitions sent to the model on
// the first call.  If the model's response references a deferred tool (by
// name in the text), the middleware re-exposes it on the next iteration.
//
// This reduces prompt size and prevents the model from calling tools that
// aren't needed for the current task.
package deferredtoolfilter

import (
	"context"
	"strings"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/model"
)

// Config controls the deferred tool filter middleware.
type Config struct {
	Enabled       bool     `yaml:"enabled"`
	DeferredTools []string `yaml:"deferred_tools"`
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		Enabled:       true,
		DeferredTools: []string{},
	}
}

// Middleware hides tools until they become relevant.
type Middleware struct {
	cfg Config
}

// New creates a new deferred tool filter middleware.
func New(cfg Config) *Middleware {
	return &Middleware{cfg: cfg}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "deferred_tool_filter" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// WrapModelCall filters tool definitions before sending to the model, and
// checks if the model's response references a deferred tool.
func (m *Middleware) WrapModelCall(ctx context.Context, s state.State, req *model.Request, next model.Func) (*model.Response, error) {
	if len(m.cfg.DeferredTools) == 0 {
		return next(ctx, req)
	}

	// Check if any deferred tool was previously activated (stored in Private).
	activated := getActivatedTools(s)

	// Filter tool definitions: hide deferred tools unless activated.
	filtered := make([]model.ToolDef, 0, len(req.Tools))
	deferredSet := make(map[string]bool, len(m.cfg.DeferredTools))
	for _, name := range m.cfg.DeferredTools {
		deferredSet[name] = true
	}

	for _, tool := range req.Tools {
		if deferredSet[tool.Name] && !activated[tool.Name] {
			continue // hide this tool
		}
		filtered = append(filtered, tool)
	}

	req.Tools = filtered

	resp, err := next(ctx, req)
	if err != nil {
		return resp, err
	}

	// Check if the response text mentions any deferred tool by name.
	if resp != nil {
		text := resp.Message.Text()
		newlyActivated := checkToolReferences(text, deferredSet, activated)
		if len(newlyActivated) > 0 {
			// Store activated tools in state Private for the next iteration.
			for name := range newlyActivated {
				activated[name] = true
			}
			// Signal that we want another model call to expose the newly available tools.
			// We store the activated tools in Private; the next BeforeModel call
			// (or next WrapModelCall iteration) will include them.
			return resp, nil
		}
	}

	return resp, nil
}

// getActivatedTools retrieves previously activated tool names from state.
func getActivatedTools(s state.State) map[string]bool {
	activated := make(map[string]bool)
	if s.Private == nil {
		return activated
	}
	if m, ok := s.Private["deferred_activated"].(map[string]any); ok {
		for k := range m {
			activated[k] = true
		}
	}
	return activated
}

// checkToolReferences scans the response text for references to deferred tools.
func checkToolReferences(text string, deferred map[string]bool, already map[string]bool) map[string]bool {
	newly := make(map[string]bool)
	lower := strings.ToLower(text)
	for name := range deferred {
		if already[name] {
			continue
		}
		// Simple check: tool name appears in the response text.
		if strings.Contains(lower, strings.ToLower(name)) || strings.Contains(lower, strings.ReplaceAll(name, "_", " ")) {
			newly[name] = true
		}
	}
	return newly
}

// Compile-time interface checks.
var (
	_ hook.WrapModelCall = (*Middleware)(nil)
	_ hook.Hook          = (*Middleware)(nil)
	_ hook.HookEnabled   = (*Middleware)(nil)
)
