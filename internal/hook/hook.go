// Package hook defines the interface-segregated extension points for agent
// middleware.
//
// Rather than a single monolithic interface, hooks are split by lifecycle
// phase so that middleware only implements the methods it needs.  The agent
// runtime type-asserts each hook to discover which phases it participates in.
//
// Phase order during one agent turn:
//
//	BeforeAgent → (model call) → AfterModel → (tool calls) → AfterTool → AfterAgent
//
// WrapModelCall and WrapToolCall are decorator-style hooks that wrap the
// actual model/tool invocation; they see the request before it is sent and
// the response after it returns.
package hook

import (
	"context"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// ---------------------------------------------------------------------------
// Lifecycle hooks
// ---------------------------------------------------------------------------

// BeforeAgent is called before the agent processes a user message.
// It may return a StateUpdate to modify the initial state (e.g. inject
// system prompts, load memory).  Returning nil means no changes.
type BeforeAgent interface {
	BeforeAgent(ctx context.Context, s state.State) (*state.StateUpdate, error)
}

// AfterAgent is called after the agent has finished processing (after all
// model calls and tool calls are complete).  It may return a StateUpdate
// for final modifications (e.g. generate title, persist artifacts).
type AfterAgent interface {
	AfterAgent(ctx context.Context, s state.State) (*state.StateUpdate, error)
}

// BeforeModel is called before each model invocation.  It receives the
// messages that will be sent and may return modified messages.
type BeforeModel interface {
	BeforeModel(ctx context.Context, s state.State, messages []message.Message) ([]message.Message, error)
}

// AfterModel is called after each model invocation.  It receives the
// assistant message returned by the model and may return a StateUpdate.
type AfterModel interface {
	AfterModel(ctx context.Context, s state.State, response message.Message) (*state.StateUpdate, error)
}

// BeforeTool is called before each tool invocation.  It receives the tool
// call and may return an error to prevent execution.
type BeforeTool interface {
	BeforeTool(ctx context.Context, s state.State, call message.ToolUseBlock) error
}

// AfterTool is called after each tool invocation.  It receives the tool
// result message and may return a StateUpdate.
type AfterTool interface {
	AfterTool(ctx context.Context, s state.State, result message.Message) (*state.StateUpdate, error)
}

// ---------------------------------------------------------------------------
// Decorator hooks
// ---------------------------------------------------------------------------

// WrapModelCall wraps a model invocation.  The hook receives the next
// function (the actual model call or the next wrapper in the chain) and
// may modify the request/response.  This is useful for logging, tracing,
// rate limiting, or injecting fallback models.
type WrapModelCall interface {
	WrapModelCall(
		ctx context.Context,
		s state.State,
		req *model.Request,
		next model.Func,
	) (*model.Response, error)
}

// WrapToolCall wraps a tool invocation.  The hook receives the next
// function (the actual tool execution or the next wrapper) and may
// modify the call/result.
type WrapToolCall interface {
	WrapToolCall(
		ctx context.Context,
		s state.State,
		call message.ToolUseBlock,
		next ToolFunc,
	) (message.Message, error)
}

// ToolFunc is the signature for a tool execution function, used by WrapToolCall.
type ToolFunc func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error)

// ---------------------------------------------------------------------------
// Metadata
// ---------------------------------------------------------------------------

// Hook is an optional interface that hooks can implement to provide
// metadata about themselves (name, priority, enabled status).
type Hook interface {
	HookName() string
}

// HookPriority controls execution order when multiple hooks are registered.
// Lower values run first.  The default priority is 0.
type HookPriority interface {
	Priority() int
}

// HookEnabled allows a hook to be conditionally enabled/disabled at runtime.
type HookEnabled interface {
	Enabled(ctx context.Context) bool
}

// ---------------------------------------------------------------------------
// Composite hook
// ---------------------------------------------------------------------------

// List is an ordered collection of hooks.  It provides convenience methods
// for calling all hooks that implement a given phase interface.
type List []any

// Names returns the names of all hooks in the list.
func (l List) Names() []string {
	names := make([]string, 0, len(l))
	for _, h := range l {
		if namer, ok := h.(Hook); ok {
			names = append(names, namer.HookName())
		} else {
			names = append(names, "unnamed")
		}
	}
	return names
}
