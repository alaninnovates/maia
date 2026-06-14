// Package subagent implements task delegation to isolated sub-agents.
//
// The lead agent can use the "delegate_task" tool to hand off a task to a
// sub-agent that runs in its own context with its own system prompt and tool
// set.  The sub-agent executes synchronously within the same process, then
// returns its final result to the lead agent.
//
// Sub-agents cannot themselves delegate tasks (preventing infinite recursion).
// Each sub-agent type defines its own system prompt, allowed tools, and
// configuration.
//
// This is a simplified  The Python
// version uses background threads and async polling for live streaming;
// this version runs synchronously and returns the final result.
package subagent

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
	"github.com/alaninnovates/maia/internal/tool"
)

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

// Status represents the execution status of a sub-agent.
type Status string

const (
	StatusPending   Status = "pending"
	StatusRunning   Status = "running"
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"
	StatusTimedOut  Status = "timed_out"
)

// Config defines a sub-agent type.
type Config struct {
	// Name is the unique identifier for this sub-agent type.
	Name string `yaml:"name" json:"name"`

	// Description explains when the lead agent should delegate to this sub-agent.
	Description string `yaml:"description" json:"description"`

	// SystemPrompt is the system prompt for the sub-agent.
	SystemPrompt string `yaml:"system_prompt" json:"system_prompt"`

	// AllowedTools lists tool names the sub-agent may use. Nil = all tools.
	AllowedTools []string `yaml:"allowed_tools" json:"allowed_tools,omitempty"`

	// DisallowedTools lists tool names the sub-agent may NOT use.
	DisallowedTools []string `yaml:"disallowed_tools" json:"disallowed_tools,omitempty"`

	// Model overrides the model name. "inherit" = use parent's model.
	Model string `yaml:"model" json:"model"`

	// MaxTurns limits the sub-agent's ReAct loop.
	MaxTurns int `yaml:"max_turns" json:"max_turns"`

	// TimeoutSeconds limits execution time.
	TimeoutSeconds int `yaml:"timeout_seconds" json:"timeout_seconds"`
}

// AgentRunner is the interface for running an agent.  This breaks the import
// cycle: the subagent package defines the interface, and the agent package
// provides the concrete implementation.
type AgentRunner interface {
	// Run executes the agent loop and returns the final state.
	Run(ctx context.Context, s state.State) (state.State, error)
}

// Result holds the outcome of a sub-agent execution.
type Result struct {
	TaskID  string
	Status  Status
	Output  string // Final text response from the sub-agent
	Error   string // Error message if failed
	Usage   model.Usage
}

// Executor runs a sub-agent task.
type Executor struct {
	provider model.Provider
	tools    *tool.Registry
	hooks    hook.List
	configs  map[string]Config // registered sub-agent types
	newAgent func(provider model.Provider, tools *tool.Registry, hooks hook.List, cfg AgentConfig) AgentRunner
}

// AgentConfig holds the configuration for creating a sub-agent.
type AgentConfig struct {
	MaxIterations int
	SystemPrompt  string
	ModelName     string
}

// NewExecutor creates a new sub-agent executor.
// The newAgent function is used to create agents for sub-agent execution.
// If nil, a default no-op factory is used (delegate_task will fail gracefully).
func NewExecutor(provider model.Provider, tools *tool.Registry, hooks hook.List, newAgent func(provider model.Provider, tools *tool.Registry, hooks hook.List, cfg AgentConfig) AgentRunner) *Executor {
	if newAgent == nil {
		newAgent = func(model.Provider, *tool.Registry, hook.List, AgentConfig) AgentRunner {
			return nil // will be caught in Execute
		}
	}
	e := &Executor{
		provider: provider,
		tools:    tools,
		hooks:    hooks,
		configs:  DefaultConfigs(),
		newAgent: newAgent,
	}
	return e
}

// ---------------------------------------------------------------------------
// Built-in sub-agent types
// ---------------------------------------------------------------------------

// DefaultConfigs returns the built-in sub-agent configurations.
func DefaultConfigs() map[string]Config {
	return map[string]Config{
		"general-purpose": {
			Name:          "general-purpose",
			Description:   "A capable agent for complex, multi-step tasks that require both exploration and action. Use when the task requires complex reasoning, multiple dependent steps, or would benefit from isolated context.",
			SystemPrompt:  generalPurposePrompt,
			Model:         "inherit",
			MaxTurns:      50,
			TimeoutSeconds: 300,
		},
		"bash": {
			Name:          "bash",
			Description:   "Command execution specialist for running bash commands. Use for tasks that primarily involve shell operations.",
			SystemPrompt:  bashPrompt,
			AllowedTools:  []string{"shell"},
			Model:         "inherit",
			MaxTurns:      20,
			TimeoutSeconds: 120,
		},
	}
}

// GetConfig returns the configuration for a sub-agent type, or nil if unknown.
func (e *Executor) GetConfig(name string) *Config {
	cfg, ok := e.configs[name]
	if !ok {
		return nil
	}
	return &cfg
}

// AvailableNames returns the names of all registered sub-agent types.
func (e *Executor) AvailableNames() []string {
	names := make([]string, 0, len(e.configs))
	for name := range e.configs {
		names = append(names, name)
	}
	return names
}

// RegisterConfig adds or overrides a sub-agent configuration.
func (e *Executor) RegisterConfig(cfg Config) {
	e.configs[cfg.Name] = cfg
}

// ---------------------------------------------------------------------------
// Execution
// ---------------------------------------------------------------------------

// Execute runs a sub-agent task synchronously and returns the result.
func (e *Executor) Execute(ctx context.Context, subagentType, prompt, parentModel string) Result {
	cfg := e.GetConfig(subagentType)
	if cfg == nil {
		available := strings.Join(e.AvailableNames(), ", ")
		return Result{
			Status: StatusFailed,
			Error:  fmt.Sprintf("Unknown subagent type '%s'. Available: %s", subagentType, available),
		}
	}

	// Resolve model name.
	modelName := cfg.Model
	if modelName == "inherit" || modelName == "" {
		modelName = parentModel
	}

	// Build tool set — filter based on allowed/disallowed.
	subTools := e.buildToolSet(cfg)

	// Create a new agent for the sub-agent using the factory.
	subAgent := e.newAgent(e.provider, subTools, nil, AgentConfig{
		MaxIterations: cfg.MaxTurns,
		SystemPrompt:  cfg.SystemPrompt,
		ModelName:     modelName,
	})
	if subAgent == nil {
		return Result{
			Status: StatusFailed,
			Error:  "Sub-agent execution is not available",
		}
	}

	// Build initial state with the prompt as a user message.
	s := state.State{
		Messages: []message.Message{message.NewUserMessage(prompt)},
	}

	// Apply timeout.
	timeout := time.Duration(cfg.TimeoutSeconds) * time.Second
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	slog.Info("subagent: starting execution",
		"type", subagentType,
		"model", modelName,
		"max_turns", cfg.MaxTurns,
		"timeout", cfg.TimeoutSeconds,
	)

	// Run the agent.
	finalState, err := subAgent.Run(ctx, s)
	if err != nil {
		slog.Error("subagent: execution failed",
			"type", subagentType,
			"error", err,
		)
		if ctx.Err() == context.DeadlineExceeded {
			return Result{
				Status: StatusTimedOut,
				Error:  fmt.Sprintf("Sub-agent timed out after %d seconds", cfg.TimeoutSeconds),
			}
		}
		return Result{
			Status: StatusFailed,
			Error:  fmt.Sprintf("Sub-agent error: %s", err.Error()),
		}
	}

	// Extract the final assistant response and accumulated token usage.
	output := ""
	var totalUsage model.Usage
	if lastMsg := finalState.LastMessage(); lastMsg != nil && lastMsg.Role == "assistant" {
		output = lastMsg.Text()
	}
	if finalState.Private != nil {
		if u, ok := finalState.Private["token_usage_total"].(*model.Usage); ok {
			totalUsage = *u
		}
	}

	slog.Info("subagent: execution completed",
		"type", subagentType,
		"output_len", len(output),
		"input_tokens", totalUsage.InputTokens,
		"output_tokens", totalUsage.OutputTokens,
	)

	return Result{
		Status: StatusCompleted,
		Output: output,
		Usage:  totalUsage,
	}
}

// buildToolSet creates a filtered tool registry for the sub-agent.
func (e *Executor) buildToolSet(cfg *Config) *tool.Registry {
	subTools := tool.NewRegistry()

	for _, t := range e.tools.List() {
		name := t.Name()

		// Never include delegate_task in sub-agents (prevent nesting).
		if name == "delegate_task" {
			continue
		}
		// Never include write_todos in sub-agents (todo tracking is lead-agent only).
		if name == "write_todos" {
			continue
		}

		// Check disallowed list.
		if cfg.DisallowedTools != nil {
			disallowed := false
			for _, d := range cfg.DisallowedTools {
				if d == name {
					disallowed = true
					break
				}
			}
			if disallowed {
				continue
			}
		}

		// Check allowed list.
		if cfg.AllowedTools != nil {
			allowed := false
			for _, a := range cfg.AllowedTools {
				if a == name {
					allowed = true
					break
				}
			}
			if !allowed {
				continue
			}
		}

		subTools.Register(t)
	}

	return subTools
}

// ---------------------------------------------------------------------------
// DelegateTask tool definition
// ---------------------------------------------------------------------------

// DelegateTaskToolDef returns the tool definition for the delegate_task tool.
func DelegateTaskToolDef() model.ToolDef {
	return model.ToolDef{
		Name:        "delegate_task",
		Description: delegateTaskDescription,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"description": map[string]any{
					"type":        "string",
					"description": "A short (3-5 word) description of the task for logging/display. ALWAYS PROVIDE THIS PARAMETER FIRST.",
				},
				"prompt": map[string]any{
					"type":        "string",
					"description": "The task description for the subagent. Be specific and clear about what needs to be done. ALWAYS PROVIDE THIS PARAMETER SECOND.",
				},
				"subagent_type": map[string]any{
					"type":        "string",
					"description": "The type of subagent to use. Available types: 'general-purpose' for complex multi-step tasks, 'bash' for command execution. ALWAYS PROVIDE THIS PARAMETER THIRD.",
					"enum":        []string{"general-purpose", "bash"},
				},
			},
			"required": []string{"description", "prompt", "subagent_type"},
		},
	}
}

// ---------------------------------------------------------------------------
// Prompts
// ---------------------------------------------------------------------------

const generalPurposePrompt = `You are a general-purpose sub-agent. Your job is to complete the task assigned to you thoroughly and efficiently.

Guidelines:
- Focus on completing the assigned task end-to-end
- Use tools as needed to accomplish your goals
- Be thorough but concise in your responses
- If you encounter errors, try to resolve them
- Report back with a clear summary of what you did and the results

You are operating in an isolated context — you cannot delegate tasks to other agents.`

const bashPrompt = `You are a command execution specialist. Your job is to run shell commands to accomplish the assigned task.

Guidelines:
- Run commands carefully, checking for errors
- Use appropriate flags for non-interactive execution
- Pipe commands together when needed
- Report the output clearly

You are operating in an isolated context — you cannot delegate tasks to other agents.`

const delegateTaskDescription = `Delegate a task to a specialized subagent that runs in its own context.

Subagents help you:
- Preserve context by keeping exploration and implementation separate
- Handle complex multi-step tasks autonomously
- Execute commands or operations in isolated contexts

Built-in subagent types:
- **general-purpose**: A capable agent for complex, multi-step tasks that require both exploration and action. Use when the task requires complex reasoning, multiple dependent steps, or would benefit from isolated context.
- **bash**: Command execution specialist for running bash commands. Use for tasks that primarily involve shell operations.

When to use this tool:
- Complex tasks requiring multiple steps or tools
- Tasks that produce verbose output
- When you want to isolate context from the main conversation
- Parallel research or exploration tasks

When NOT to use this tool:
- Simple, single-step operations (use tools directly)
- Tasks requiring user interaction or clarification`
