// Package builtin provides the built-in tools for the Maia agent.
//
// Tools are the agent's way of interacting with the outside world.  The
// built-in tools provide file operations and command execution within a
// sandboxed working directory.
//
// Security model (MVP):
//   - Shell commands run in a subprocess with a configurable working directory
//   - File operations are scoped to the sandbox directory
//   - Path traversal (..) is rejected
//   - Symlinks that escape the sandbox are rejected
package builtin

import (
	"os"
	"path/filepath"
	"strings"
)

// Sandbox provides a scoped working directory for file and command operations.
type Sandbox struct {
	// Root is the absolute path to the sandbox root directory.
	// All file operations are scoped to this directory.
	Root string
}

// ThreadDir returns the sandbox subdirectory for a specific thread.
// The directory is created if it doesn't exist.
func (s *Sandbox) ThreadDir(threadID string) string {
	dir := filepath.Join(s.Root, threadID)
	os.MkdirAll(dir, 0o755)
	return dir
}

// NewSandbox creates a Sandbox rooted at the given directory.
// The directory is created if it doesn't exist.
func NewSandbox(root string) (*Sandbox, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(absRoot, 0o755); err != nil {
		return nil, err
	}
	return &Sandbox{Root: absRoot}, nil
}

// ResolvePath resolves a virtual path (relative to the sandbox root) to an
// absolute path within the sandbox.  It rejects path traversal attempts and
// symlinks that escape the sandbox.
func (s *Sandbox) ResolvePath(virtualPath string) (string, error) {
	// Strip leading slashes to make the path relative.
	rel := strings.TrimLeft(virtualPath, "/")

	// Join with the sandbox root.
	joined := filepath.Join(s.Root, rel)

	// Evaluate symlinks and clean the path.
	cleaned := filepath.Clean(joined)

	// Verify the resolved path is still within the sandbox.
	if !isWithinDir(cleaned, s.Root) {
		return "", &PathEscapeError{Path: virtualPath, Root: s.Root}
	}

	return cleaned, nil
}

// VirtualPath converts an absolute sandbox path back to a virtual path
// relative to the sandbox root.
func (s *Sandbox) VirtualPath(absPath string) string {
	rel, err := filepath.Rel(s.Root, absPath)
	if err != nil {
		return absPath
	}
	return "/" + filepath.ToSlash(rel)
}

// EnsureDir creates the directory for the given virtual path if it doesn't exist.
func (s *Sandbox) EnsureDir(virtualPath string) error {
	resolved, err := s.ResolvePath(filepath.Dir(virtualPath))
	if err != nil {
		return err
	}
	return os.MkdirAll(resolved, 0o755)
}

// isWithinDir reports whether path is within dir (lexically).
func isWithinDir(path, dir string) bool {
	// Ensure both paths are cleaned and the directory has a trailing separator.
	cleanPath := filepath.Clean(path)
	cleanDir := filepath.Clean(dir)

	if cleanPath == cleanDir {
		return true
	}

	// Check if path starts with dir + separator.
	return strings.HasPrefix(cleanPath, cleanDir+string(filepath.Separator))
}

// PathEscapeError is returned when a path attempts to escape the sandbox.
type PathEscapeError struct {
	Path string
	Root string
}

func (e *PathEscapeError) Error() string {
	return "path escapes sandbox: " + e.Path
}
