package builtin

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
)

func TestClaudeToolDefinition(t *testing.T) {
	tool := NewClaudeTool(ClaudeConfig{
		Enabled: true,
		Model:   "gpt-5.2",
	}, nil)

	if tool.Name() != "invoke_claude" {
		t.Errorf("Name() = %q, want invoke_claude", tool.Name())
	}

	def := tool.Definition()
	if def.Name != "invoke_claude" {
		t.Errorf("Definition().Name = %q, want invoke_claude", def.Name)
	}

	if def.Description == "" {
		t.Error("Description should not be empty")
	}

	if !contains(def.Description, "gpt-5.2") {
		t.Error("Description should mention the configured model")
	}

	// Session persistence is enabled by default (nil = true).
	if !contains(def.Description, "persistent") {
		t.Error("Description should mention session persistence when enabled")
	}

	// Check that session_id and new_session parameters are present.
	params := def.Parameters.(map[string]any)
	props := params["properties"].(map[string]any)
	if _, ok := props["session_id"]; !ok {
		t.Error("Definition should include session_id parameter when persistence enabled")
	}
	if _, ok := props["new_session"]; !ok {
		t.Error("Definition should include new_session parameter when persistence enabled")
	}
}

func TestClaudeToolDefinitionNoSessionPersistence(t *testing.T) {
	f := false
	tool := NewClaudeTool(ClaudeConfig{
		Enabled:            true,
		SessionPersistence: &f,
	}, nil)

	def := tool.Definition()
	if contains(def.Description, "persistent") {
		t.Error("Description should not mention session persistence when disabled")
	}

	params := def.Parameters.(map[string]any)
	props := params["properties"].(map[string]any)
	if _, ok := props["session_id"]; ok {
		t.Error("Definition should not include session_id when persistence disabled")
	}
	if _, ok := props["new_session"]; ok {
		t.Error("Definition should not include new_session when persistence disabled")
	}
}

func TestClaudeToolMissingPrompt(t *testing.T) {
	tool := NewClaudeTool(ClaudeConfig{Enabled: true}, nil)

	_, err := tool.Execute(context.Background(), state.State{}, map[string]any{})
	if err == nil {
		t.Error("expected error for missing prompt parameter")
	}
}

func TestClaudeToolJSONParsing(t *testing.T) {
	input := `{
		"type": "result",
		"subtype": "success",
		"is_error": false,
		"result": "Hello from Claude",
		"duration_ms": 2000,
		"total_cost_usd": 0.005,
		"usage": {"input_tokens": 100, "output_tokens": 50},
		"modelUsage": {"gpt-5.2": {"inputTokens": 100, "outputTokens": 50, "costUSD": 0.005}},
		"session_id": "test-session",
		"stop_reason": "end_turn"
	}`

	var result claudeJSONResult
	if err := json.Unmarshal([]byte(input), &result); err != nil {
		t.Fatalf("parse JSON: %v", err)
	}

	if result.IsError {
		t.Error("IsError should be false")
	}
	if result.Result != "Hello from Claude" {
		t.Errorf("Result = %q, want 'Hello from Claude'", result.Result)
	}
	if result.TotalCostUSD != 0.005 {
		t.Errorf("TotalCostUSD = %f, want 0.005", result.TotalCostUSD)
	}
	if result.DurationMs != 2000 {
		t.Errorf("DurationMs = %d, want 2000", result.DurationMs)
	}
	if len(result.ModelUsage) != 1 {
		t.Errorf("ModelUsage len = %d, want 1", len(result.ModelUsage))
	}
	if result.SessionID != "test-session" {
		t.Errorf("SessionID = %q, want 'test-session'", result.SessionID)
	}
}

func TestClaudeToolErrorJSONParsing(t *testing.T) {
	input := `{
		"type": "result",
		"subtype": "success",
		"is_error": true,
		"api_error_status": 403,
		"result": "Failed to authenticate",
		"duration_ms": 500,
		"total_cost_usd": 0,
		"usage": {"input_tokens": 0, "output_tokens": 0},
		"modelUsage": {},
		"session_id": "err-session",
		"stop_reason": "stop_sequence"
	}`

	var result claudeJSONResult
	if err := json.Unmarshal([]byte(input), &result); err != nil {
		t.Fatalf("parse JSON: %v", err)
	}

	if !result.IsError {
		t.Error("IsError should be true")
	}
	if result.Result != "Failed to authenticate" {
		t.Errorf("Result = %q", result.Result)
	}
}

func TestClaudeToolEnvResolution(t *testing.T) {
	os.Setenv("TEST_CLAUDE_KEY", "test-api-key-123")
	defer os.Unsetenv("TEST_CLAUDE_KEY")

	cfg := ClaudeConfig{
		Enabled: true,
		Env: map[string]string{
			"ANTHROPIC_API_KEY": "$TEST_CLAUDE_KEY",
			"CUSTOM_VAR":        "literal_value",
		},
	}

	cmdEnv := os.Environ()
	for k, v := range cfg.Env {
		resolved := v
		if len(resolved) > 0 && resolved[0] == '$' {
			resolved = os.Getenv(resolved[1:])
		}
		cmdEnv = append(cmdEnv, k+"="+resolved)
	}

	found := false
	for _, e := range cmdEnv {
		if e == "ANTHROPIC_API_KEY=test-api-key-123" {
			found = true
			break
		}
	}
	if !found {
		t.Error("resolved env should contain ANTHROPIC_API_KEY=test-api-key-123")
	}

	foundLit := false
	for _, e := range cmdEnv {
		if e == "CUSTOM_VAR=literal_value" {
			foundLit = true
			break
		}
	}
	if !foundLit {
		t.Error("resolved env should contain CUSTOM_VAR=literal_value")
	}
}

func TestClaudeDefaultTimeout(t *testing.T) {
	cfg := ClaudeConfig{Enabled: true}
	tool := NewClaudeTool(cfg, nil)

	if tool.config.Timeout != ClaudeDefaultTimeout {
		t.Errorf("Timeout = %v, want %v", tool.config.Timeout, ClaudeDefaultTimeout)
	}

	cfg2 := ClaudeConfig{Enabled: true, Timeout: 60 * time.Second}
	tool2 := NewClaudeTool(cfg2, nil)
	if tool2.config.Timeout != 60*time.Second {
		t.Errorf("Timeout = %v, want 60s", tool2.config.Timeout)
	}
}

func TestClaudeSessionPersistenceDefault(t *testing.T) {
	// Nil SessionPersistence should default to enabled.
	tool := NewClaudeTool(ClaudeConfig{Enabled: true}, nil)
	if !tool.sessionPersistenceEnabled() {
		t.Error("session persistence should be enabled by default (nil = true)")
	}

	// Explicitly true.
	trueVal := true
	tool2 := NewClaudeTool(ClaudeConfig{Enabled: true, SessionPersistence: &trueVal}, nil)
	if !tool2.sessionPersistenceEnabled() {
		t.Error("session persistence should be enabled when set to true")
	}

	// Explicitly false.
	falseVal := false
	tool3 := NewClaudeTool(ClaudeConfig{Enabled: true, SessionPersistence: &falseVal}, nil)
	if tool3.sessionPersistenceEnabled() {
		t.Error("session persistence should be disabled when set to false")
	}
}

func TestClaudeSessionStorage(t *testing.T) {
	tool := NewClaudeTool(ClaudeConfig{Enabled: true}, nil)

	// No session stored for unknown thread.
	if _, ok := tool.sessions.Load("thread-1"); ok {
		t.Error("no session should be stored for thread-1 yet")
	}

	// Simulate storing a session.
	tool.sessions.Store("thread-1", "session-abc")

	// Retrieve it.
	sid, ok := tool.sessions.Load("thread-1")
	if !ok {
		t.Error("session should be stored for thread-1")
	}
	if sid.(string) != "session-abc" {
		t.Errorf("session ID = %q, want 'session-abc'", sid)
	}

	// Different thread has no session.
	if _, ok := tool.sessions.Load("thread-2"); ok {
		t.Error("no session should be stored for thread-2")
	}
}

func TestClaudeThreadIDFromContext(t *testing.T) {
	// With thread_id.
	ctx := context.WithValue(context.Background(), "thread_id", "thread-42")
	if tid := threadIDFromContext(ctx); tid != "thread-42" {
		t.Errorf("threadIDFromContext = %q, want 'thread-42'", tid)
	}

	// Without thread_id.
	if tid := threadIDFromContext(context.Background()); tid != "" {
		t.Errorf("threadIDFromContext = %q, want empty", tid)
	}

	// With wrong type.
	ctx2 := context.WithValue(context.Background(), "thread_id", 123)
	if tid := threadIDFromContext(ctx2); tid != "" {
		t.Errorf("threadIDFromContext = %q, want empty for non-string", tid)
	}
}
