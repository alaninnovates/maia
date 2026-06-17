package builtin

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

const (
	// DefaultShellTimeout is the maximum duration for a shell command.
	DefaultShellTimeout = 120 * time.Second

	// MaxOutputBytes limits the captured stdout+stderr to prevent memory
	// exhaustion from runaway commands.
	MaxOutputBytes = 1 * 1024 * 1024 // 1 MB
)

// ShellConfig controls the shell tool behaviour.
type ShellConfig struct {
	// Timeout is the maximum duration for a command.  0 = DefaultShellTimeout.
	Timeout time.Duration `yaml:"timeout"`

	// AllowedCommands, if non-empty, restricts execution to only these
	// commands.  For the MVP, this is empty (all commands allowed).
	AllowedCommands []string `yaml:"allowed_commands"`

	// BlockedCommands always blocks these commands regardless of AllowedCommands.
	BlockedCommands []string `yaml:"blocked_commands"`
}

// DefaultShellConfig returns a sensible default configuration.
func DefaultShellConfig() ShellConfig {
	return ShellConfig{
		Timeout: DefaultShellTimeout,
		BlockedCommands: []string{
			"rm -rf /",        // Destructive
			"mkfs",            // Format filesystem
			"dd if=/dev/zero", // Overwrite disk
		},
	}
}

// ShellTool executes shell commands in the sandbox.
type ShellTool struct {
	config  ShellConfig
	sandbox *Sandbox
	// hostShellCommand, if non-empty, is a command template for executing
	// commands on the host machine.  The placeholder {command} is replaced
	// with the actual command.  When empty, commands run directly via
	// exec.Command inside the container.
	hostShellCommand string
}

// NewShellTool creates a new shell tool.
func NewShellTool(sandbox *Sandbox, cfg ShellConfig) *ShellTool {
	if cfg.Timeout == 0 {
		cfg.Timeout = DefaultShellTimeout
	}
	return &ShellTool{config: cfg, sandbox: sandbox}
}

// WithHostShell sets the host shell command template for host bash mode.
func (t *ShellTool) WithHostShell(cmd string) *ShellTool {
	t.hostShellCommand = cmd
	return t
}

// Name implements tool.Tool.
func (t *ShellTool) Name() string { return "shell" }

// Description implements tool.Tool.
func (t *ShellTool) Description() string {
	if t.hostShellCommand != "" {
		return "Execute a shell command on the host machine. " +
			"Use this to access host network services, " +
			"or interact with the local filesystem. " +
			"The command runs in /bin/bash with a configurable timeout."
	}
	return "Execute a shell command in the sandbox working directory. " +
		"Use this for running code, installing packages, or any system operations. " +
		"The command runs in /bin/bash with a configurable timeout."
}

// Definition implements tool.Tool.
func (t *ShellTool) Definition() model.ToolDef {
	return model.ToolDef{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "The bash command to execute",
				},
				"timeout": map[string]any{
					"type":        "integer",
					"description": "Timeout in seconds (default: 120)",
				},
			},
			"required": []string{"command"},
		},
	}
}

// Execute implements tool.Tool.
func (t *ShellTool) Execute(ctx context.Context, _ state.State, input any) (message.Message, error) {
	params, ok := input.(map[string]any)
	if !ok {
		return message.Message{}, fmt.Errorf("shell: expected map input, got %T", input)
	}

	command, _ := params["command"].(string)
	if command == "" {
		return message.Message{}, fmt.Errorf("shell: command is required")
	}

	// Security check: blocked commands.
	for _, blocked := range t.config.BlockedCommands {
		if strings.Contains(command, blocked) {
			return message.NewToolMessage("", fmt.Sprintf("Error: command contains blocked pattern: %s", blocked), true), nil
		}
	}

	// Custom timeout from input.
	timeout := t.config.Timeout
	if timeoutSec, ok := params["timeout"].(float64); ok && timeoutSec > 0 {
		timeout = time.Duration(timeoutSec) * time.Second
	}

	// Execute the command.
	result, err := t.runCommand(ctx, command, timeout)
	if err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error: %s", err), true), nil
	}

	// Format the output.
	output := formatShellOutput(result)
	return message.NewToolMessage("", output, false), nil
}

// shellResult holds the output of a command execution.
type shellResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

// runCommand executes a bash command.  If hostShellCommand is set, the
// command is forwarded to the host; otherwise it runs in the sandbox.
func (t *ShellTool) runCommand(ctx context.Context, command string, timeout time.Duration) (*shellResult, error) {
	if t.hostShellCommand != "" {
		return t.runHostCommand(ctx, command, timeout)
	}
	return t.runLocalCommand(ctx, command, timeout)
}

// runLocalCommand executes a bash command in the sandbox directory.
func (t *ShellTool) runLocalCommand(ctx context.Context, command string, timeout time.Duration) (*shellResult, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	cmd.Dir = t.sandbox.Root

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()

	result := &shellResult{
		Stdout: truncateBytes(stdout.String(), MaxOutputBytes),
		Stderr: truncateBytes(stderr.String(), MaxOutputBytes),
	}

	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			result.ExitCode = exitErr.ExitCode()
		} else if ctx.Err() == context.DeadlineExceeded {
			result.ExitCode = -1
			result.Stderr += "\nCommand timed out"
		} else {
			return nil, fmt.Errorf("command execution: %w", err)
		}
	}

	return result, nil
}

// runHostCommand executes a bash command on the host machine using the
// configured hostShellCommand template.
func (t *ShellTool) runHostCommand(ctx context.Context, command string, timeout time.Duration) (*shellResult, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Build the host shell command by replacing {command} placeholder.
	// The command is shell-escaped to prevent injection.
	escaped := shellEscape(command)
	hostCmd := strings.ReplaceAll(t.hostShellCommand, "{command}", escaped)

	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", hostCmd)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()

	result := &shellResult{
		Stdout: truncateBytes(stdout.String(), MaxOutputBytes),
		Stderr: truncateBytes(stderr.String(), MaxOutputBytes),
	}

	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			result.ExitCode = exitErr.ExitCode()
		} else if ctx.Err() == context.DeadlineExceeded {
			result.ExitCode = -1
			result.Stderr += "\nCommand timed out"
		} else {
			return nil, fmt.Errorf("host command execution: %w", err)
		}
	}

	return result, nil
}

// shellEscape wraps a command in single quotes, escaping any embedded
// single quotes, so it can be safely embedded in a larger shell command.
func shellEscape(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// formatShellOutput formats the command output for the model.
func formatShellOutput(result *shellResult) string {
	var b strings.Builder

	if result.Stdout != "" {
		b.WriteString(result.Stdout)
	}

	if result.Stderr != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("[stderr]\n")
		b.WriteString(result.Stderr)
	}

	if result.ExitCode != 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "[exit code: %d]", result.ExitCode)
	}

	if b.Len() == 0 {
		return "(no output)"
	}

	return b.String()
}

// truncateBytes truncates a string to at most maxBytes bytes.
func truncateBytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	truncated := s[:maxBytes]
	return truncated + "\n... [output truncated]"
}
