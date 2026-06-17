package builtin

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// ReadFileTool reads file contents from the sandbox.
type ReadFileTool struct {
	sandbox *Sandbox
}

// NewReadFileTool creates a new read-file tool.
func NewReadFileTool(sandbox *Sandbox) *ReadFileTool {
	return &ReadFileTool{sandbox: sandbox}
}

// Name implements tool.Tool.
func (t *ReadFileTool) Name() string { return "read_file" }

// Description implements tool.Tool.
func (t *ReadFileTool) Description() string {
	return "Read the contents of a file in the sandbox. " +
		"Only files within the sandbox directory can be read."
}

// Definition implements tool.Tool.
func (t *ReadFileTool) Definition() model.ToolDef {
	return model.ToolDef{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Absolute path within the sandbox (e.g. /outputs/report.md)",
				},
				"offset": map[string]any{
					"type":        "integer",
					"description": "Line number to start reading from (1-based, default: 1)",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum number of lines to read (default: all)",
				},
			},
			"required": []string{"path"},
		},
	}
}

// Execute implements tool.Tool.
func (t *ReadFileTool) Execute(ctx context.Context, _ state.State, input any) (message.Message, error) {
	params, ok := input.(map[string]any)
	if !ok {
		return message.Message{}, fmt.Errorf("read_file: expected map input, got %T", input)
	}

	path, _ := params["path"].(string)
	if path == "" {
		return message.Message{}, fmt.Errorf("read_file: path is required")
	}

	resolved, err := t.sandbox.ResolvePath(path)
	if err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error: %s", err), true), nil
	}

	data, err := os.ReadFile(resolved)
	if err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error reading file: %s", err), true), nil
	}

	content := string(data)

	// Apply line offset/limit.
	offset := 1
	limit := 0
	if v, ok := params["offset"].(float64); ok && v > 0 {
		offset = int(v)
	}
	if v, ok := params["limit"].(float64); ok && v > 0 {
		limit = int(v)
	}

	if offset > 1 || limit > 0 {
		lines := strings.Split(content, "\n")
		start := offset - 1
		if start > len(lines) {
			start = len(lines)
		}
		end := len(lines)
		if limit > 0 && start+limit < end {
			end = start + limit
		}
		content = strings.Join(lines[start:end], "\n")
	}

	return message.NewToolMessage("", content, false), nil
}

// WriteFileTool writes content to a file in the sandbox.
type WriteFileTool struct {
	sandbox *Sandbox
}

// NewWriteFileTool creates a new write-file tool.
func NewWriteFileTool(sandbox *Sandbox) *WriteFileTool {
	return &WriteFileTool{sandbox: sandbox}
}

// Name implements tool.Tool.
func (t *WriteFileTool) Name() string { return "write_file" }

// Description implements tool.Tool.
func (t *WriteFileTool) Description() string {
	return "Write content to a file in the sandbox. " +
		"Creates the file and any parent directories if they don't exist. " +
		"Only files within the sandbox directory can be written."
}

// Definition implements tool.Tool.
func (t *WriteFileTool) Definition() model.ToolDef {
	return model.ToolDef{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Absolute path within the sandbox (e.g. /outputs/report.md)",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "The content to write to the file",
				},
				"append": map[string]any{
					"type":        "boolean",
					"description": "If true, append to the file instead of overwriting (default: false)",
				},
			},
			"required": []string{"path", "content"},
		},
	}
}

// Execute implements tool.Tool.
func (t *WriteFileTool) Execute(ctx context.Context, _ state.State, input any) (message.Message, error) {
	params, ok := input.(map[string]any)
	if !ok {
		return message.Message{}, fmt.Errorf("write_file: expected map input, got %T", input)
	}

	path, _ := params["path"].(string)
	content, _ := params["content"].(string)
	if path == "" {
		return message.Message{}, fmt.Errorf("write_file: path is required")
	}

	resolved, err := t.sandbox.ResolvePath(path)
	if err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error: %s", err), true), nil
	}

	// Ensure parent directory exists.
	if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error creating directory: %s", err), true), nil
	}

	// Check if the path resolves to within the sandbox after mkdir.
	if !isWithinDir(filepath.Dir(resolved), t.sandbox.Root) {
		return message.NewToolMessage("", "Error: path escapes sandbox", true), nil
	}

	// Write or append.
	appendMode, _ := params["append"].(bool)
	flag := os.O_WRONLY | os.O_CREATE
	if appendMode {
		flag |= os.O_APPEND
	} else {
		flag |= os.O_TRUNC
	}

	f, err := os.OpenFile(resolved, flag, 0o644)
	if err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error opening file: %s", err), true), nil
	}
	defer f.Close()

	if _, err := f.WriteString(content); err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error writing file: %s", err), true), nil
	}

	virtualPath := t.sandbox.VirtualPath(resolved)
	action := "written"
	if appendMode {
		action = "appended to"
	}
	return message.NewToolMessage("", fmt.Sprintf("Successfully %s %s (%d bytes)", action, virtualPath, len(content)), false), nil
}

// ListFilesTool lists files and directories in the sandbox.
type ListFilesTool struct {
	sandbox *Sandbox
}

// NewListFilesTool creates a new list-files tool.
func NewListFilesTool(sandbox *Sandbox) *ListFilesTool {
	return &ListFilesTool{sandbox: sandbox}
}

// Name implements tool.Tool.
func (t *ListFilesTool) Name() string { return "list_files" }

// Description implements tool.Tool.
func (t *ListFilesTool) Description() string {
	return "List files and directories at a path in the sandbox. " +
		"Returns the names, sizes, and types of each entry."
}

// Definition implements tool.Tool.
func (t *ListFilesTool) Definition() model.ToolDef {
	return model.ToolDef{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Directory path to list (default: /)",
				},
			},
		},
	}
}

// Execute implements tool.Tool.
func (t *ListFilesTool) Execute(ctx context.Context, _ state.State, input any) (message.Message, error) {
	params, _ := input.(map[string]any)
	path, _ := params["path"].(string)
	if path == "" {
		path = "/"
	}

	resolved, err := t.sandbox.ResolvePath(path)
	if err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error: %s", err), true), nil
	}

	entries, err := os.ReadDir(resolved)
	if err != nil {
		return message.NewToolMessage("", fmt.Sprintf("Error listing directory: %s", err), true), nil
	}

	if len(entries) == 0 {
		return message.NewToolMessage("", fmt.Sprintf("Empty directory: %s", path), false), nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Contents of %s:\n", path)
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			fmt.Fprintf(&b, "  %s/ (error reading info)\n", entry.Name())
			continue
		}
		typeStr := "file"
		if entry.IsDir() {
			typeStr = "dir "
		}
		fmt.Fprintf(&b, "  %s %10d  %s\n", typeStr, info.Size(), entry.Name())
	}

	return message.NewToolMessage("", b.String(), false), nil
}

// PresentFilesTool marks files for presentation to the user in the client UI.
type PresentFilesTool struct {
	sandbox *Sandbox
}

// NewPresentFilesTool creates a new present-files tool.
func NewPresentFilesTool(sandbox *Sandbox) *PresentFilesTool {
	return &PresentFilesTool{sandbox: sandbox}
}

// Name implements tool.Tool.
func (t *PresentFilesTool) Name() string { return "present_files" }

// Description implements tool.Tool.
func (t *PresentFilesTool) Description() string {
	return "Make files visible to the user for viewing and rendering in the client interface. " +
		"Only files within the sandbox outputs directory can be presented. " +
		"Call this after creating files that should be presented to the user."
}

// Definition implements tool.Tool.
func (t *PresentFilesTool) Definition() model.ToolDef {
	return model.ToolDef{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"filepaths": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "List of absolute paths within the sandbox to present (e.g. [\"/outputs/report.md\"])",
				},
			},
			"required": []string{"filepaths"},
		},
	}
}

// Execute implements tool.Tool.
// It returns a StateUpdate with the artifact paths instead of a simple
// tool result.  The gateway handles this specially to merge artifacts.
func (t *PresentFilesTool) Execute(ctx context.Context, s state.State, input any) (message.Message, error) {
	params, ok := input.(map[string]any)
	if !ok {
		return message.Message{}, fmt.Errorf("present_files: expected map input, got %T", input)
	}

	filepaths, _ := params["filepaths"].([]any)
	if len(filepaths) == 0 {
		return message.NewToolMessage("", "Error: filepaths is required", true), nil
	}

	var normalizedPaths []string
	var errors []string

	for _, fp := range filepaths {
		pathStr, ok := fp.(string)
		if !ok {
			errors = append(errors, fmt.Sprintf("Invalid path type: %T", fp))
			continue
		}

		// Resolve and verify the path is within the sandbox.
		resolved, err := t.sandbox.ResolvePath(pathStr)
		if err != nil {
			errors = append(errors, fmt.Sprintf("%s: %s", pathStr, err))
			continue
		}

		// Check the file exists.
		if _, err := os.Stat(resolved); os.IsNotExist(err) {
			errors = append(errors, fmt.Sprintf("%s: file not found", pathStr))
			continue
		}

		normalizedPaths = append(normalizedPaths, t.sandbox.VirtualPath(resolved))
	}

	// Build result message.
	var result strings.Builder
	if len(normalizedPaths) > 0 {
		result.WriteString(fmt.Sprintf("Successfully presented %d file(s)", len(normalizedPaths)))
	}
	if len(errors) > 0 {
		result.WriteString(fmt.Sprintf("\nErrors: %s", strings.Join(errors, "; ")))
	}

	msg := message.NewToolMessage("", result.String(), len(normalizedPaths) == 0)
	// Store the normalized paths in additional_kwargs so the gateway can
	// extract them and add to state.Artifacts.
	if len(normalizedPaths) > 0 {
		msg = msg.SetAdditional("artifacts", normalizedPaths)
	}

	return msg, nil
}
