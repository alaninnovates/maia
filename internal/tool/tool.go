// Package tool defines the Tool interface and the registry for managing tools.
//
// Tools are the agent's way of interacting with the outside world — reading
// files, running code, calling APIs.  Each tool declares a name, description,
// and input schema so that the model can decide when and how to call it.
package tool

import (
	"context"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// Tool is the interface that agent tools implement.
type Tool interface {
	// Name returns the tool's identifier (must be unique within the agent).
	Name() string

	// Description returns a human-readable description for the model.
	Description() string

	// Definition returns the tool definition for inclusion in model requests.
	Definition() model.ToolDef

	// Execute runs the tool with the given input and returns the result
	// as a message (typically a tool-result message).
	Execute(ctx context.Context, s state.State, input any) (message.Message, error)
}

// Func is an adapter that turns a function into a Tool.
// This is the most common way to define simple tools.
type Func struct {
	Fn         func(ctx context.Context, s state.State, input any) (message.Message, error)
	ToolName   string
	ToolDesc   string
	ToolParams any // JSON Schema for input parameters
}

// Name implements Tool.
func (f Func) Name() string { return f.ToolName }

// Description implements Tool.
func (f Func) Description() string { return f.ToolDesc }

// Definition implements Tool.
func (f Func) Definition() model.ToolDef {
	return model.ToolDef{
		Name:        f.ToolName,
		Description: f.ToolDesc,
		Parameters:  f.ToolParams,
	}
}

// Execute implements Tool.
func (f Func) Execute(ctx context.Context, s state.State, input any) (message.Message, error) {
	return f.Fn(ctx, s, input)
}

// Registry manages the set of tools available to an agent.
type Registry struct {
	tools map[string]Tool
	order []string // preserves registration order
}

// NewRegistry creates an empty tool registry.
func NewRegistry() *Registry {
	return &Registry{tools: make(map[string]Tool)}
}

// Register adds a tool to the registry.  Panics if a tool with the same
// name is already registered.
func (r *Registry) Register(t Tool) {
	if _, exists := r.tools[t.Name()]; exists {
		panic("tool already registered: " + t.Name())
	}
	r.tools[t.Name()] = t
	r.order = append(r.order, t.Name())
}

// Get returns a tool by name, or nil if not found.
func (r *Registry) Get(name string) Tool {
	return r.tools[name]
}

// List returns all registered tools in registration order.
func (r *Registry) List() []Tool {
	out := make([]Tool, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.tools[name])
	}
	return out
}

// Definitions returns the tool definitions for inclusion in a model request.
func (r *Registry) Definitions() []model.ToolDef {
	tools := r.List()
	defs := make([]model.ToolDef, len(tools))
	for i, t := range tools {
		defs[i] = t.Definition()
	}
	return defs
}
