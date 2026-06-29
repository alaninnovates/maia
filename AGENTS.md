# AGENTS.md — Maia Go Agent System

This file provides guidance to AI coding agents working on this codebase.

## Architecture Overview

Maia is an agent system built in Go. It uses a ReAct loop (not a graph
engine) to drive agent behaviour. The core packages and their dependencies:

```
pkg/types          (shared domain types: Role)
    |
internal/message   (Message, ContentBlock, Merge)
    |
internal/agent/state  (State, StateUpdate, Apply)
    |
+-----------+--------------+------------+-------------+
|           |              |            |             |
hook     model          tool       middleware/*   auth
(interfaces) (Provider)  (Tool, Registry)  (24 layers)   (JWT, OIDC)
|           |              |       |                   |
+-----------+--------------+------------+-------------+
            |
      internal/agent    (ReAct loop, hooks dispatch, WrapToolCall)
            |
      internal/gateway  (HTTP API, SSE streaming)
            |
+-----------+-------------+------------+------------+
|           |             |            |            |
store/    channel/      mcp/        skill/       acp/
sqlite    (feishu,      (client,    (storage,    (JSON-RPC 2.0
          slack,         session,    SKILL.md)    ACP client,
          telegram)      pool)       )            protocol types)
```

**No circular imports.** The `state` package is a leaf dependency; `hook`,
`model`, `tool`, `middleware/*`, and `auth` all depend on it but not on each
other or on `agent`.

## Key Conventions

- **Immutable state**: `State` is a value type. `Apply()` returns a new
  `State`; the receiver is never mutated.
- **Value semantics for messages**: `Message` methods like `SetAdditional()`
  return a new `Message` rather than mutating the receiver.
- **Interface segregation**: Hooks implement only the phases they need. The
  agent type-asserts to discover supported phases.
- **Fakes over mocks**: Use `model/fake.Provider` in tests, not generated mocks.
- **Errors wrap**: Use `fmt.Errorf("context: %w", err)` for error chains.
- **Tests per package**: Each package has its own `_test.go` files.  Use
  `fake.Provider` and `mockStore` for deterministic test isolation.

## Commands

```bash
make build          # Build the Maia binary
make dev-full       # Run gateway + frontend locally
make dev-stop       # Stop all services
make test           # Run all tests (588 tests)
go vet ./...        # Static analysis
```

## Model Providers

Two protocol implementations under `internal/model/`:

| Package | Protocol | Auth Header | Use Case |
|---------|----------|-------------|----------|
| `openai/` | Chat Completions (`/v1/chat/completions`) | `Authorization: Bearer` | OpenAI, vLLM, DeepSeek, Ollama, MiniMax, StepFun, Mimo |
| `anthropic/` | Messages (`/v1/messages`) | `x-api-key` | Anthropic/Claude |

Provider-specific quirks (e.g. DeepSeek's `finish_reason: "stop"` for tool
calls, vLLM's need for explicit `tool_choice: "auto"`) are handled via a
`Quirks` struct — no per-provider subclass hierarchy needed.

### Streaming Tool Call Accumulation

OpenAI's streaming protocol delivers tool call `arguments` as JSON string
fragments. Each fragment must be `json.Unmarshal`'d as a Go string to resolve
escape sequences (e.g. `\"` → `"`), then concatenated. The final concatenated
string is a valid JSON object that can be unmarshaled into the arguments map.

This is handled in `openai/provider.go` `drainStream()` using a `pending`
map that buffers tool call fragments and flushes on `finish_reason` or `[DONE]`.

## Middleware

Middleware implements hook interfaces from `internal/hook`.  Each middleware
lives in its own sub-package under `internal/middleware/`:

| Package | Hook Phase | Key Behaviour |
|---------|-----------|---------------|
| `inputsanitization` | WrapModelCall | Sanitize user input |
| `syscoal` | WrapModelCall | Coalesce consecutive system messages |
| `danglingtoolcall` | WrapModelCall | Repair incomplete tool call/result pairs |
| `llmerror` | WrapModelCall | Retry transient LLM errors |
| `loopdetection` | AfterModel + WrapModelCall | Detect and break repetitive loops |
| `tokenbudget` | AfterModel + WrapModelCall | Warn/stop on token budget exceeded |
| `safetyfinish` | AfterModel | Strip tool calls on safety termination |
| `toolbudget` | WrapToolCall | Truncate large tool output |
| `toolerror` | WrapToolCall | Catch tool execution errors |
| `clarification` | WrapToolCall | Intercept `ask_clarification` calls |
| `dynamiccontext` | BeforeAgent | Inject date + memory as `<system-reminder>` |
| `tokenusage` | AfterModel | Track token consumption |
| `todo` | AfterModel | Force-model for incomplete todo items |
| `title` | AfterAgent | Generate thread title after first exchange |
| `summarization` | BeforeModel | Truncate old messages when limits approached |
| `subagentlimit` | — | Enforce subagent invocation limits |
| `guardrails` | — | Content safety word filter |
| `threaddata` | — | Inject thread metadata |
| `toolmetadata` | WrapToolCall | Add server name to MCP tool results |
| `uploads` | — | Resolve uploaded file references |
| `viewimage` | — | Convert image paths to content blocks |
| `deferredtoolfilter` | — | Defer low-priority tool calls |
| `skillactivation` | — | Activate skills based on slash commands |
| `sandboxaudit` | — | Audit sandbox operations |

### Tool Result Name Field

All tool result messages must have their `Name` field set to match the tool
call's function name. This is required by some LLM providers (e.g. OpenAI)
which return 400 errors if the name is empty. The agent's `executeToolCalls`
and all middleware that creates synthetic tool results must propagate `call.Name`.

To add a new middleware:
1. Create `internal/middleware/<name>/<name>.go`
2. Implement the relevant hook interface(s) from `internal/hook/`
3. Add a compile-time check: `var _ hook.AfterModel = (*Middleware)(nil)`
4. Add tests in `<name>_test.go`
5. Wire into `cmd/maia/main.go` hook list

## Configuration

Maia loads config from `config.yaml` (YAML) with environment variable expansion
(`$NAME` or `${NAME}`) via `os.ExpandEnv`. The `.env` file is loaded at startup
(in `main.go` `loadDotEnv`) **before** config parsing, so variable references
work even if the user hasn't exported them in their shell.

Existing env vars are NOT overridden by `.env` — this lets the shell or Docker
environment take precedence.

## Host Bash Mode

The shell tool supports two execution modes:

1. **Sandbox mode** (default): Commands run in the sandbox directory via
   `exec.Command("/bin/sh", "-c", command)`.
2. **Host bash mode** (`allow_host_bash: true`): Commands run directly on
   the host via `exec.Command`, giving access to host tools and
   SSO credentials. For Docker deployments, `host_shell_command` configures
   a command template like `"docker exec host-shell bash -c {command}"`.

Shell commands use `/bin/sh` (not `/bin/bash`) for Alpine Linux compatibility.

## ACP Agent Invocation

Maia supports the Agent Client Protocol (ACP) for spawning external AI agent
processes. When enabled, the `invoke_acp_agent` tool is registered and the
LLM can delegate tasks to configured agents (e.g. Codex).

**Implementation**: `internal/acp/` provides a Go ACP client that communicates
over JSON-RPC 2.0 via stdin/stdout. The flow is:

1. Spawn agent process (`acp.SpawnAgent`)
2. Initialize connection (`client.Initialize`)
3. Create session (`client.NewSession`)
4. Send prompt (`client.Prompt`)
5. Collect streamed text from `session/update` notifications

**Key features**:
- Per-thread isolated workspaces under `acp.workspace_dir`
- Auto-approve or deny permission requests (`auto_approve_permissions`)
- Environment variable resolution for agent subprocesses
- Graceful process cleanup on context cancellation

**Configuration** (in `config.yaml`):

```yaml
acp:
  enabled: true
  workspace_dir: ".maia/acp-workspace"
  agents:
    codex:
      command: "codex-acp"
      description: "OpenAI Codex — general-purpose coding agent"
      auto_approve_permissions: true
```

**Wire protocol**: ACP uses JSON-RPC 2.0 over newline-delimited JSON. Agent
methods (client → agent): `initialize`, `session/new`, `session/prompt`,
`session/cancel`, `session/close`. Client methods (agent → client):
`session/update`, `session/request_permission`, `fs/read_text_file`,
`fs/write_text_file`, `terminal/*`.

## Claude Code Integration

Maia can invoke the Claude Code CLI (`claude`) as a tool, allowing the Maia
agent to delegate complex coding tasks. Claude Code runs with full filesystem
access and its own set of tools (Edit, Read, Bash, etc.).

**Why not ACP?** Claude Code doesn't speak the ACP protocol natively. Instead,
it provides `--print --output-format json` for programmatic invocation, which
is simpler and more reliable than wrapping it in an ACP adapter.

**Implementation**: `internal/tool/builtin/claude.go` provides the `invoke_claude`
tool that wraps `claude -p --output-format json` with:
- Structured JSON output parsing (result, cost, model usage)
- Per-invocation model override
- Environment variable resolution (`$VAR` → `os.Getenv`)
- Budget limits, tool restrictions, and working directory control
- Graceful timeout handling

**Configuration** (in `config.yaml`):

```yaml
claude:
  enabled: true
  model: "gpt-5.2"          # Model for Claude Code to use
  skip_permissions: true     # Required for non-interactive mode
  env:
    ANTHROPIC_API_KEY: "$ANTHROPIC_AUTH_TOKEN"
    ANTHROPIC_BASE_URL: "$ANTHROPIC_BASE_URL"
```

**Invocation flow**:
1. Maia agent calls `invoke_claude` with a prompt
2. Tool spawns `claude -p --output-format json --dangerously-skip-permissions`
3. Claude Code processes the prompt (may read/edit files, run commands)
4. Tool parses JSON output, extracts result + cost metadata
5. Result returned to Maia agent with cost info appended

## What's Next

These features are planned for future phases:

- PostgreSQL store
- Remote K8s sandbox / provisioner
- CSRF protection
- Run cancel / join / events endpoints
- Skill CRUD API + rollback + history + security scanner
- Skill evolution (agent-managed skill creation)
- Tracing / OpenTelemetry


