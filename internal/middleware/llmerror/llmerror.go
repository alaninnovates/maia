// Package llmerror implements a middleware that retries transient LLM errors
// with exponential backoff and a simple circuit breaker.  Non-retriable
// errors (auth, quota) surface immediately as assistant fallback messages.
package llmerror

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

var (
	retriableStatusCodes = map[int]bool{
		408: true, 429: true, 500: true, 502: true, 503: true, 504: true,
	}
	busyPatterns = []string{
		"server busy", "temporarily unavailable", "try again later",
		"please retry", "please try again", "overloaded",
		"high demand", "rate limit", "负载较高", "服务繁忙",
	}
	quotaPatterns = []string{
		"insufficient_quota", "quota", "billing", "credit",
		"payment", "余额不足", "超出限额", "额度不足",
	}
	authPatterns = []string{
		"authentication", "unauthorized", "invalid api key",
		"invalid_api_key", "permission", "forbidden",
		"access denied", "无权", "未授权",
	}
)

// Config controls LLM error handling behaviour.
type Config struct {
	Enabled               bool
	MaxAttempts           int
	BaseDelayMs           int
	CapDelayMs            int
	CircuitThreshold      int
	CircuitRecoverySec    int
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		Enabled:            true,
		MaxAttempts:        3,
		BaseDelayMs:        1000,
		CapDelayMs:         8000,
		CircuitThreshold:   5,
		CircuitRecoverySec: 30,
	}
}

// Middleware retries transient LLM errors and surfaces graceful fallbacks.
type Middleware struct {
	cfg Config

	mu             sync.Mutex
	circuitCount   int
	circuitOpen    bool
	circuitOpenUntil time.Time
}

// New creates a new LLM error handling middleware.
func New(cfg Config) *Middleware {
	if cfg.MaxAttempts == 0 {
		cfg.MaxAttempts = 3
	}
	if cfg.BaseDelayMs == 0 {
		cfg.BaseDelayMs = 1000
	}
	if cfg.CapDelayMs == 0 {
		cfg.CapDelayMs = 8000
	}
	if cfg.CircuitThreshold == 0 {
		cfg.CircuitThreshold = 5
	}
	if cfg.CircuitRecoverySec == 0 {
		cfg.CircuitRecoverySec = 30
	}
	return &Middleware{cfg: cfg}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "llm_error_handling" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// WrapModelCall wraps the model invocation with retry and circuit breaker logic.
func (m *Middleware) WrapModelCall(ctx context.Context, s state.State, req *model.Request, next model.Func) (*model.Response, error) {
	// Check circuit breaker.
	if m.isCircuitOpen() {
		return fallbackResponse("The configured LLM provider is currently unavailable due to continuous failures. Circuit breaker is engaged. Please wait and try again."), nil
	}

	for attempt := 1; attempt <= m.cfg.MaxAttempts; attempt++ {
		resp, err := next(ctx, req)
		if err == nil {
			m.recordSuccess()
			return resp, nil
		}

		retriable, reason := classifyError(err)
		if !retriable || attempt >= m.cfg.MaxAttempts {
			slog.Warn("LLM call failed",
				"attempt", attempt, "reason", reason, "error", err)
			if retriable {
				m.recordFailure()
			}
			return fallbackResponse(userMessage(err, reason)), nil
		}

		delay := m.retryDelay(attempt, err)
		slog.Warn("Transient LLM error, retrying",
			"attempt", attempt, "delay_ms", delay, "error", err)
		select {
		case <-time.After(time.Duration(delay) * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	return fallbackResponse("LLM request failed after all retries."), nil
}

// isCircuitOpen checks if the circuit breaker is tripped.
func (m *Middleware) isCircuitOpen() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.circuitOpen {
		return false
	}
	if time.Now().After(m.circuitOpenUntil) {
		// Half-open: allow one probe.
		m.circuitOpen = false
		return false
	}
	return true
}

// recordSuccess resets the circuit breaker on success.
func (m *Middleware) recordSuccess() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.circuitCount > 0 || m.circuitOpen {
		slog.Info("circuit breaker reset (closed)")
	}
	m.circuitCount = 0
	m.circuitOpen = false
}

// recordFailure increments the failure count and may trip the breaker.
func (m *Middleware) recordFailure() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.circuitCount++
	if m.circuitCount >= m.cfg.CircuitThreshold {
		m.circuitOpen = true
		m.circuitOpenUntil = time.Now().Add(time.Duration(m.cfg.CircuitRecoverySec) * time.Second)
		slog.Error("circuit breaker tripped (open)",
			"failures", m.circuitCount, "recovery_sec", m.cfg.CircuitRecoverySec)
	}
}

// retryDelay computes the delay for the given attempt with optional Retry-After.
func (m *Middleware) retryDelay(attempt int, err error) int {
	backoff := m.cfg.BaseDelayMs * (1 << (attempt - 1))
	if backoff > m.cfg.CapDelayMs {
		backoff = m.cfg.CapDelayMs
	}
	return backoff
}

// classifyError determines if an error is retriable and its reason.
func classifyError(err error) (bool, string) {
	detail := strings.ToLower(err.Error())

	if matchesAny(detail, quotaPatterns) {
		return false, "quota"
	}
	if matchesAny(detail, authPatterns) {
		return false, "auth"
	}

	// Check for retriable status codes in the error message.
	for code := range retriableStatusCodes {
		if strings.Contains(detail, fmt.Sprintf("%d", code)) {
			return true, "transient"
		}
	}

	// Check for common transient error patterns.
	if matchesAny(detail, busyPatterns) {
		return true, "busy"
	}

	// Connection/timeout errors are retriable.
	if strings.Contains(detail, "timeout") ||
		strings.Contains(detail, "connection") ||
		strings.Contains(detail, "temporary") ||
		strings.Contains(detail, "eof") {
		return true, "transient"
	}

	return false, "generic"
}

// userMessage builds a user-facing error message.
func userMessage(err error, reason string) string {
	switch reason {
	case "quota":
		return "The configured LLM provider rejected the request because the account is out of quota or billing is unavailable. Please fix the provider account and try again."
	case "auth":
		return "The configured LLM provider rejected the request because authentication is invalid. Please check the provider credentials and try again."
	case "busy", "transient":
		return "The configured LLM provider is temporarily unavailable after multiple retries. Please wait a moment and continue the conversation."
	default:
		return fmt.Sprintf("LLM request failed: %s", err.Error())
	}
}

// fallbackResponse creates an assistant message with a fallback error message.
func fallbackResponse(text string) *model.Response {
	return &model.Response{
		Message:      message.NewAssistantMessage(message.TextBlock(text)),
		FinishReason: "stop",
		Usage:        model.Usage{},
	}
}

func matchesAny(detail string, patterns []string) bool {
	for _, p := range patterns {
		if strings.Contains(detail, p) {
			return true
		}
	}
	return false
}

// Compile-time interface checks.
var (
	_ hook.WrapModelCall = (*Middleware)(nil)
	_ hook.Hook          = (*Middleware)(nil)
	_ hook.HookEnabled   = (*Middleware)(nil)
)
