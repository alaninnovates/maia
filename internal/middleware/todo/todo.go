// Package todo implements the todo-list middleware for the Gaia agent.
//
// It provides three key features:
//
//  1. **write_todos tool**: A tool the agent can call to create and manage a
//     structured task list.  The tool updates thread state with the current
//     todo list, which is reflected in the frontend UI.
//
//  2. **Context-loss detection**: When the message history is truncated (e.g.,
//     by the summarization middleware), the original write_todos tool call may
//     scroll out of the active context window.  The middleware detects this and
//     injects a reminder so the model still knows about the outstanding todo
//     list.
//
//  3. **Premature-exit prevention**: When the model produces a final response
//     (no tool calls) but there are still incomplete todo items, the middleware
//     injects a completion reminder into the next model request via
//     WrapModelCall, forcing the agent to continue working through the list.
//
// This is a Go port of TodoMiddleware.
package todo

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

// TodoItem mirrors state.TodoItem for use within this package.
type TodoItem = state.TodoItem

// Config controls the todo middleware behaviour.
type Config struct {
	// Enabled turns the todo middleware on or off.
	Enabled bool `yaml:"enabled" json:"enabled"`

	// MaxCompletionReminders caps the number of times the middleware will
	// force the agent back to the model when incomplete todos remain.
	// Prevents infinite loops when the agent cannot make progress.
	MaxCompletionReminders int `yaml:"max_completion_reminders" json:"max_completion_reminders"`
}

// DefaultConfig returns a sensible default configuration.
func DefaultConfig() Config {
	return Config{
		Enabled:                true,
		MaxCompletionReminders: 2,
	}
}

// Middleware implements the todo list middleware.
type Middleware struct {
	config Config

	// Pending completion reminders keyed by (threadID, runID).
	mu             sync.Mutex
	pending        map[remKey][]string
	reminderCounts map[remKey]int
}

type remKey struct {
	threadID string
	runID    string
}

// New creates a new todo middleware.
func New(cfg Config) *Middleware {
	if cfg.MaxCompletionReminders <= 0 {
		cfg.MaxCompletionReminders = 2
	}
	return &Middleware{
		config:         cfg,
		pending:        make(map[remKey][]string),
		reminderCounts: make(map[remKey]int),
	}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "todo" }

// ---------------------------------------------------------------------------
// write_todos tool definition
// ---------------------------------------------------------------------------

// WriteTodosToolDef returns the tool definition for the write_todos tool.
func WriteTodosToolDef() model.ToolDef {
	return model.ToolDef{
		Name:        "write_todos",
		Description: writeTodosToolDescription,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"todos": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"content": map[string]any{
								"type":        "string",
								"description": "The content/description of the todo item.",
							},
							"status": map[string]any{
								"type":        "string",
								"enum":        []string{"pending", "in_progress", "completed"},
								"description": "The current status of the todo item.",
							},
						},
						"required": []string{"content", "status"},
					},
				},
			},
			"required": []string{"todos"},
		},
	}
}

// ExecuteWriteTodos is the handler for the write_todos tool call.
// It parses the arguments and returns a StateUpdate.
func ExecuteWriteTodos(args json.RawMessage) (state.StateUpdate, error) {
	var input struct {
		Todos []TodoItem `json:"todos"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return state.StateUpdate{}, fmt.Errorf("parse write_todos args: %w", err)
	}

	// Validate statuses.
	for i, t := range input.Todos {
		switch t.Status {
		case "pending", "in_progress", "completed":
			// ok
		default:
			return state.StateUpdate{}, fmt.Errorf("invalid status %q for todo item %d", t.Status, i)
		}
	}

	return state.StateUpdate{
		Todos: input.Todos,
	}, nil
}

// ---------------------------------------------------------------------------
// BeforeModel — context-loss detection
// ---------------------------------------------------------------------------

// BeforeModel implements hook.BeforeModel.
// If todos exist in state but the write_todos tool call is no longer visible
// in the message history (scrolled out by summarization), inject a reminder.
func (m *Middleware) BeforeModel(ctx context.Context, s state.State, messages []message.Message) ([]message.Message, error) {
	if !m.config.Enabled {
		return messages, nil
	}

	todos := s.Todos
	if len(todos) == 0 {
		return messages, nil
	}

	// If write_todos is still in the messages, no reminder needed.
	if hasWriteTodosInMessages(messages) {
		return messages, nil
	}

	// If a reminder was already injected, don't double-inject.
	if hasTodoReminder(messages) {
		return messages, nil
	}

	// Inject a reminder as a HumanMessage so the model stays aware.
	formatted := formatTodos(todos)
	reminder := message.Message{
		ID:      message.GenerateID("usr"),
		Role:    "user",
		Name:    "todo_reminder",
		Content: []message.ContentBlock{message.TextBlock(fmt.Sprintf(
			"<system_reminder>\nYour todo list from earlier is no longer visible in the current context window, "+
				"but it is still active. Here is the current state:\n\n%s\n\n"+
				"Continue tracking and updating this todo list as you work. "+
				"Call `write_todos` whenever the status of any item changes.\n</system_reminder>",
			formatted,
		))},
		AdditionalKV: map[string]any{
			"hide_from_ui": true,
		},
	}

	slog.Debug("todo: injecting context-loss reminder", "todos", len(todos))

	return append(messages, reminder), nil
}

// ---------------------------------------------------------------------------
// AfterModel — premature-exit prevention + parallel call detection
// ---------------------------------------------------------------------------

// AfterModel implements hook.AfterModel.
// If the model produced a final response (no tool calls) but todos are
// incomplete, queue a completion reminder for the next model request.
// Also detects parallel write_todos calls and returns errors.
func (m *Middleware) AfterModel(ctx context.Context, s state.State, response message.Message) (*state.StateUpdate, error) {
	if !m.config.Enabled {
		return nil, nil
	}

	// 1. Check for parallel write_todos calls.
	if toolCalls := response.ToolCalls(); len(toolCalls) > 0 {
		var writeTodosCalls []message.ToolUseBlock
		for _, tc := range toolCalls {
			if tc.Name == "write_todos" {
				writeTodosCalls = append(writeTodosCalls, tc)
			}
		}
		if len(writeTodosCalls) > 1 {
			// Return error messages for each parallel call.
			var errMsgs []message.Message
			for _, tc := range writeTodosCalls {
				errMsgs = append(errMsgs, message.Message{
					ID:        message.GenerateID("tool"),
					Role:      "tool",
					ToolCallID: tc.ID,
					Name:      "write_todos",
					Content:   []message.ContentBlock{message.TextBlock("Error: The `write_todos` tool should never be called multiple times in parallel. Please call it only once per model invocation to update the todo list.")},
				})
			}
			return &state.StateUpdate{Messages: errMsgs}, nil
		}

		// Model has tool calls (not a final response) — don't force continuation.
		return nil, nil
	}

	// 2. Model produced a clean final response (no tool calls).
	//    Check if there are incomplete todos.
	todos := s.Todos
	if len(todos) == 0 {
		return nil, nil
	}

	allCompleted := true
	for _, t := range todos {
		if t.Status != "completed" {
			allCompleted = false
			break
		}
	}
	if allCompleted {
		return nil, nil
	}

	// 3. Enforce reminder cap.
	threadID, _ := ctx.Value("thread_id").(string)
	runID, _ := ctx.Value("run_id").(string)
	key := remKey{threadID: threadID, runID: runID}

	m.mu.Lock()
	count := m.reminderCounts[key]
	if count >= m.config.MaxCompletionReminders {
		m.mu.Unlock()
		slog.Debug("todo: max completion reminders reached, allowing exit",
			"thread_id", threadID, "run_id", runID, "count", count)
		return nil, nil
	}

	// Queue the reminder.
	reminder := formatCompletionReminder(todos)
	m.pending[key] = append(m.pending[key], reminder)
	m.reminderCounts[key] = count + 1
	m.mu.Unlock()

	slog.Debug("todo: queueing completion reminder, forcing model re-engagement",
		"thread_id", threadID, "run_id", runID,
		"incomplete", countIncomplete(todos),
		"total", len(todos))

	// Return a signal that the agent should jump back to model.
	// We use the Private map to signal this, since our hook system
	// doesn't have a native "jump_to" concept. The agent loop checks
	// for this signal.
	return &state.StateUpdate{
		Private: map[string]any{
			"todo_force_model": true,
		},
	}, nil
}

// ---------------------------------------------------------------------------
// WrapModelCall — inject completion reminders into model requests
// ---------------------------------------------------------------------------

// WrapModelCall implements hook.WrapModelCall.
// It drains pending completion reminders and injects them as a hidden
// HumanMessage into the model request.
func (m *Middleware) WrapModelCall(
	ctx context.Context,
	s state.State,
	req *model.Request,
	next model.Func,
) (*model.Response, error) {
	if !m.config.Enabled {
		return next(ctx, req)
	}

	threadID, _ := ctx.Value("thread_id").(string)
	runID, _ := ctx.Value("run_id").(string)
	key := remKey{threadID: threadID, runID: runID}

	m.mu.Lock()
	reminders := m.pending[key]
	delete(m.pending, key)
	m.mu.Unlock()

	if len(reminders) == 0 {
		return next(ctx, req)
	}

	// Deduplicate reminders.
	seen := make(map[string]bool)
	var unique []string
	for _, r := range reminders {
		if !seen[r] {
			seen[r] = true
			unique = append(unique, r)
		}
	}

	combined := strings.Join(unique, "\n\n")
	reminderMsg := message.Message{
		ID:      message.GenerateID("usr"),
		Role:    "user",
		Name:    "todo_completion_reminder",
		Content: []message.ContentBlock{message.TextBlock(combined)},
		AdditionalKV: map[string]any{
			"hide_from_ui": true,
		},
	}

	// Inject the reminder as the last message before the model call.
	newMessages := make([]message.Message, len(req.Messages), len(req.Messages)+1)
	copy(newMessages, req.Messages)
	newMessages = append(newMessages, reminderMsg)

	newReq := *req
	newReq.Messages = newMessages

	slog.Debug("todo: injecting completion reminder into model call",
		"thread_id", threadID, "reminders", len(unique))

	return next(ctx, &newReq)
}

// ---------------------------------------------------------------------------
// AfterAgent — cleanup
// ---------------------------------------------------------------------------

// AfterAgent implements hook.AfterAgent.
// Clears completion reminders for the current run.
func (m *Middleware) AfterAgent(ctx context.Context, s state.State) (*state.StateUpdate, error) {
	threadID, _ := ctx.Value("thread_id").(string)
	runID, _ := ctx.Value("run_id").(string)
	key := remKey{threadID: threadID, runID: runID}

	m.mu.Lock()
	delete(m.pending, key)
	delete(m.reminderCounts, key)
	m.mu.Unlock()

	return nil, nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func hasWriteTodosInMessages(msgs []message.Message) bool {
	for _, m := range msgs {
		if m.Role != "assistant" {
			continue
		}
		for _, tc := range m.ToolCalls() {
			if tc.Name == "write_todos" {
				return true
			}
		}
	}
	return false
}

func hasTodoReminder(msgs []message.Message) bool {
	for _, m := range msgs {
		if m.Role == "user" && m.Name == "todo_reminder" {
			return true
		}
	}
	return false
}

func formatTodos(todos []TodoItem) string {
	var lines []string
	for _, t := range todos {
		lines = append(lines, fmt.Sprintf("- [%s] %s", t.Status, t.Content))
	}
	return strings.Join(lines, "\n")
}

func formatCompletionReminder(todos []TodoItem) string {
	incomplete := countIncompleteItems(todos)
	var lines []string
	for _, t := range incomplete {
		lines = append(lines, fmt.Sprintf("- [%s] %s", t.Status, t.Content))
	}
	return fmt.Sprintf(
		"<system_reminder>\nYou have incomplete todo items that must be finished before giving your final response:\n\n%s\n\n"+
			"Please continue working on these tasks. Call `write_todos` to mark items as completed "+
			"as you finish them, and only respond when all items are done.\n</system_reminder>",
		strings.Join(lines, "\n"),
	)
}

func countIncomplete(todos []TodoItem) int {
	n := 0
	for _, t := range todos {
		if t.Status != "completed" {
			n++
		}
	}
	return n
}

func countIncompleteItems(todos []TodoItem) []TodoItem {
	var result []TodoItem
	for _, t := range todos {
		if t.Status != "completed" {
			result = append(result, t)
		}
	}
	return result
}

// ---------------------------------------------------------------------------
// Prompts
// ---------------------------------------------------------------------------

const writeTodosToolDescription = `Use this tool to create and manage a structured task list for your current work session. This helps you track progress, organize complex tasks, and demonstrate thoroughness to the user.

Only use this tool if you think it will be helpful in staying organized. If the user's request is trivial and takes less than 3 steps, it is better to NOT use this tool and just do the task directly.

## When to Use This Tool
Use this tool in these scenarios:

1. Complex multi-step tasks - When a task requires 3 or more distinct steps or actions
2. Non-trivial and complex tasks - Tasks that require careful planning or multiple operations
3. User explicitly requests todo list - When the user directly asks you to use the todo list
4. User provides multiple tasks - When users provide a list of things to be done (numbered or comma-separated)

## How to Use This Tool
1. When you start working on a task - Mark it as in_progress BEFORE beginning work.
2. After completing a task - Mark it as completed and add any new follow-up tasks discovered during implementation.
3. You can also update future tasks, such as deleting them if they are no longer necessary, or adding new tasks that are necessary. Don't change previously completed tasks.
4. You can make several updates to the todo list at once. For example, when you complete a task, you can mark the next task you need to start as in_progress.

## When NOT to Use This Tool
It is important to skip using this tool when:
1. There is only a single, straightforward task
2. The task is trivial and tracking it provides no benefit
3. The task can be completed in less than 3 trivial steps
4. The task is purely conversational or informational

## Task States and Management

1. **Task States**: Use these states to track progress:
   - pending: Task not yet started
   - in_progress: Currently working on (you can have multiple tasks in_progress at a time if they are not related)
   - completed: Task finished successfully

2. **Task Management**:
   - Update task status in real-time as you work
   - Mark tasks complete IMMEDIATELY after finishing (don't batch completions)
   - Complete current tasks before starting new ones
   - IMPORTANT: When you write this todo list, mark your first task as in_progress immediately!
   - IMPORTANT: Unless all tasks are completed, always have at least one task in_progress.

3. **Task Completion Requirements**:
   - ONLY mark a task as completed when you have FULLY accomplished it
   - If you encounter errors, blockers, or cannot finish, keep the task as in_progress
   - When blocked, create a new task describing what needs to be resolved

Being proactive with task management demonstrates attentiveness and ensures you complete all requirements successfully.
Remember: If you only need to make a few tool calls to complete a task, it is better to NOT use this tool and just proceed directly.`

const writeTodosSystemPrompt = `## write_todos

You have access to the write_todos tool to help you manage and plan complex objectives.
Use this tool for complex objectives to ensure that you are tracking each necessary step and giving the user visibility into your progress.
This tool is very helpful for planning complex objectives, and for breaking down these larger complex objectives into smaller steps.

It is critical that you mark todos as completed as soon as you are done with a step. Do not batch up multiple steps before marking them as completed.
For simple objectives that only require a few steps, it is better to just complete the objective directly and NOT use this tool.
Writing todos takes time and tokens, use it when it is helpful for managing complex many-step problems! But not for simple few-step requests.

## Important To-Do List Usage Notes to Remember
- The write_todos tool should never be called multiple times in parallel.
- Don't be afraid to revise the To-Do list as you go. New information may reveal new tasks that need to be done, or old tasks that are irrelevant.`

// WriteTodosSystemPrompt returns the todo system prompt that should be
// appended to the agent's system prompt so the model knows about the
// write_todos tool.
func WriteTodosSystemPrompt() string {
	return writeTodosSystemPrompt
}
