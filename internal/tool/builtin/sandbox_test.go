package builtin

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSandboxResolvePath(t *testing.T) {
	dir := t.TempDir()
	sb, err := NewSandbox(dir)
	if err != nil {
		t.Fatalf("new sandbox: %v", err)
	}

	// Normal relative path.
	resolved, err := sb.ResolvePath("/outputs/report.md")
	if err != nil {
		t.Fatalf("resolve path: %v", err)
	}
	expected := filepath.Join(dir, "outputs", "report.md")
	if resolved != expected {
		t.Fatalf("expected %q, got %q", expected, resolved)
	}
}

func TestSandboxResolvePathRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	sb, err := NewSandbox(dir)
	if err != nil {
		t.Fatalf("new sandbox: %v", err)
	}

	_, err = sb.ResolvePath("/../../../etc/passwd")
	if err == nil {
		t.Fatal("expected error for path traversal")
	}
	if _, ok := err.(*PathEscapeError); !ok {
		t.Fatalf("expected PathEscapeError, got %T: %v", err, err)
	}
}

func TestSandboxResolvePathRejectsDotDot(t *testing.T) {
	dir := t.TempDir()
	sb, _ := NewSandbox(dir)

	_, err := sb.ResolvePath("/foo/../../etc/passwd")
	if err == nil {
		t.Fatal("expected error for .. traversal")
	}
}

func TestSandboxVirtualPath(t *testing.T) {
	dir := t.TempDir()
	sb, _ := NewSandbox(dir)

	virtual := sb.VirtualPath(filepath.Join(dir, "outputs", "report.md"))
	if virtual != "/outputs/report.md" {
		t.Fatalf("expected '/outputs/report.md', got %q", virtual)
	}
}

func TestSandboxEnsureDir(t *testing.T) {
	dir := t.TempDir()
	sb, _ := NewSandbox(dir)

	// EnsureDir takes a file path and creates the parent directory.
	if err := sb.EnsureDir("/outputs/sub/deep/file.txt"); err != nil {
		t.Fatalf("ensure dir: %v", err)
	}

	resolved, err := sb.ResolvePath("/outputs/sub/deep/file.txt")
	if err != nil {
		t.Fatalf("resolve after ensure: %v", err)
	}

	// The parent directory should exist.
	dirPath := filepath.Dir(resolved)
	if _, err := os.Stat(dirPath); os.IsNotExist(err) {
		t.Fatal("expected directory to exist")
	}
}

func TestNewSandboxCreatesDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "newdir")
	sb, err := NewSandbox(dir)
	if err != nil {
		t.Fatalf("new sandbox: %v", err)
	}
	if sb.Root != dir {
		t.Fatalf("expected root %q, got %q", dir, sb.Root)
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		t.Fatal("expected sandbox directory to be created")
	}
}

func TestIsWithinDir(t *testing.T) {
	tests := []struct {
		path string
		dir  string
		want bool
	}{
		{"/tmp/sandbox/file.txt", "/tmp/sandbox", true},
		{"/tmp/sandbox", "/tmp/sandbox", true},
		{"/tmp/sandboxother/file.txt", "/tmp/sandbox", false},
		{"/tmp/other/file.txt", "/tmp/sandbox", false},
	}
	for _, tc := range tests {
		got := isWithinDir(tc.path, tc.dir)
		if got != tc.want {
			t.Errorf("isWithinDir(%q, %q) = %v, want %v", tc.path, tc.dir, got, tc.want)
		}
	}
}
