// Package agent implements the core agent runtime.
//
// The Agent runs a ReAct loop: call the model → if the model requests tool
// calls, execute them and feed the results back → repeat until the model
// returns a plain text response or the iteration limit is reached.
//
// Hooks (middleware) inject cross-cutting concerns at defined extension
// points (BeforeAgent, AfterModel, WrapModelCall, etc.).
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/middleware/clarification"
	"github.com/alaninnovates/maia/internal/middleware/todo"
	"github.com/alaninnovates/maia/internal/model"
	"github.com/alaninnovates/maia/internal/subagent"
	"github.com/alaninnovates/maia/internal/tool"
)

// ErrMaxIterations is returned when the agent exceeds its iteration limit.
var ErrMaxIterations = errors.New("agent: max iterations exceeded")

// Config holds the agent's static configuration.
type Config struct {
	// MaxIterations limits the ReAct loop to prevent infinite cycles.
	MaxIterations int

	// SystemPrompt is the default system prompt prepended to every model call.
	SystemPrompt string

	// ModelName overrides the provider's default model.
	ModelName string
}

// DefaultConfig returns a sensible default configuration.
func DefaultConfig() Config {
	return Config{
		MaxIterations: 25,
	}
}

// Agent is the core agent runtime.  It coordinates a model provider, a tool
// registry, and a set of hooks to process user messages.
type Agent struct {
	provider    model.Provider
	tools       *tool.Registry
	hooks       hook.List
	config      Config
	subExecutor *subagent.Executor
}

// New creates a new Agent with the given provider, tools, hooks, and config.
// If config is zero-valued, DefaultConfig() is used.
func New(provider model.Provider, tools *tool.Registry, hooks hook.List, config Config) *Agent {
	if config.MaxIterations == 0 {
		config = DefaultConfig()
	}
	return &Agent{
		provider: provider,
		tools:    tools,
		hooks:    hooks,
		config:   config,
	}
}

// SetSubagentExecutor sets the sub-agent executor for delegate_task support.
func (a *Agent) SetSubagentExecutor(exec *subagent.Executor) {
	a.subExecutor = exec
}

// Run executes the agent loop starting from the given state.
// It returns the final state after all model and tool calls are complete.
//
// The state is treated as immutable — each iteration produces a new state.
func (a *Agent) Run(ctx context.Context, s state.State) (state.State, error) {
	// BeforeAgent hooks.
	update, err := a.callBeforeAgent(ctx, s)
	if err != nil {
		return s, fmt.Errorf("before_agent hook: %w", err)
	}
	if update != nil {
		s = s.Apply(*update)
	}

	// Main ReAct loop.
	for i := 0; i < a.config.MaxIterations; i++ {
		// Check context cancellation.
		if err := ctx.Err(); err != nil {
			return s, fmt.Errorf("agent loop: %w", err)
		}

		// BeforeModel hooks — may modify messages.
		msgs := s.Messages
		msgs, err = a.callBeforeModel(ctx, s, msgs)
		if err != nil {
			return s, fmt.Errorf("before_model hook: %w", err)
		}

		// Build the model request.
		tools := a.tools.Definitions()
		tools = append(tools, todo.WriteTodosToolDef())
		if a.subExecutor != nil {
			tools = append(tools, subagent.DelegateTaskToolDef())
		}
		systemPrompt := a.config.SystemPrompt
		if systemPrompt != "" {
			systemPrompt += "\n\n"
		}
		systemPrompt += todo.WriteTodosSystemPrompt()
		req := &model.Request{
			Messages: msgs,
			System:   systemPrompt,
			Model:    a.config.ModelName,
			Tools:    tools,
		}

		// Call the model (possibly through WrapModelCall hooks).
		resp, err := a.callModel(ctx, s, req)
		if err != nil {
			return s, fmt.Errorf("model call (iteration %d): %w", i, err)
		}

		// Append the assistant response to state.
		s = s.Apply(state.StateUpdate{
			Messages: []message.Message{resp.Message},
		})

		// AfterModel hooks.
		update, err = a.callAfterModel(ctx, s, resp.Message)
		if err != nil {
			return s, fmt.Errorf("after_model hook: %w", err)
		}
		if update != nil {
			s = s.Apply(*update)
		}

		// If no tool calls, the agent is done — unless a hook requested
		// forcing another model call (e.g. todo middleware preventing
		// premature exit with incomplete items).
		if !resp.Message.HasToolCalls() {
			if forceModel(s) {
				clearForceModel(&s)
				continue
			}
			break
		}

		// Execute tool calls.
		s, err = a.executeToolCalls(ctx, s, resp.Message.ToolCalls())
		if err != nil {
			return s, fmt.Errorf("tool execution (iteration %d): %w", i, err)
		}

		// Loop continues — tool results are in state, model will see them next iteration.
	}

	// After the loop, check whether we exited because the conversation is
	// complete (last message is a plain assistant response) or because we
	// ran out of iterations with an incomplete conversation (last message is
	// a tool result that was never fed back to the model, or an assistant
	// that still wants tool calls).
	if len(s.Messages) > 0 {
		last := s.LastMessage()
		incomplete := last.Role != "assistant" || last.HasToolCalls()
		if incomplete {
			return s, fmt.Errorf("%w (after %d iterations)", ErrMaxIterations, a.config.MaxIterations)
		}
	}

	// AfterAgent hooks.
	update, err = a.callAfterAgent(ctx, s)
	if err != nil {
		return s, fmt.Errorf("after_agent hook: %w", err)
	}
	if update != nil {
		s = s.Apply(*update)
	}

	return s, nil
}

// Stream executes the agent loop and emits streaming events for each model
// response.  Tool execution is still synchronous (tool calls are not streamed
// to the client — only model output is).
func (a *Agent) Stream(ctx context.Context, s state.State) (<-chan StreamEvent, error) {
	ch := make(chan StreamEvent, 64)
	go func() {
		defer close(ch)

		// BeforeAgent hooks.
		update, err := a.callBeforeAgent(ctx, s)
		if err != nil {
			ch <- StreamEvent{Type: StreamEventError, Err: err}
			return
		}
		if update != nil {
			s = s.Apply(*update)
		}

		for i := 0; i < a.config.MaxIterations; i++ {
			if err := ctx.Err(); err != nil {
				ch <- StreamEvent{Type: StreamEventError, Err: err}
				return
			}

			msgs := s.Messages
			msgs, err = a.callBeforeModel(ctx, s, msgs)
			if err != nil {
				ch <- StreamEvent{Type: StreamEventError, Err: err}
				return
			}

			streamTools := a.tools.Definitions()
			streamTools = append(streamTools, todo.WriteTodosToolDef())
			streamTools = append(streamTools, clarification.AskClarificationToolDef())
			if a.subExecutor != nil {
				streamTools = append(streamTools, subagent.DelegateTaskToolDef())
			}
			streamSystemPrompt := a.config.SystemPrompt
			if streamSystemPrompt != "" {
				streamSystemPrompt += "\n\n"
			}
			streamSystemPrompt += todo.WriteTodosSystemPrompt()
			req := &model.Request{
				Messages: msgs,
				System:   streamSystemPrompt,
				Model:    a.config.ModelName,
				Tools:    streamTools,
			}

			// Stream from the provider.
			streamCh, err := a.provider.Stream(ctx, req)
			if err != nil {
				ch <- StreamEvent{Type: StreamEventError, Err: err}
				return
			}

			// Relay stream events to the caller and collect the full response.
			var content string
			var toolCalls []message.ToolUseBlock
			for evt := range streamCh {
				switch evt.Type {
				case model.StreamEventContent:
					content += evt.Delta
					ch <- StreamEvent{Type: StreamEventContent, Delta: evt.Delta}
				case model.StreamEventToolUse:
					if evt.ToolCall != nil {
						toolCalls = append(toolCalls, *evt.ToolCall)
					}
				case model.StreamEventDone:
					ch <- StreamEvent{Type: StreamEventDone}
				case model.StreamEventError:
					if evt.Err != nil {
						ch <- StreamEvent{Type: StreamEventError, Err: evt.Err}
						return
					}
				}
			}

			// Assemble the assistant message.
			var blocks []message.ContentBlock
			if content != "" {
				blocks = append(blocks, message.TextBlock(content))
			}
			for _, tc := range toolCalls {
				blocks = append(blocks, message.ToolUseContentBlock(tc.ID, tc.Name, tc.Input))
			}
			assistantMsg := message.NewAssistantMessage(blocks...)
			s = s.Apply(state.StateUpdate{Messages: []message.Message{assistantMsg}})

			// AfterModel hooks.
			amUpdate, err := a.callAfterModel(ctx, s, assistantMsg)
			if err != nil {
				ch <- StreamEvent{Type: StreamEventError, Err: err}
				return
			}
			if amUpdate != nil {
				s = s.Apply(*amUpdate)
			}

			if !assistantMsg.HasToolCalls() {
				if forceModel(s) {
					clearForceModel(&s)
					continue
				}
				break
			}

			// Execute tool calls (synchronously — not streamed).
			s, err = a.executeToolCalls(ctx, s, assistantMsg.ToolCalls())
			if err != nil {
				ch <- StreamEvent{Type: StreamEventError, Err: err}
				return
			}
		}

		// AfterAgent hooks.
		aaUpdate, err := a.callAfterAgent(ctx, s)
		if err != nil {
			ch <- StreamEvent{Type: StreamEventError, Err: err}
			return
		}
		if aaUpdate != nil {
			s = s.Apply(*aaUpdate)
		}

		// Emit final state event.
		ch <- StreamEvent{Type: StreamEventFinal, State: s}
	}()

	return ch, nil
}

// executeToolCalls runs all tool calls from an assistant message and appends
// the results to the state.  When there are multiple tool calls, they are
// executed concurrently for better throughput (e.g. multiple delegate_task
// calls or parallel web searches).  Results are applied in call order so the
// LLM sees a deterministic message sequence.
//
// write_todos is handled sequentially because it modifies the todo list in
// state; all other tool calls are read-only against state and safe to run
// concurrently.
func (a *Agent) executeToolCalls(ctx context.Context, s state.State, calls []message.ToolUseBlock) (state.State, error) {
	// Fast path: single tool call — no goroutine overhead.
	if len(calls) == 1 {
		msg, private := a.executeOneToolCall(ctx, s, calls[0])
		update := state.StateUpdate{
			Messages: []message.Message{msg},
			Private:  private,
		}
		// Handle write_todos: extract todos from private and apply properly.
		if calls[0].Name == "write_todos" {
			if todos, ok := private["_todos"]; ok {
				update.Todos = todos.([]state.TodoItem)
			}
			// Don't leak internal key into persisted private state.
			delete(update.Private, "_todos")
		}
		s = s.Apply(update)
		// AfterTool hooks (single call — safe to run inline).
		atUpdate, err := a.callAfterTool(ctx, s, msg)
		if err != nil {
			return s, fmt.Errorf("after_tool hook: %w", err)
		}
		if atUpdate != nil {
			s = s.Apply(*atUpdate)
		}
		return s, nil
	}

	// Multiple tool calls — execute concurrently.
	type toolResult struct {
		index   int               // original call order
		msg     message.Message   // tool result message
		private map[string]any    // state private updates (e.g. subagent_usage_delta)
		applied bool              // true if already applied (write_todos)
	}

	results := make([]toolResult, len(calls))
	var wg sync.WaitGroup

	for i, call := range calls {
		// write_todos must run sequentially — it updates the todo list in state.
		if call.Name == "write_todos" {
			msg, private := a.executeOneToolCall(ctx, s, call)
			// Extract the todos from private and apply them to state.
			update := state.StateUpdate{
				Messages: []message.Message{msg},
			}
			if todos, ok := private["_todos"]; ok {
				update.Todos = todos.([]state.TodoItem)
			}
			s = s.Apply(update)
			atUpdate, err := a.callAfterTool(ctx, s, msg)
			if err != nil {
				return s, fmt.Errorf("after_tool hook: %w", err)
			}
			if atUpdate != nil {
				s = s.Apply(*atUpdate)
			}
			results[i] = toolResult{index: i, msg: msg, private: private, applied: true}
			continue
		}

		// All other tool calls run concurrently.
		wg.Add(1)
		go func(idx int, c message.ToolUseBlock) {
			defer wg.Done()
			msg, private := a.executeOneToolCall(ctx, s, c)
			results[idx] = toolResult{index: idx, msg: msg, private: private}
		}(i, call)
	}
	wg.Wait()

	// Apply concurrent results in original call order for deterministic state.
	for _, r := range results {
		if r.applied {
			continue
		}
		s = s.Apply(state.StateUpdate{
			Messages: []message.Message{r.msg},
			Private:  r.private,
		})

		// AfterTool hooks must run sequentially to avoid state races.
		atUpdate, err := a.callAfterTool(ctx, s, r.msg)
		if err != nil {
			return s, fmt.Errorf("after_tool hook: %w", err)
		}
		if atUpdate != nil {
			s = s.Apply(*atUpdate)
		}
	}

	return s, nil
}

// executeOneToolCall runs a single tool call and returns the result message
// and any private state updates.  This is the leaf function used by both the
// sequential (single-call) and concurrent (multi-call) paths.
func (a *Agent) executeOneToolCall(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, map[string]any) {
	// Handle write_todos as a special state-updating tool.
	if call.Name == "write_todos" {
		msg, newTodos := a.buildWriteTodosResult(ctx, s, call)
		// Return the tool message; the caller must also apply the todo update.
		private := map[string]any{}
		if newTodos != nil {
			private["_todos"] = newTodos
		}
		return msg, private
	}

	// Handle delegate_task as a special sub-agent tool.
	if call.Name == "delegate_task" {
		return a.executeDelegateTaskMsg(ctx, s, call)
	}

	t := a.tools.Get(call.Name)
	if t == nil {
		errMsg := message.NewToolMessage(call.ID, fmt.Sprintf("tool not found: %s", call.Name), true)
		errMsg.Name = call.Name
		return errMsg, nil
	}

	// BeforeTool hooks — if blocked, return error message.
	if err := a.callBeforeTool(ctx, s, call); err != nil {
		errMsg := message.NewToolMessage(call.ID, fmt.Sprintf("tool blocked: %s", err), true)
		errMsg.Name = call.Name
		return errMsg, nil
	}

	// Execute the tool, applying any WrapToolCall hooks.
	toolFn := hook.ToolFunc(func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error) {
		return t.Execute(ctx, s, call.Input)
	})

	// Wrap with hooks in reverse order (first registered = outermost).
	wrappers := a.wrapToolHooks()
	for i := len(wrappers) - 1; i >= 0; i-- {
		w := wrappers[i]
		toolFn = wrapToolFunc(w, s, toolFn)
	}

	result, err := toolFn(ctx, s, call)
	if err != nil {
		errMsg := message.NewToolMessage(call.ID, fmt.Sprintf("tool error: %s", err), true)
		errMsg.Name = call.Name
		return errMsg, nil
	}

	// Ensure the tool result references the correct tool call ID.
	if result.ToolCallID == "" {
		result.ToolCallID = call.ID
	}
	// Set the tool name on the result message (required by some LLM providers).
	if result.Name == "" {
		result.Name = call.Name
	}

	return result, nil
}

// buildWriteTodosResult handles the special write_todos tool call which updates
// the todo list in thread state.  Returns the tool result message and the new
// todos list (as a private key for the caller to apply).
func (a *Agent) buildWriteTodosResult(_ context.Context, _ state.State, call message.ToolUseBlock) (message.Message, []state.TodoItem) {
	var input struct {
		Todos []state.TodoItem `json:"todos"`
	}

	// Marshal and unmarshal the call input.
	argsBytes, err := json.Marshal(call.Input)
	if err == nil {
		json.Unmarshal(argsBytes, &input)
	}

	m := message.NewToolMessage(call.ID, fmt.Sprintf("Updated todo list to %d items", len(input.Todos)), false)
	m.Name = call.Name

	slog.Debug("write_todos: updated todo list", "count", len(input.Todos))
	return m, input.Todos
}

// executeDelegateTaskMsg handles the special delegate_task tool call which
// runs a sub-agent to complete the delegated task.  Returns the tool result
// message and any private state updates (e.g. subagent token usage).
func (a *Agent) executeDelegateTaskMsg(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, map[string]any) {
	if a.subExecutor == nil {
		errMsg := message.NewToolMessage(call.ID, "Error: Subagent execution is not available", true)
		errMsg.Name = call.Name
		return errMsg, nil
	}

	// Parse arguments.
	var input struct {
		Description  string `json:"description"`
		Prompt       string `json:"prompt"`
		SubagentType string `json:"subagent_type"`
	}
	argsBytes, err := json.Marshal(call.Input)
	if err == nil {
		json.Unmarshal(argsBytes, &input)
	}

	if input.Prompt == "" || input.SubagentType == "" {
		errMsg := message.NewToolMessage(call.ID, "Error: 'prompt' and 'subagent_type' are required parameters", true)
		errMsg.Name = call.Name
		return errMsg, nil
	}

	// Extract thread_id and run_id from context for tracing.
	threadID, _ := ctx.Value("thread_id").(string)

	slog.Info("delegate_task: starting sub-agent",
		"task_id", call.ID,
		"subagent_type", input.SubagentType,
		"description", input.Description,
		"thread_id", threadID,
	)

	// Execute the sub-agent.
	result := a.subExecutor.Execute(ctx, input.SubagentType, input.Prompt, a.config.ModelName)

	// Format the result as a tool response.
	var resultText string
	switch result.Status {
	case subagent.StatusCompleted:
		if result.Output != "" {
			resultText = fmt.Sprintf("Task Succeeded. Result: %s", result.Output)
		} else {
			resultText = "Task Succeeded. (No output)"
		}
	case subagent.StatusTimedOut:
		resultText = fmt.Sprintf("Task timed out. Error: %s", result.Error)
	case subagent.StatusFailed:
		resultText = fmt.Sprintf("Task failed. Error: %s", result.Error)
	default:
		resultText = fmt.Sprintf("Task status: %s", result.Status)
	}

	// Truncate very long results.
	if len(resultText) > 10000 {
		resultText = resultText[:10000] + "\n... (truncated)"
	}

	toolMsg := message.NewToolMessage(call.ID, resultText, result.Status != subagent.StatusCompleted)
	toolMsg.Name = call.Name

	// Accumulate child token usage into parent's token_usage_total.
	var private map[string]any
	if result.Usage.InputTokens > 0 || result.Usage.OutputTokens > 0 {
		private = map[string]any{
			"subagent_usage_delta": result.Usage,
		}
	}

	return toolMsg, private
}

// ---------------------------------------------------------------------------
// Hook dispatchers
// ---------------------------------------------------------------------------

func (a *Agent) callBeforeAgent(ctx context.Context, s state.State) (*state.StateUpdate, error) {
	var combined *state.StateUpdate
	for _, h := range a.hooks {
		hk, ok := h.(hook.BeforeAgent)
		if !ok {
			continue
		}
		if !hookEnabled(ctx, h) {
			continue
		}
		u, err := hk.BeforeAgent(ctx, s)
		if err != nil {
			return combined, err
		}
		if u != nil {
			if combined == nil {
				combined = &state.StateUpdate{}
			}
			combined = mergeUpdates(combined, u)
			s = s.Apply(*u)
		}
	}
	return combined, nil
}

func (a *Agent) callAfterAgent(ctx context.Context, s state.State) (*state.StateUpdate, error) {
	var combined *state.StateUpdate
	for _, h := range a.hooks {
		hk, ok := h.(hook.AfterAgent)
		if !ok {
			continue
		}
		if !hookEnabled(ctx, h) {
			continue
		}
		u, err := hk.AfterAgent(ctx, s)
		if err != nil {
			return combined, err
		}
		if u != nil {
			if combined == nil {
				combined = &state.StateUpdate{}
			}
			combined = mergeUpdates(combined, u)
			s = s.Apply(*u)
		}
	}
	return combined, nil
}

func (a *Agent) callBeforeModel(ctx context.Context, s state.State, msgs []message.Message) ([]message.Message, error) {
	for _, h := range a.hooks {
		hk, ok := h.(hook.BeforeModel)
		if !ok {
			continue
		}
		if !hookEnabled(ctx, h) {
			continue
		}
		var err error
		msgs, err = hk.BeforeModel(ctx, s, msgs)
		if err != nil {
			return nil, err
		}
	}
	return msgs, nil
}

func (a *Agent) callAfterModel(ctx context.Context, s state.State, resp message.Message) (*state.StateUpdate, error) {
	var combined *state.StateUpdate
	for _, h := range a.hooks {
		hk, ok := h.(hook.AfterModel)
		if !ok {
			continue
		}
		if !hookEnabled(ctx, h) {
			continue
		}
		u, err := hk.AfterModel(ctx, s, resp)
		if err != nil {
			return combined, err
		}
		if u != nil {
			if combined == nil {
				combined = &state.StateUpdate{}
			}
			combined = mergeUpdates(combined, u)
			s = s.Apply(*u)
		}
	}
	return combined, nil
}

func (a *Agent) callBeforeTool(ctx context.Context, s state.State, call message.ToolUseBlock) error {
	for _, h := range a.hooks {
		hk, ok := h.(hook.BeforeTool)
		if !ok {
			continue
		}
		if !hookEnabled(ctx, h) {
			continue
		}
		if err := hk.BeforeTool(ctx, s, call); err != nil {
			return err
		}
	}
	return nil
}

func (a *Agent) callAfterTool(ctx context.Context, s state.State, result message.Message) (*state.StateUpdate, error) {
	var combined *state.StateUpdate
	for _, h := range a.hooks {
		hk, ok := h.(hook.AfterTool)
		if !ok {
			continue
		}
		if !hookEnabled(ctx, h) {
			continue
		}
		u, err := hk.AfterTool(ctx, s, result)
		if err != nil {
			return combined, err
		}
		if u != nil {
			if combined == nil {
				combined = &state.StateUpdate{}
			}
			combined = mergeUpdates(combined, u)
			s = s.Apply(*u)
		}
	}
	return combined, nil
}

// callModel invokes the model provider, applying any WrapModelCall hooks
// in reverse order (so the first registered wrapper is outermost).
func (a *Agent) callModel(ctx context.Context, s state.State, req *model.Request) (*model.Response, error) {
	// Start with the base provider function.
	fn := model.Func(func(ctx context.Context, req *model.Request) (*model.Response, error) {
		return a.provider.Invoke(ctx, req)
	})

	// Wrap with hooks in reverse order.
	wrappers := a.wrapModelHooks()
	for i := len(wrappers) - 1; i >= 0; i-- {
		w := wrappers[i]
		fn = wrapModelFunc(w, s, fn)
	}

	return fn(ctx, req)
}

func (a *Agent) wrapModelHooks() []hook.WrapModelCall {
	var out []hook.WrapModelCall
	for _, h := range a.hooks {
		if w, ok := h.(hook.WrapModelCall); ok && hookEnabled(context.Background(), h) {
			out = append(out, w)
		}
	}
	return out
}

func wrapModelFunc(w hook.WrapModelCall, s state.State, next model.Func) model.Func {
	return func(ctx context.Context, req *model.Request) (*model.Response, error) {
		return w.WrapModelCall(ctx, s, req, next)
	}
}

// hookEnabled checks if a hook implements HookEnabled and returns its status.
// Hooks that don't implement HookEnabled are always enabled.
func hookEnabled(ctx context.Context, h any) bool {
	he, ok := h.(hook.HookEnabled)
	if !ok {
		return true
	}
	return he.Enabled(ctx)
}

// forceModel checks if a hook set the todo_force_model signal in Private state.
func forceModel(s state.State) bool {
	if s.Private == nil {
		return false
	}
	v, ok := s.Private["todo_force_model"].(bool)
	return ok && v
}

// clearForceModel removes the force-model signal from state.
func clearForceModel(s *state.State) {
	if s.Private != nil {
		delete(s.Private, "todo_force_model")
	}
}

// mergeUpdates combines two StateUpdate values into one.
func mergeUpdates(a, b *state.StateUpdate) *state.StateUpdate {
	result := *a
	if len(b.Messages) > 0 {
		result.Messages = append(result.Messages, b.Messages...)
	}
	if b.Title != "" {
		result.Title = b.Title
	}
	if len(b.Artifacts) > 0 {
		result.Artifacts = append(result.Artifacts, b.Artifacts...)
	}
	if b.Todos != nil {
		result.Todos = b.Todos
	}
	if len(b.Private) > 0 {
		result.Private = state.MergePrivate(result.Private, b.Private)
	}
	return &result
}

// wrapToolHooks returns all hooks that implement WrapToolCall.
func (a *Agent) wrapToolHooks() []hook.WrapToolCall {
	var out []hook.WrapToolCall
	for _, h := range a.hooks {
		if w, ok := h.(hook.WrapToolCall); ok && hookEnabled(context.Background(), h) {
			out = append(out, w)
		}
	}
	return out
}

// wrapToolFunc creates a ToolFunc that wraps the next function with a WrapToolCall hook.
func wrapToolFunc(w hook.WrapToolCall, s state.State, next hook.ToolFunc) hook.ToolFunc {
	return func(ctx context.Context, s state.State, call message.ToolUseBlock) (message.Message, error) {
		return w.WrapToolCall(ctx, s, call, next)
	}
}
