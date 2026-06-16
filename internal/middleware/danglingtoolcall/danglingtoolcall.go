// Package danglingtoolcall repairs incomplete tool_use → tool_result pairs
// in the message history before each model call.
//
// A dangling tool call occurs when an assistant message contains tool_use
// blocks but there are no corresponding tool-result messages in the history
// (e.g., due to a crash, cancellation, or interrupted run). Most LLM
// providers reject such malformed conversations with a 400 error.
//
// This middleware implements WrapModelCall.  It scans the request messages
// for assistant messages whose tool_use blocks lack matching tool-result
// messages and inserts synthetic error ToolMessages immediately after the
// offending assistant message, ensuring a well-formed conversation.
//
// The repair also normalises message ordering: tool-result messages are
// grouped right after the assistant message that made the tool call, with
// synthetic error messages inserted for any tool calls that lack a result.
package danglingtoolcall

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// maxRecoveryErrorDetail limits the length of error detail in synthetic
// tool messages to avoid echoing large malformed payloads back to the model.
const maxRecoveryErrorDetail = 500

// Config controls dangling tool call repair behaviour.
type Config struct {
	Enabled bool
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{Enabled: true}
}

// Middleware repairs dangling tool calls by inserting synthetic error
// ToolMessages for any tool_use blocks that lack a matching tool result.
type Middleware struct {
	cfg Config
}

// New creates a new dangling tool call middleware.
func New(cfg Config) *Middleware {
	return &Middleware{cfg: cfg}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "dangling_tool_call" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// WrapModelCall intercepts the model call to patch any dangling tool calls
// in the message history before the request is sent to the provider.
func (m *Middleware) WrapModelCall(ctx context.Context, s state.State, req *model.Request, next model.Func) (*model.Response, error) {
	patched := repairMessages(req.Messages)
	if patched != nil {
		newReq := *req
		newReq.Messages = patched
		return next(ctx, &newReq)
	}
	return next(ctx, req)
}

// repairMessages scans messages for dangling tool calls and returns a patched
// list with synthetic ToolMessages inserted.  Tool-result messages are
// re-ordered to appear right after the assistant message that issued the call.
// Returns nil if no repair is needed.
func repairMessages(msgs []message.Message) []message.Message {
	// Collect all tool-result messages keyed by tool_call_id.
	toolResultsByID := make(map[string][]message.Message)
	for _, msg := range msgs {
		if msg.Role == "tool" && msg.ToolCallID != "" {
			toolResultsByID[msg.ToolCallID] = append(toolResultsByID[msg.ToolCallID], msg)
		}
	}

	// Collect all tool_call IDs that appear in assistant messages.
	allToolCallIDs := make(map[string]bool)
	for _, msg := range msgs {
		if msg.Role != "assistant" {
			continue
		}
		for _, call := range msg.ToolCalls() {
			if call.ID != "" {
				allToolCallIDs[call.ID] = true
			}
		}
	}

	// Check if any assistant has dangling tool calls.
	needsRepair := false
	for _, msg := range msgs {
		if msg.Role != "assistant" {
			continue
		}
		for _, call := range msg.ToolCalls() {
			if len(toolResultsByID[call.ID]) == 0 {
				needsRepair = true
				break
			}
		}
		if needsRepair {
			break
		}
	}

	// Also check if tool results are out of order (not immediately after their
	// assistant message).  We need to reorder in that case too.
	if !needsRepair {
		needsRepair = isOutOfOrder(msgs, allToolCallIDs)
	}

	if !needsRepair {
		return nil
	}

	// Rebuild the message list:
	//  - For non-assistant, non-tool-result messages: append as-is.
	//  - For assistant messages: append, then append tool results (real or
	//    synthetic) for each tool call in order.
	//  - Tool-result messages that belong to an assistant's tool calls are
	//    consumed during the assistant-message pass and not re-appended.
	patched := make([]message.Message, 0, len(msgs))
	patchCount := 0

	// Track which tool-result messages have been consumed.
	consumedResults := make(map[string]int) // tool_call_id → count consumed

	for _, msg := range msgs {
		// Skip standalone tool-result messages; they are grouped after their
		// assistant message.
		if msg.Role == "tool" && msg.ToolCallID != "" && allToolCallIDs[msg.ToolCallID] {
			continue
		}

		patched = append(patched, msg)

		if msg.Role != "assistant" {
			continue
		}

		// For each tool call in this assistant message, append the result(s)
		// or a synthetic error message.
		for _, call := range msg.ToolCalls() {
			if call.ID == "" {
				continue
			}
			results := toolResultsByID[call.ID]
			consumed := consumedResults[call.ID]
			if consumed < len(results) {
				patched = append(patched, results[consumed])
				consumedResults[call.ID] = consumed + 1
			} else {
				// No result for this tool call — insert a synthetic one.
				content := syntheticToolMessageContent(call)
				synthetic := message.NewToolMessage(call.ID, content, true)
				synthetic.Name = call.Name
				patched = append(patched, synthetic)
				patchCount++
			}
		}
	}

	if patchCount > 0 {
		slog.Warn("injecting placeholder ToolMessage(s) for dangling tool calls", "count", patchCount)
	}

	return patched
}

// isOutOfOrder checks if any tool-result message appears somewhere other than
// immediately after the assistant message that issued the call.
func isOutOfOrder(msgs []message.Message, allToolCallIDs map[string]bool) bool {
	// Track the index of the last assistant message that issued tool calls.
	lastAssistantWithTools := -1
	for i, msg := range msgs {
		if msg.Role == "assistant" && msg.HasToolCalls() {
			lastAssistantWithTools = i
		}
		if msg.Role == "tool" && msg.ToolCallID != "" && allToolCallIDs[msg.ToolCallID] {
			// A tool result should appear right after its assistant message
			// (or after previous tool results for the same assistant).
			// If there's a gap (e.g., a user message between assistant and
			// tool result), it's out of order.
			if lastAssistantWithTools >= 0 && i > lastAssistantWithTools+1 {
				// Check if messages between the assistant and this tool result
				// are also tool results for the same assistant.
				allToolResults := true
				for j := lastAssistantWithTools + 1; j < i; j++ {
					if msgs[j].Role != "tool" {
						allToolResults = false
						break
					}
				}
				if !allToolResults {
					return true
				}
			}
		}
	}
	return false
}

// syntheticToolMessageContent builds the content for a synthetic ToolMessage.
func syntheticToolMessageContent(call message.ToolUseBlock) string {
	detail := fmt.Sprintf("Tool call was interrupted and did not return a result. Tool: %s", call.Name)
	if len(detail) > maxRecoveryErrorDetail {
		detail = detail[:maxRecoveryErrorDetail-3] + "..."
	}
	return detail
}

// Compile-time interface checks.
var (
	_ hook.WrapModelCall = (*Middleware)(nil)
	_ hook.Hook          = (*Middleware)(nil)
	_ hook.HookEnabled   = (*Middleware)(nil)
)
