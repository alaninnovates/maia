# Claude Code Integration with Maia

## Overview

Maia can invoke [Claude Code](https://docs.anthropic.com/en/docs/claude-code) (the `claude` CLI) as a built-in tool, allowing the Maia agent to delegate complex coding tasks to Claude Code's full coding capabilities (file editing, code execution, multi-file reasoning).

## Setup

### 1. Install Claude Code

```bash
npm install -g @anthropic-ai/claude-code
```

### 2. Configure Maia

Add the `claude` section to your `config.yaml`:

```yaml
claude:
  enabled: true
  model: "gpt-5.2"           # Model for Claude Code to use
  skip_permissions: true       # Required for non-interactive mode
  env:
    ANTHROPIC_API_KEY: "$ANTHROPIC_AUTH_TOKEN"    # Resolve from .env
    ANTHROPIC_BASE_URL: "https://api.anthropic.com/"  # Optional: custom API endpoint
```

### 3. Start Maia

```bash
make dev-full    # Gateway :8002, Frontend :3000
```

## Usage Examples

### Example 1: Ask Claude Code a question

**You say:**
> Use the invoke_claude tool to ask Claude Code: what is 2+3?

**What happens:**
1. Maia agent calls `invoke_claude` with prompt "What is 2+3?"
2. Claude Code runs, computes the answer
3. Maia returns: `5 💰 Cost: $0.006 | gpt-5.2: 1102 in / 17 out`

### Example 2: Code generation

**You say:**
> Use invoke_claude to write a Python HTTP server that responds with "hello"

**What happens:**
1. Maia delegates to Claude Code
2. Claude Code generates the code using its full coding capabilities
3. The response includes the complete code

### Example 3: Code review

**You say:**
> Use invoke_claude to review the code in /path/to/project for security issues

**What happens:**
1. Claude Code reads the files, analyzes them
2. Returns a detailed security review

### Example 4: Fix a bug

**You say:**
> There's a bug in the authentication module. Use invoke_claude to find and fix it.

**What happens:**
1. Claude Code reads the relevant files
2. Identifies the bug
3. Makes the fix using its Edit tool
4. Returns a summary of what was changed

### Example 5: Specify a different model

**You say:**
> Use invoke_claude with model "sonnet" to write a unit test for the user service

**What happens:**
1. Claude Code runs with the `sonnet` model instead of the configured default

## Configuration Reference

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `enabled` | bool | false | Enable the invoke_claude tool |
| `model` | string | "" | Model for Claude Code (e.g. "gpt-5.2", "sonnet") |
| `system_prompt` | string | "" | Appended to Claude Code's default prompt |
| `timeout` | duration | 300s | Max duration per invocation |
| `max_budget_usd` | float | 0 | Max cost per invocation (0 = unlimited) |
| `skip_permissions` | bool | false | Bypass permission checks (required for -p mode) |
| `working_dir` | string | "" | Working directory (default: sandbox dir) |
| `allowed_tools` | []string | [] | Restrict which tools Claude Code can use |
| `add_dirs` | []string | [] | Additional directories for tool access |
| `env` | map | {} | Environment variables ($VAR resolves from host) |
| `session_persistence` | bool | true | Enable multi-turn sessions via --resume |

## How It Works

```
┌──────────┐     ┌──────────────┐     ┌─────────────┐     ┌──────────┐
│  User    │────▶│ Maia Agent   │────▶│ invoke_     │────▶│ claude   │
│ (chat)   │     │ (ReAct loop) │     │ claude tool │     │ -p --json│
└──────────┘     └──────────────┘     └─────────────┘     └──────────┘
                       │                      │                    │
                       │                      │    JSON result     │
                       │◀─────────────────────│◀───────────────────│
                       │   "5" + cost + session│
                       │                       │
                 ┌─────▼──────┐
                 │  LLM       │
                 │  response  │
                 └────────────┘
```

The tool invokes `claude -p --output-format json --dangerously-skip-permissions` with the configured options. Claude Code processes the prompt (potentially reading/editing files, running commands) and returns a structured JSON response that includes the result text, cost, token usage, and session ID.

### Session Persistence

By default (`session_persistence: true`), conversations with Claude Code are **persistent within each thread**. The first `invoke_claude` call in a thread creates a new session; subsequent calls automatically resume that session using `--resume <session_id>`. This means Claude Code retains full context from previous invocations — it remembers what files it read, what changes it made, and what the conversation was about.

The LLM can also:
- Set `new_session: true` to force a fresh session (losing all prior context)
- Set `session_id: "<uuid>"` to explicitly resume a specific session

To disable session persistence and make each invocation stateless, set `session_persistence: false` in config.

**Example — Multi-turn coding session:**
1. User: "Use invoke_claude to add error handling to the shell tool"
   → Claude Code creates session `abc-123`, makes changes, returns result
2. User: "Now add unit tests for the error handling"
   → Maia automatically resumes session `abc-123`, Claude Code remembers the changes it made

## ACP vs Claude CLI

| Feature | ACP (`invoke_acp_agent`) | Claude CLI (`invoke_claude`) |
|---------|--------------------------|------------------------------|
| Protocol | JSON-RPC 2.0 over stdio | CLI args + JSON stdout |
| Streaming | Yes (session_update) | No (waits for completion) |
| Session mgmt | Multi-session, resume | Multi-turn via --resume |
| Works with | Codex, custom ACP agents | Claude Code specifically |
| Setup | Needs ACP adapter | Works out of the box |

Use **`invoke_claude`** for Claude Code — it's simpler and more reliable.
Use **`invoke_acp_agent`** for other ACP-compatible agents (e.g., Codex via `codex-acp`).

## Troubleshooting

### "command not found: claude"
Install Claude Code: `npm install -g @anthropic-ai/claude-code`

### "Failed to authenticate"
Set `ANTHROPIC_API_KEY` in the `env` section, or ensure `ANTHROPIC_BASE_URL` points to your API gateway.

### "model not allowed"
Specify a model that's available on your API endpoint: `model: "gpt-4o"` for OpenAI, or `model: "claude-sonnet-4-20250514"` for direct Anthropic.

### "Permission denied"
Set `skip_permissions: true` in config. This is required for non-interactive (`-p`) mode.
