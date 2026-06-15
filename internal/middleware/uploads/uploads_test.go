package uploads

import (
	"testing"
)

func TestHookName(t *testing.T) {
	m := New(DefaultConfig(), nil)
	if m.HookName() != "uploads" {
		t.Errorf("HookName() = %q, want uploads", m.HookName())
	}
}

func TestFindFileRef(t *testing.T) {
	tests := []struct {
		input string
		want  int
	}{
		{`no file ref here`, -1},
		{`{"type":"file","filename":"test.txt"}`, 0},
		{`before {"type":"file","filename":"test.txt"} after`, 7},
		{`{"type": "file", "filename":"test.txt"}`, 0},
	}
	for _, tc := range tests {
		got := findFileRef(tc.input)
		if got != tc.want {
			t.Errorf("findFileRef(%q) = %d, want %d", tc.input, got, tc.want)
		}
	}
}

func TestFindJSONEnd(t *testing.T) {
	tests := []struct {
		input string
		want  int
	}{
		{`{"a":1}`, 7},
		{`{"a":"hello"}`, 13},
		{`{"a":{"b":2}}`, 13},
		{`not json`, -1},
		{`{`, -1},
	}
	for _, tc := range tests {
		got := findJSONEnd(tc.input)
		if got != tc.want {
			t.Errorf("findJSONEnd(%q) = %d, want %d", tc.input, got, tc.want)
		}
	}
}

func TestExtractFilename(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{`{"type":"file","filename":"test.txt"}`, "test.txt"},
		{`{"type":"file","file_name":"data.csv"}`, "data.csv"},
		{`{"type":"file","name":"report.md"}`, "report.md"},
		{`{"type":"file"}`, ""},
	}
	for _, tc := range tests {
		got := extractFilename(tc.input)
		if got != tc.want {
			t.Errorf("extractFilename(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestIsTextFile(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{"test.txt", true},
		{"readme.md", true},
		{"data.json", true},
		{"image.png", false},
		{"archive.zip", false},
		{"script.go", true},
	}
	for _, tc := range tests {
		got := isTextFile(tc.name)
		if got != tc.want {
			t.Errorf("isTextFile(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}
