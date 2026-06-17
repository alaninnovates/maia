package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

const (
	// ClaudeDefaultTimeout is the default timeout for Claude Code invocations.
	ClaudeDefaultTimeout = 300 * time.Second

	// ClaudeMaxOutputBytes limits output from Claude Code.
	ClaudeMaxOutputBytes = 2 * 1024 * 1024 // 2 MB
)

// ClaudeConfig configures the Claude Code integration.
type ClaudeConfig struct {
	// Enabled turns the invoke_claude tool on or off.
	Enabled bool `yaml:"enabled"`

	// Model is the model to use (e.g. "gpt-5.2", "sonnet").
	// If empty, Claude Code uses its default model.
	Model string `yaml:"model"`

	// SystemPrompt is an optional system prompt appended to Claude Code's
	// default prompt via --append-system-prompt.
	SystemPrompt string `yaml:"system_prompt"`

	// Timeout is the maximum duration for a Claude Code invocation.
	Timeout time.Duration `yaml:"timeout"`

	// MaxBudgetUSD is the maximum dollar amount to spend per invocation.
	// 0 = no limit.
	MaxBudgetUSD float64 `yaml:"max_budget_usd"`

	// SkipPermissions bypasses all permission checks (for sandboxed environments).
	SkipPermissions bool `yaml:"skip_permissions"`

	// WorkingDir is the working directory for Claude Code invocations.
	// If empty, uses the sandbox directory.
	WorkingDir string `yaml:"working_dir"`

	// AllowedTools restricts which tools Claude Code can use.
	// Empty = use Claude Code defaults.
	AllowedTools []string `yaml:"allowed_tools"`

	// AddDirs are additional directories to allow tool access to.
	AddDirs []string `yaml:"add_dirs"`

	// Env contains environment variables to pass to Claude Code.
	// Values starting with $ are resolved from the host environment.
	Env map[string]string `yaml:"env"`

	// SessionPersistence enables multi-turn conversations with Claude Code.
	// When true (default), the session ID from each invocation is stored and
	// reused via --resume on subsequent calls within the same thread, allowing
	// Claude Code to maintain context across multiple invoke_claude calls.
	// When false, --no-session-persistence is used and each call is stateless.
	// Nil defaults to true.
	SessionPersistence *bool `yaml:"session_persistence"`
}

// ClaudeTool invokes Claude Code (claude CLI) for coding tasks.
type ClaudeTool struct {
	config   ClaudeConfig
	sandbox  *Sandbox
	sessions sync.Map // threadID → sessionID for multi-turn conversations
}

// NewClaudeTool creates a new Claude Code integration tool.
func NewClaudeTool(cfg ClaudeConfig, sandbox *Sandbox) *ClaudeTool {
	if cfg.Timeout == 0 {
		cfg.Timeout = ClaudeDefaultTimeout
	}
	return &ClaudeTool{config: cfg, sandbox: sandbox}
}

// sessionPersistenceEnabled returns true unless SessionPersistence is explicitly
// set to false.  Nil (zero value) defaults to true.
func (t *ClaudeTool) sessionPersistenceEnabled() bool {
	return t.config.SessionPersistence == nil || *t.config.SessionPersistence
}

// Name implements tool.Tool.
func (t *ClaudeTool) Name() string { return "invoke_claude" }

// Description implements tool.Tool.
func (t *ClaudeTool) Description() string {
	desc := "Invoke Claude Code (claude CLI) to perform coding tasks. " +
		"Claude Code has full access to the filesystem and can read, write, " +
		"edit, and execute code. Use this for complex coding tasks that benefit " +
		"from Claude's coding capabilities."
	if t.sessionPersistenceEnabled() {
		desc += " Conversations are persistent within a thread: subsequent calls " +
			"resume the same Claude Code session, so Claude retains context " +
			"from previous invocations."
	}
	if t.config.Model != "" {
		desc += fmt.Sprintf(" Model: %s.", t.config.Model)
	}
	return desc
}

// Definition implements tool.Tool.
func (t *ClaudeTool) Definition() model.ToolDef {
	props := map[string]any{
		"prompt": map[string]any{
			"type":        "string",
			"description": "The task prompt to send to Claude Code",
		},
		"working_dir": map[string]any{
			"type":        "string",
			"description": "Working directory for the invocation (overrides config)",
		},
		"model": map[string]any{
			"type":        "string",
			"description": "Model override for this invocation (e.g. 'sonnet', 'gpt-5.2')",
		},
	}
	if t.sessionPersistenceEnabled() {
		props["session_id"] = map[string]any{
			"type":        "string",
			"description": "Explicit session ID to resume. If omitted, the tool automatically resumes the thread's previous session or starts a new one.",
		}
		props["new_session"] = map[string]any{
			"type":        "boolean",
			"description": "Force a new session instead of resuming the thread's previous session. Use when you want a fresh conversation with no prior context.",
		}
	}
	return model.ToolDef{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type":       "object",
			"properties": props,
			"required":   []string{"prompt"},
		},
	}
}

// Execute implements tool.Tool.
func (t *ClaudeTool) Execute(ctx context.Context, _ state.State, input any) (message.Message, error) {
	params, ok := input.(map[string]any)
	if !ok {
		return message.Message{}, fmt.Errorf("invoke_claude: expected map input, got %T", input)
	}

	prompt, _ := params["prompt"].(string)
	if prompt == "" {
		return message.Message{}, fmt.Errorf("invoke_claude: prompt is required")
	}

	// Build the command.
	args := []string{"-p", "--output-format", "json"}

	// Model override.
	model := t.config.Model
	if m, ok := params["model"].(string); ok && m != "" {
		model = m
	}
	if model != "" {
		args = append(args, "--model", model)
	}

	// Skip permissions for sandboxed environments.
	if t.config.SkipPermissions {
		args = append(args, "--dangerously-skip-permissions")
	}

	// Session handling.
	persistEnabled := t.sessionPersistenceEnabled()
	var existingSessionID string

	if persistEnabled {
		// Check for explicit session_id parameter first.
		if sid, ok := params["session_id"].(string); ok && sid != "" {
			existingSessionID = sid
		} else {
			// Check if the caller wants a fresh session.
			newSession, _ := params["new_session"].(bool)

			// Look up the thread's previous session.
			threadID := threadIDFromContext(ctx)
			if threadID != "" && !newSession {
				if sid, ok := t.sessions.Load(threadID); ok {
					existingSessionID = sid.(string)
				}
			}
		}

		if existingSessionID != "" {
			args = append(args, "--resume", existingSessionID)
		}
		// When session persistence is enabled and there's no existing session,
		// Claude Code will create a new session automatically — no flag needed.
	} else {
		// No session persistence — each invocation is independent.
		args = append(args, "--no-session-persistence")
	}

	// System prompt.
	if t.config.SystemPrompt != "" {
		args = append(args, "--append-system-prompt", t.config.SystemPrompt)
	}

	// Budget limit.
	if t.config.MaxBudgetUSD > 0 {
		args = append(args, "--max-budget-usd", fmt.Sprintf("%.4f", t.config.MaxBudgetUSD))
	}

	// Allowed tools.
	if len(t.config.AllowedTools) > 0 {
		args = append(args, "--allowedTools", strings.Join(t.config.AllowedTools, ","))
	}

	// Additional directories.
	for _, dir := range t.config.AddDirs {
		args = append(args, "--add-dir", dir)
	}

	// The prompt is the last argument.
	args = append(args, prompt)

	// Working directory.
	workDir := t.config.WorkingDir
	if wd, ok := params["working_dir"].(string); ok && wd != "" {
		workDir = wd
	}
	if workDir == "" && t.sandbox != nil {
		workDir = t.sandbox.Root
	}

	// Build environment.
	cmdEnv := os.Environ()
	for k, v := range t.config.Env {
		if strings.HasPrefix(v, "$") {
			cmdEnv = append(cmdEnv, k+"="+os.Getenv(v[1:]))
		} else {
			cmdEnv = append(cmdEnv, k+"="+v)
		}
	}

	slog.Info("invoking Claude Code",
		"model", model,
		"work_dir", workDir,
		"prompt_length", len(prompt),
		"skip_permissions", t.config.SkipPermissions,
		"session_persistence", persistEnabled,
		"resuming_session", existingSessionID,
	)

	// Execute.
	ctx, cancel := context.WithTimeout(ctx, t.config.Timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "claude", args...)
	cmd.Dir = workDir
	cmd.Env = cmdEnv

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()

	stdoutStr := truncateBytes(stdout.String(), ClaudeMaxOutputBytes)
	stderrStr := truncateBytes(stderr.String(), ClaudeMaxOutputBytes)

	if err != nil {
		// Try to parse the JSON output even on error — Claude Code returns
		// structured errors in JSON format.
		if stdoutStr != "" {
			var result claudeJSONResult
			if jsonErr := json.Unmarshal([]byte(stdoutStr), &result); jsonErr == nil && result.IsError {
				return message.NewToolMessage("",
					formatClaudeError(result.Result, stderrStr), true), nil
			}
		}
		return message.NewToolMessage("",
			fmt.Sprintf("Error: Claude Code invocation failed: %s\n%s", err, stderrStr), true), nil
	}

	// Parse JSON output.
	var result claudeJSONResult
	if err := json.Unmarshal([]byte(stdoutStr), &result); err != nil {
		// Not JSON — return raw output.
		return message.NewToolMessage("", stdoutStr, false), nil
	}

	if result.IsError {
		return message.NewToolMessage("",
			formatClaudeError(result.Result, stderrStr), true), nil
	}

	// Store the session ID for multi-turn conversations.
	if persistEnabled && result.SessionID != "" {
		threadID := threadIDFromContext(ctx)
		if threadID != "" {
			t.sessions.Store(threadID, result.SessionID)
			slog.Info("Claude Code session stored",
				"thread_id", threadID,
				"session_id", result.SessionID,
			)
		}
	}

	// Format the response with metadata.
	output := result.Result
	if output == "" {
		output = "(no response)"
	}

	// Append session info when persistence is enabled.
	if persistEnabled && result.SessionID != "" {
		resumed := existingSessionID != ""
		if resumed {
			output += fmt.Sprintf("\n📋 Session: %s (resumed)", result.SessionID)
		} else {
			output += fmt.Sprintf("\n📋 Session: %s (new)", result.SessionID)
		}
	}

	// Append cost and usage info.
	if result.TotalCostUSD > 0 || len(result.ModelUsage) > 0 {
		output += fmt.Sprintf("\n💰 Cost: $%.4f", result.TotalCostUSD)
		for m, usage := range result.ModelUsage {
			output += fmt.Sprintf(" | %s: %d in / %d out", m, usage.InputTokens, usage.OutputTokens)
		}
	}

	slog.Info("Claude Code completed",
		"cost_usd", result.TotalCostUSD,
		"duration_ms", result.DurationMs,
		"response_length", len(result.Result),
		"session_id", result.SessionID,
	)

	return message.NewToolMessage("", output, false), nil
}

// threadIDFromContext extracts the thread ID from the context.
func threadIDFromContext(ctx context.Context) string {
	if tid, ok := ctx.Value("thread_id").(string); ok {
		return tid
	}
	return ""
}

// claudeJSONResult represents the JSON output from Claude Code --output-format json.
type claudeJSONResult struct {
	Type         string                       `json:"type"`
	Subtype      string                       `json:"subtype"`
	IsError      bool                         `json:"is_error"`
	Result       string                       `json:"result"`
	DurationMs   int64                        `json:"duration_ms"`
	TotalCostUSD float64                      `json:"total_cost_usd"`
	Usage        claudeUsage                  `json:"usage"`
	ModelUsage   map[string]claudeModelUsage  `json:"modelUsage"`
	SessionID    string                       `json:"session_id"`
	StopReason   string                       `json:"stop_reason"`
}

// claudeUsage represents token usage from Claude Code.
type claudeUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// claudeModelUsage represents per-model token usage.
type claudeModelUsage struct {
	InputTokens  int     `json:"inputTokens"`
	OutputTokens int     `json:"outputTokens"`
	CostUSD      float64 `json:"costUSD"`
}

// formatClaudeError returns a user-facing error from Claude Code output.
func formatClaudeError(result string, stderr string) string {
	msg := fmt.Sprintf("Error from Claude Code: %s", result)
	if stderr != "" {
		// Include relevant stderr (typically just API error details).
		lines := strings.Split(stderr, "\n")
		relevant := make([]string, 0, 3)
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "Note:") && len(relevant) < 3 {
				relevant = append(relevant, line)
			}
		}
		if len(relevant) > 0 {
			msg += "\n" + strings.Join(relevant, "\n")
		}
	}
	return msg
}
