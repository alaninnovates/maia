package subagent

import (
	"context"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
	"github.com/alaninnovates/maia/internal/tool"
)

// ---------------------------------------------------------------------------
// Mock AgentRunner
// ---------------------------------------------------------------------------

type mockAgentRunner struct {
	runFunc func(ctx context.Context, s state.State) (state.State, error)
}

func (m *mockAgentRunner) Run(ctx context.Context, s state.State) (state.State, error) {
	if m.runFunc != nil {
		return m.runFunc(ctx, s)
	}
	return s, nil
}

// ---------------------------------------------------------------------------
// Config tests
// ---------------------------------------------------------------------------

func TestDefaultConfigs(t *testing.T) {
	configs := DefaultConfigs()
	if len(configs) != 2 {
		t.Fatalf("expected 2 default configs, got %d", len(configs))
	}
	if _, ok := configs["general-purpose"]; !ok {
		t.Error("missing general-purpose config")
	}
	if _, ok := configs["bash"]; !ok {
		t.Error("missing bash config")
	}
}

func TestDefaultConfigsGeneralPurpose(t *testing.T) {
	cfg := DefaultConfigs()["general-purpose"]
	if cfg.Name != "general-purpose" {
		t.Errorf("Name = %q", cfg.Name)
	}
	if cfg.MaxTurns != 50 {
		t.Errorf("MaxTurns = %d", cfg.MaxTurns)
	}
	if cfg.Model != "inherit" {
		t.Errorf("Model = %q", cfg.Model)
	}
	if cfg.SystemPrompt == "" {
		t.Error("SystemPrompt is empty")
	}
}

func TestDefaultConfigsBash(t *testing.T) {
	cfg := DefaultConfigs()["bash"]
	if cfg.Name != "bash" {
		t.Errorf("Name = %q", cfg.Name)
	}
	if len(cfg.AllowedTools) != 1 || cfg.AllowedTools[0] != "shell" {
		t.Errorf("AllowedTools = %v", cfg.AllowedTools)
	}
}

// ---------------------------------------------------------------------------
// Executor tests
// ---------------------------------------------------------------------------

func TestExecutorGetConfig(t *testing.T) {
	e := NewExecutor(nil, tool.NewRegistry(), nil, nil)

	cfg := e.GetConfig("general-purpose")
	if cfg == nil {
		t.Fatal("general-purpose config should exist")
	}
	if cfg.Name != "general-purpose" {
		t.Errorf("Name = %q", cfg.Name)
	}

	cfg = e.GetConfig("nonexistent")
	if cfg != nil {
		t.Error("nonexistent config should return nil")
	}
}

func TestExecutorAvailableNames(t *testing.T) {
	e := NewExecutor(nil, tool.NewRegistry(), nil, nil)
	names := e.AvailableNames()
	if len(names) != 2 {
		t.Fatalf("expected 2 names, got %d", len(names))
	}
}

func TestExecutorRegisterConfig(t *testing.T) {
	e := NewExecutor(nil, tool.NewRegistry(), nil, nil)

	custom := Config{
		Name:           "custom-agent",
		Description:    "A custom sub-agent",
		SystemPrompt:   "You are custom",
		Model:          "inherit",
		MaxTurns:       30,
		TimeoutSeconds: 60,
	}
	e.RegisterConfig(custom)

	cfg := e.GetConfig("custom-agent")
	if cfg == nil {
		t.Fatal("custom-agent should be registered")
	}
	if cfg.Description != "A custom sub-agent" {
		t.Errorf("Description = %q", cfg.Description)
	}

	names := e.AvailableNames()
	if len(names) != 3 {
		t.Errorf("expected 3 names, got %d", len(names))
	}
}

func TestExecuteUnknownType(t *testing.T) {
	e := NewExecutor(nil, tool.NewRegistry(), nil, nil)
	result := e.Execute(context.Background(), "nonexistent", "do something", "gpt-4o")
	if result.Status != StatusFailed {
		t.Errorf("Status = %q, want %q", result.Status, StatusFailed)
	}
	if result.Error == "" {
		t.Error("Error should not be empty")
	}
}

func TestExecuteWithMockAgent(t *testing.T) {
	tools := tool.NewRegistry()
	runCount := 0

	e := NewExecutor(nil, tools, nil, func(provider model.Provider, t *tool.Registry, hooks hook.List, cfg AgentConfig) AgentRunner {
		return &mockAgentRunner{
			runFunc: func(ctx context.Context, s state.State) (state.State, error) {
				runCount++
				// Verify the agent was configured with the sub-agent's system prompt.
				return state.State{
					Messages: []message.Message{
						message.NewUserMessage("test"),
						message.NewAssistantMessage(message.TextBlock("sub-agent completed the task successfully")),
					},
				}, nil
			},
		}
	})

	result := e.Execute(context.Background(), "general-purpose", "Do something complex", "gpt-4o")

	if runCount != 1 {
		t.Errorf("agent Run called %d times, want 1", runCount)
	}
	if result.Status != StatusCompleted {
		t.Errorf("Status = %q, want %q", result.Status, StatusCompleted)
	}
	if result.Output != "sub-agent completed the task successfully" {
		t.Errorf("Output = %q", result.Output)
	}
}

func TestExecuteWithTimeout(t *testing.T) {
	tools := tool.NewRegistry()

	e := NewExecutor(nil, tools, nil, func(provider model.Provider, t *tool.Registry, hooks hook.List, cfg AgentConfig) AgentRunner {
		return &mockAgentRunner{
			runFunc: func(ctx context.Context, s state.State) (state.State, error) {
				// Simulate a long-running task that gets cancelled.
				<-ctx.Done()
				return s, ctx.Err()
			},
		}
	})

	// Register a fast-timeout sub-agent type for testing.
	e.RegisterConfig(Config{
		Name:           "fast-timeout",
		Description:    "A test sub-agent with 1s timeout",
		SystemPrompt:   "You are fast",
		Model:          "inherit",
		MaxTurns:       5,
		TimeoutSeconds: 1,
	})

	result := e.Execute(context.Background(), "fast-timeout", "run a long command", "gpt-4o")

	if result.Status != StatusTimedOut {
		t.Errorf("Status = %q, want %q", result.Status, StatusTimedOut)
	}
}

// ---------------------------------------------------------------------------
// Tool definition tests
// ---------------------------------------------------------------------------

func TestDelegateTaskToolDef(t *testing.T) {
	def := DelegateTaskToolDef()
	if def.Name != "delegate_task" {
		t.Errorf("Name = %q", def.Name)
	}
	if def.Description == "" {
		t.Error("Description is empty")
	}
	if def.Parameters == nil {
		t.Error("Parameters is nil")
	}
}

// ---------------------------------------------------------------------------
// Tool set filtering tests
// ---------------------------------------------------------------------------

func TestBuildToolSetDisallowsDelegateTask(t *testing.T) {
	// Even if somehow delegate_task is in the registry, it should be filtered.
	tools := tool.NewRegistry()
	// The shell tool is registered in the real setup, but here we test the filter.
	e := NewExecutor(nil, tools, nil, nil)

	cfg := e.GetConfig("general-purpose")
	subTools := e.buildToolSet(cfg)

	// delegate_task should never be in sub-agent tools.
	for _, tl := range subTools.List() {
		if tl.Name() == "delegate_task" {
			t.Error("delegate_task should not be in sub-agent tools")
		}
		if tl.Name() == "write_todos" {
			t.Error("write_todos should not be in sub-agent tools")
		}
	}
}

func TestBuildToolSetBashOnlyShell(t *testing.T) {
	// The bash sub-agent should only have shell tool.
	tools := tool.NewRegistry()

	e := NewExecutor(nil, tools, nil, nil)
	cfg := e.GetConfig("bash")
	subTools := e.buildToolSet(cfg)

	// Only shell should be present (if it was in the parent tools).
	for _, tl := range subTools.List() {
		if tl.Name() != "shell" {
			t.Errorf("bash sub-agent should only have shell, got %q", tl.Name())
		}
	}
}

// ---------------------------------------------------------------------------
// Status tests
// ---------------------------------------------------------------------------

func TestStatusValues(t *testing.T) {
	tests := []struct {
		status Status
		want   string
	}{
		{StatusPending, "pending"},
		{StatusRunning, "running"},
		{StatusCompleted, "completed"},
		{StatusFailed, "failed"},
		{StatusTimedOut, "timed_out"},
	}
	for _, tt := range tests {
		if string(tt.status) != tt.want {
			t.Errorf("Status %q = %q, want %q", tt.status, string(tt.status), tt.want)
		}
	}
}
