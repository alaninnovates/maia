package builtin

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/alaninnovates/maia/internal/acp"
	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/config"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// ACPTool invokes external ACP-compatible agents and returns their response.
type ACPTool struct {
	agents      map[string]config.ACPAgentConfig
	workspaceDir string
}

// NewACPTool creates a new ACP tool with the given agent configurations.
func NewACPTool(cfg config.ACPConfig) *ACPTool {
	workspaceDir := cfg.WorkspaceDir
	if workspaceDir == "" {
		workspaceDir = ".maia/acp-workspace"
	}
	return &ACPTool{
		agents:       cfg.Agents,
		workspaceDir: workspaceDir,
	}
}

// Name implements tool.Tool.
func (t *ACPTool) Name() string { return "invoke_acp_agent" }

// Description implements tool.Tool.
func (t *ACPTool) Description() string {
	var agentLines []string
	for name, cfg := range t.agents {
		agentLines = append(agentLines, fmt.Sprintf("- %s: %s", name, cfg.Description))
	}
	agentList := strings.Join(agentLines, "\n")

	return "Invoke an external ACP-compatible agent and return its final response.\n\n" +
		"Available agents:\n" + agentList + "\n\n" +
		"IMPORTANT: ACP agents operate in their own independent workspace. " +
		"Give the agent a self-contained task description — it will produce results in its own workspace."
}

// Definition implements tool.Tool.
func (t *ACPTool) Definition() model.ToolDef {
	return model.ToolDef{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"agent": map[string]any{
					"type":        "string",
					"description": "Name of the ACP agent to invoke",
				},
				"prompt": map[string]any{
					"type":        "string",
					"description": "The concise task prompt to send to the agent",
				},
			},
			"required": []string{"agent", "prompt"},
		},
	}
}

// Execute implements tool.Tool.
func (t *ACPTool) Execute(ctx context.Context, s state.State, input any) (message.Message, error) {
	params, ok := input.(map[string]any)
	if !ok {
		return message.Message{}, fmt.Errorf("invoke_acp_agent: expected map input, got %T", input)
	}

	agentName, _ := params["agent"].(string)
	if agentName == "" {
		return message.Message{}, fmt.Errorf("invoke_acp_agent: agent is required")
	}

	prompt, _ := params["prompt"].(string)
	if prompt == "" {
		return message.Message{}, fmt.Errorf("invoke_acp_agent: prompt is required")
	}

	agentCfg, ok := t.agents[agentName]
	if !ok {
		available := make([]string, 0, len(t.agents))
		for name := range t.agents {
			available = append(available, name)
		}
		return message.NewToolMessage("",
			fmt.Sprintf("Error: unknown agent '%s'. Available: %s", agentName, strings.Join(available, ", ")),
			true), nil
	}

	// Resolve the workspace directory for this thread.
	workDir := t.workspaceDir
	if threadID, ok := ctx.Value("thread_id").(string); ok && threadID != "" {
		workDir = filepath.Join(t.workspaceDir, threadID)
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return message.NewToolMessage("",
			fmt.Sprintf("Error: failed to create workspace directory: %s", err), true), nil
	}

	// Resolve environment variables.
	env := resolveAgentEnv(agentCfg.Env)

	// Create ACP client config.
	acpCfg := acp.ClientConfig{
		AutoApprovePermissions: agentCfg.AutoApprovePermissions,
	}

	slog.Info("invoking ACP agent",
		"agent", agentName,
		"command", agentCfg.Command,
		"work_dir", workDir,
		"prompt_length", len(prompt),
	)

	// Spawn the ACP agent process.
	client, err := acp.SpawnAgent(ctx, agentCfg.Command, agentCfg.Args, env, workDir, acpCfg)
	if err != nil {
		return message.NewToolMessage("",
			formatACPError(agentName, agentCfg.Command, err), true), nil
	}
	defer client.Close()

	// Initialize the connection.
	if _, err := client.Initialize(ctx); err != nil {
		return message.NewToolMessage("",
			fmt.Sprintf("Error: ACP agent '%s' initialization failed: %s", agentName, err), true), nil
	}

	// Create a new session.
	session, err := client.NewSession(ctx, workDir, nil, agentCfg.Model)
	if err != nil {
		return message.NewToolMessage("",
			fmt.Sprintf("Error: ACP agent '%s' session creation failed: %s", agentName, err), true), nil
	}

	// Send the prompt.
	result, err := client.Prompt(ctx, session.SessionID, prompt)
	if err != nil {
		return message.NewToolMessage("",
			fmt.Sprintf("Error: ACP agent '%s' prompt failed: %s", agentName, err), true), nil
	}

	if result == "" {
		result = "(no response)"
	}

	slog.Info("ACP agent completed",
		"agent", agentName,
		"response_length", len(result),
	)

	return message.NewToolMessage("", result, false), nil
}

// resolveAgentEnv resolves environment variable references in the agent env map.
// Values starting with $ are resolved from the host environment.
func resolveAgentEnv(env map[string]string) map[string]string {
	if env == nil {
		return nil
	}
	resolved := make(map[string]string, len(env))
	for k, v := range env {
		if strings.HasPrefix(v, "$") {
			resolved[k] = os.Getenv(v[1:])
		} else {
			resolved[k] = v
		}
	}
	return resolved
}

// formatACPError returns a user-facing error message with actionable remediation.
func formatACPError(agent, command string, err error) string {
	msg := fmt.Sprintf("Error invoking ACP agent '%s': %s", agent, err)
	if strings.Contains(err.Error(), "not found") || strings.Contains(err.Error(), "no such file") {
		msg = fmt.Sprintf("Error invoking ACP agent '%s': command '%s' was not found on PATH. "+
			"Install the agent binary or update acp.agents.%s.command in config.yaml.", agent, command, agent)
	}
	return msg
}
