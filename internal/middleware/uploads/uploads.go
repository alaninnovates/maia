// Package uploads implements a middleware that processes file uploads from
// user messages and injects their content into the conversation state.
//
// When a user message contains file references (in the standard format
// {"type":"file","file_id":"...","filename":"..."}), the middleware
// resolves the file from the sandbox and injects a content block into
// the message so the model can see it.
package uploads

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/message"
)

// Sandbox resolves file paths from thread-specific sandbox directories.
type Sandbox interface {
	// ThreadDir returns the sandbox directory for a given thread.
	ThreadDir(threadID string) string
}

// Config controls the uploads middleware.
type Config struct {
	Enabled         bool
	MaxFileSize     int64 // Max upload file size in bytes (0 = no limit)
	MaxBase64Length int   // Max base64 content to inject for binary files
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		Enabled:         true,
		MaxFileSize:     10 * 1024 * 1024, // 10MB
		MaxBase64Length: 100000,
	}
}

// Middleware processes file uploads in user messages.
type Middleware struct {
	cfg     Config
	sandbox Sandbox
}

// New creates a new uploads middleware.
func New(cfg Config, sandbox Sandbox) *Middleware {
	return &Middleware{cfg: cfg, sandbox: sandbox}
}

// HookName implements hook.Hook.
func (m *Middleware) HookName() string { return "uploads" }

// Enabled implements hook.HookEnabled.
func (m *Middleware) Enabled(_ context.Context) bool { return m.cfg.Enabled }

// BeforeAgent processes file uploads before the agent starts.
func (m *Middleware) BeforeAgent(ctx context.Context, s state.State) (*state.StateUpdate, error) {
	if m.sandbox == nil {
		return nil, nil
	}

	var updatedMessages []message.Message
	for _, msg := range s.Messages {
		if msg.Role != "user" {
			updatedMessages = append(updatedMessages, msg)
			continue
		}

		text := msg.Text()
		if !strings.Contains(text, `"type":"file"`) && !strings.Contains(text, `"type": "file"`) {
			updatedMessages = append(updatedMessages, msg)
			continue
		}

		// Parse file references and inject content.
		injected := m.injectFileContent(text, s)
		if injected != text {
			newMsg := message.NewUserMessage(injected)
			newMsg.ID = msg.ID
			updatedMessages = append(updatedMessages, newMsg)
		} else {
			updatedMessages = append(updatedMessages, msg)
		}
	}

	if len(updatedMessages) > 0 {
		return &state.StateUpdate{Messages: updatedMessages}, nil
	}
	return nil, nil
}

// injectFileContent replaces file references with their actual content.
func (m *Middleware) injectFileContent(text string, s state.State) string {
	// Simple replacement for file references in the format:
	// {"type":"file","file_id":"<id>","filename":"<name>"}
	// We look for these patterns and inject the file content after them.

	var result strings.Builder
	remaining := text

	for {
		idx := findFileRef(remaining)
		if idx == -1 {
			result.WriteString(remaining)
			break
		}

		// Write everything before the file ref.
		result.WriteString(remaining[:idx])

		// Find the end of the JSON object.
		end := findJSONEnd(remaining[idx:])
		if end == -1 {
			result.WriteString(remaining[idx:])
			break
		}

		jsonObj := remaining[idx : idx+end]
		result.WriteString(jsonObj)

		// Parse filename from the JSON object.
		filename := extractFilename(jsonObj)
		if filename == "" {
			remaining = remaining[idx+end:]
			continue
		}

		// Read the file from sandbox.
		threadID, _ := s.Private["thread_id"].(string)
		dir := m.sandbox.ThreadDir(threadID)
		filePath := filepath.Join(dir, filename)

		content, err := os.ReadFile(filePath)
		if err != nil {
			slog.Warn("uploads: failed to read file", "path", filePath, "error", err)
			result.WriteString(fmt.Sprintf("\n[File not found: %s]", filename))
		} else {
			// Check size limit.
			if m.cfg.MaxFileSize > 0 && int64(len(content)) > m.cfg.MaxFileSize {
				result.WriteString(fmt.Sprintf("\n[File too large: %s (%d bytes)]", filename, len(content)))
			} else if isTextFile(filename) {
				result.WriteString(fmt.Sprintf("\n--- File: %s ---\n%s\n--- End of %s ---", filename, string(content), filename))
			} else {
				// Binary file: inject base64 preview.
				encoded := base64.StdEncoding.EncodeToString(content)
				if len(encoded) > m.cfg.MaxBase64Length {
					encoded = encoded[:m.cfg.MaxBase64Length] + "...(truncated)"
				}
				result.WriteString(fmt.Sprintf("\n[Binary file: %s, base64 preview: %s]", filename, encoded))
			}
		}

		remaining = remaining[idx+end:]
	}

	return result.String()
}

// findFileRef finds the start of a file reference JSON object.
func findFileRef(s string) int {
	for _, pattern := range []string{`"type":"file"`, `"type": "file"`} {
		if idx := strings.Index(s, pattern); idx != -1 {
			// Backtrack to find the opening brace.
			for i := idx - 1; i >= 0; i-- {
				if s[i] == '{' {
					return i
				}
			}
			return idx
		}
	}
	return -1
}

// findJSONEnd finds the closing brace of a JSON object starting at the beginning of s.
func findJSONEnd(s string) int {
	if len(s) == 0 || s[0] != '{' {
		return -1
	}
	depth := 0
	for i, c := range s {
		if c == '{' {
			depth++
		} else if c == '}' {
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

// extractFilename parses the filename from a file reference JSON object.
func extractFilename(jsonObj string) string {
	for _, key := range []string{`"filename"`, `"file_name"`, `"name"`} {
		idx := strings.Index(jsonObj, key)
		if idx == -1 {
			continue
		}
		// Find the value after the colon.
		colon := strings.Index(jsonObj[idx:], ":")
		if colon == -1 {
			continue
		}
		rest := jsonObj[idx+colon+1:]
		rest = strings.TrimSpace(rest)
		if len(rest) == 0 || rest[0] != '"' {
			continue
		}
		end := strings.Index(rest[1:], `"`)
		if end == -1 {
			continue
		}
		return rest[1 : end+1]
	}
	return ""
}

// isTextFile returns true for common text file extensions.
func isTextFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	textExts := map[string]bool{
		".txt": true, ".md": true, ".csv": true, ".json": true,
		".yaml": true, ".yml": true, ".xml": true, ".html": true,
		".css": true, ".js": true, ".ts": true, ".go": true,
		".py": true, ".java": true, ".c": true, ".cpp": true,
		".h": true, ".sh": true, ".bash": true, ".zsh": true,
		".rs": true, ".rb": true, ".php": true, ".sql": true,
		".log": true, ".ini": true, ".cfg": true, ".toml": true,
		".env": true, ".gitignore": true, ".dockerfile": true,
	}
	return textExts[ext]
}

// Compile-time interface checks.
var (
	_ hook.BeforeAgent = (*Middleware)(nil)
	_ hook.Hook        = (*Middleware)(nil)
	_ hook.HookEnabled = (*Middleware)(nil)
)
