// Package loopdetection implements a middleware that detects and breaks
// repetitive tool call loops.  Two detection layers are used:
//
//  1. Hash-based: catches identical tool call sets (same tools, same
//     salient arguments).  After warn_threshold repetitions, a warning
//     message is injected.  After hard_limit, tool_calls are stripped
//     from the response to force a final text answer.
//
//  2. Frequency-based: catches the same tool *type* being called many
//     times with varying arguments (e.g. read_file on 40 different
//     files).  Separate warn/hard limits apply.
//
// Warnings are injected at WrapModelCall time (not AfterModel) because
// OpenAI-compatible providers require assistant tool_calls to be followed
// immediately by tool-result messages; injecting a HumanMessage in
// AfterModel would break that pairing.
package loopdetection

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

const (
	defaultWarnThreshold = 3
	defaultHardLimit     = 5
	defaultWindowSize    = 20
	defaultMaxTracked    = 100
	defaultToolFreqWarn  = 30
	defaultToolFreqHard  = 50
	maxPendingWarnings   = 4
)

const (
	warningMsg  = "[LOOP DETECTED] You are repeating the same tool calls. Stop calling tools and produce your final answer now. If you cannot complete the task, summarize what you accomplished so far."
	hardStopMsg = "[FORCED STOP] Repeated tool calls exceeded the safety limit. Producing final answer with results collected so far."
)

// Config controls loop detection behaviour.
type Config struct {
	Enabled       bool
	WarnThreshold int
	HardLimit     int
	WindowSize    int
	MaxTracked    int
	ToolFreqWarn  int
	ToolFreqHard  int
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		Enabled:       true,
		WarnThreshold: defaultWarnThreshold,
		HardLimit:     defaultHardLimit,
		WindowSize:    defaultWindowSize,
		MaxTracked:    defaultMaxTracked,
		ToolFreqWarn:  defaultToolFreqWarn,
		ToolFreqHard:  defaultToolFreqHard,
	}
}

// Middleware detects and breaks repetitive tool call loops.
type Middleware struct {
	cfg Config

	mu             sync.Mutex
	history        map[string][]string            // threadID → sliding window of call hashes
	warned         map[string]map[string]struct{} // threadID → set of warned hashes
	toolFreq       map[string]map[string]int      // threadID → toolName → count
	toolFreqWarned map[string]map[string]struct{} // threadID → set of warned tool names
	pending        map[remKey][]string            // (threadID, runID) → queued warnings
}

type remKey struct{ threadID, runID string }

// New creates a new loop detection middleware.
func New(cfg Config) *Middleware {
	if cfg.WarnThreshold == 0 {
		cfg.WarnThreshold = defaultWarnThreshold
	}
	if cfg.HardLimit == 0 {
		cfg.HardLimit = defaultHardLimit
	}
	if cfg.WindowSize == 0 {
		cfg.WindowSize = defaultWindowSize
	}
	if cfg.MaxTracked == 0 {
		cfg.MaxTracked = defaultMaxTracked
	}
	if cfg.ToolFreqWarn == 0 {
		cfg.ToolFreqWarn = defaultToolFreqWarn
	}
	if cfg.ToolFreqHard == 0 {
		cfg.ToolFreqHard = defaultToolFreqHard
	}
	return &Middleware{
		cfg:            cfg,
		history:        make(map[string][]string),
		warned:         make(map[string]map[string]struct{}),
		toolFreq:       make(map[string]map[string]int),
		toolFreqWarned: make(map[string]map[string]struct{}),
		pending:        make(map[remKey][]string),
	}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "loop_detection" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// AfterModel checks the last assistant message for repeated tool calls.
func (m *Middleware) AfterModel(ctx context.Context, s state.State, resp message.Message) (*state.StateUpdate, error) {
	calls := resp.ToolCalls()
	if len(calls) == 0 {
		return nil, nil
	}

	threadID := threadIDFromState(s)
	callHash := hashToolCalls(calls)

	m.mu.Lock()
	defer m.mu.Unlock()

	// Update sliding window.
	hist := m.history[threadID]
	hist = append(hist, callHash)
	if len(hist) > m.cfg.WindowSize {
		hist = hist[len(hist)-m.cfg.WindowSize:]
	}
	m.history[threadID] = hist

	// Count occurrences of current hash in window.
	count := 0
	for _, h := range hist {
		if h == callHash {
			count++
		}
	}

	// Layer 1: hash-based detection.
	if count >= m.cfg.HardLimit {
		slog.Warn("loop detection: hard limit reached",
			"thread_id", threadID, "hash", callHash, "count", count)
		return &state.StateUpdate{
			Messages: []message.Message{stripToolCalls(resp, hardStopMsg)},
			Private:  map[string]any{"loop_hard_stop": true},
		}, nil
	}

	if count >= m.cfg.WarnThreshold {
		if _, ok := m.warned[threadID]; !ok {
			m.warned[threadID] = make(map[string]struct{})
		}
		if _, already := m.warned[threadID][callHash]; !already {
			m.warned[threadID][callHash] = struct{}{}
			slog.Warn("loop detection: repetitive calls detected",
				"thread_id", threadID, "hash", callHash, "count", count)
			runID := runIDFromState(s)
			key := remKey{threadID, runID}
			m.pending[key] = append(m.pending[key], warningMsg)
			if len(m.pending[key]) > maxPendingWarnings {
				m.pending[key] = m.pending[key][len(m.pending[key])-maxPendingWarnings:]
			}
		}
	}

	// Layer 2: per-tool frequency detection.
	freq := m.toolFreq[threadID]
	if freq == nil {
		freq = make(map[string]int)
		m.toolFreq[threadID] = freq
	}
	for _, tc := range calls {
		freq[tc.Name]++
		c := freq[tc.Name]

		if c >= m.cfg.ToolFreqHard {
			slog.Warn("loop detection: tool freq hard limit",
				"thread_id", threadID, "tool", tc.Name, "count", c)
			return &state.StateUpdate{
				Messages: []message.Message{stripToolCalls(resp,
					fmt.Sprintf("[FORCED STOP] Tool %s called %d times — exceeded per-tool safety limit.", tc.Name, c))},
				Private: map[string]any{"loop_hard_stop": true},
			}, nil
		}

		if c >= m.cfg.ToolFreqWarn {
			if _, ok := m.toolFreqWarned[threadID]; !ok {
				m.toolFreqWarned[threadID] = make(map[string]struct{})
			}
			if _, already := m.toolFreqWarned[threadID][tc.Name]; !already {
				m.toolFreqWarned[threadID][tc.Name] = struct{}{}
				slog.Warn("loop detection: tool freq warning",
					"thread_id", threadID, "tool", tc.Name, "count", c)
				runID := runIDFromState(s)
				key := remKey{threadID, runID}
				msg := fmt.Sprintf("[LOOP DETECTED] You have called %s %d times without producing a final answer. Stop calling tools and produce your final answer now.", tc.Name, c)
				m.pending[key] = append(m.pending[key], msg)
			}
		}
	}

	return nil, nil
}

// WrapModelCall injects pending loop-detection warnings into the model request.
func (m *Middleware) WrapModelCall(ctx context.Context, s state.State, req *model.Request, next model.Func) (*model.Response, error) {
	threadID := threadIDFromState(s)
	runID := runIDFromState(s)
	key := remKey{threadID, runID}

	m.mu.Lock()
	warnings := m.pending[key]
	delete(m.pending, key)
	m.mu.Unlock()

	if len(warnings) == 0 {
		return next(ctx, req)
	}

	// Deduplicate and merge warnings.
	seen := make(map[string]struct{})
	var unique []string
	for _, w := range warnings {
		if _, ok := seen[w]; !ok {
			seen[w] = struct{}{}
			unique = append(unique, w)
		}
	}
	warningText := strings.Join(unique, "\n\n")

	// Append a hidden HumanMessage with the warning.
	warningMsg := message.NewUserMessage(warningText)
	warningMsg = warningMsg.SetAdditional("hide_from_ui", true)
	warningMsg = warningMsg.SetAdditional("loop_warning", true)

	newReq := *req
	newReq.Messages = append([]message.Message{}, req.Messages...)
	newReq.Messages = append(newReq.Messages, warningMsg)

	return next(ctx, &newReq)
}

// AfterAgent cleans up pending warnings for the current run.
func (m *Middleware) AfterAgent(ctx context.Context, s state.State) (*state.StateUpdate, error) {
	threadID := threadIDFromState(s)
	runID := runIDFromState(s)
	key := remKey{threadID, runID}

	m.mu.Lock()
	delete(m.pending, key)
	m.mu.Unlock()

	return nil, nil
}

// Reset clears tracking state. If threadID is empty, clears all state.
func (m *Middleware) Reset(threadID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if threadID == "" {
		m.history = make(map[string][]string)
		m.warned = make(map[string]map[string]struct{})
		m.toolFreq = make(map[string]map[string]int)
		m.toolFreqWarned = make(map[string]map[string]struct{})
		m.pending = make(map[remKey][]string)
		return
	}
	delete(m.history, threadID)
	delete(m.warned, threadID)
	delete(m.toolFreq, threadID)
	delete(m.toolFreqWarned, threadID)
	for k := range m.pending {
		if k.threadID == threadID {
			delete(m.pending, k)
		}
	}
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

// hashToolCalls produces a deterministic hash of a set of tool calls.
func hashToolCalls(calls []message.ToolUseBlock) string {
	var normalized []string
	for _, tc := range calls {
		key := stableToolKey(tc.Name, tc.Input)
		normalized = append(normalized, tc.Name+":"+key)
	}
	sort.Strings(normalized)
	blob, _ := json.Marshal(normalized)
	h := md5.Sum(blob)
	return fmt.Sprintf("%x", h[:6])
}

// stableToolKey derives a stable key from salient args without overfitting.
func stableToolKey(name string, input any) string {
	args, _ := toMapString(input)

	switch name {
	case "read_file":
		return args["path"]
	case "write_file", "str_replace":
		data, _ := json.Marshal(args)
		return string(data)
	}

	salient := []string{"path", "url", "query", "command", "pattern", "glob", "cmd"}
	var parts []string
	for _, f := range salient {
		if v, ok := args[f]; ok && v != "" {
			parts = append(parts, f+"="+v)
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "&")
	}

	data, _ := json.Marshal(args)
	return string(data)
}

// toMapString converts input to map[string]string (best effort).
func toMapString(input any) (map[string]string, bool) {
	if input == nil {
		return map[string]string{}, false
	}
	data, err := json.Marshal(input)
	if err != nil {
		return map[string]string{}, false
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return map[string]string{}, false
	}
	result := make(map[string]string, len(raw))
	for k, v := range raw {
		result[k] = fmt.Sprintf("%v", v)
	}
	return result, true
}

// stripToolCalls returns a new assistant message with tool calls removed
// and the warning text appended.
func stripToolCalls(msg message.Message, warning string) message.Message {
	existingText := msg.Text()
	newText := existingText
	if newText != "" {
		newText += "\n\n"
	}
	newText += warning
	return message.NewAssistantMessage(message.TextBlock(newText))
}

func threadIDFromState(s state.State) string {
	if s.Private == nil {
		return "default"
	}
	if v, ok := s.Private["thread_id"]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return "default"
}

func runIDFromState(s state.State) string {
	if s.Private == nil {
		return "default"
	}
	if v, ok := s.Private["run_id"]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return "default"
}

// Compile-time interface checks.
var (
	_ hook.AfterModel    = (*Middleware)(nil)
	_ hook.WrapModelCall = (*Middleware)(nil)
	_ hook.AfterAgent    = (*Middleware)(nil)
	_ hook.Hook          = (*Middleware)(nil)
	_ hook.HookEnabled   = (*Middleware)(nil)
)
