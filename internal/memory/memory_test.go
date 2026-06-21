package memory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestEmpty(t *testing.T) {
	d := Empty()
	if d.Version != "1.0" {
		t.Errorf("Empty().Version = %q, want %q", d.Version, "1.0")
	}
	if d.LastUpdated == "" {
		t.Error("Empty().LastUpdated is empty")
	}
	if d.Facts == nil {
		t.Error("Empty().Facts is nil, want empty slice")
	}
	if len(d.Facts) != 0 {
		t.Errorf("Empty().Facts has %d items, want 0", len(d.Facts))
	}
}

func TestStorageSaveLoad(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	// Load empty returns empty data.
	d := s.Load("default")
	if d.Version != "1.0" {
		t.Errorf("Load empty: Version = %q", d.Version)
	}

	// Save and reload.
	d.User.WorkContext = ContextSection{Summary: "I write Go code", UpdatedAt: "2026-01-01"}
	if err := s.Save("default", d); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded := s.Load("default")
	if loaded.User.WorkContext.Summary != "I write Go code" {
		t.Errorf("Load after Save: WorkContext.Summary = %q", loaded.User.WorkContext.Summary)
	}

	// Verify file exists on disk.
	if _, err := os.Stat(filepath.Join(dir, "memory.json")); err != nil {
		t.Errorf("memory.json not found: %v", err)
	}
}

func TestStoragePerUser(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	d1 := Empty()
	d1.User.WorkContext = ContextSection{Summary: "User 1 context"}
	s.Save("alice", d1)

	d2 := Empty()
	d2.User.WorkContext = ContextSection{Summary: "User 2 context"}
	s.Save("bob", d2)

	loaded1 := s.Load("alice")
	loaded2 := s.Load("bob")
	if loaded1.User.WorkContext.Summary != "User 1 context" {
		t.Errorf("alice: %q", loaded1.User.WorkContext.Summary)
	}
	if loaded2.User.WorkContext.Summary != "User 2 context" {
		t.Errorf("bob: %q", loaded2.User.WorkContext.Summary)
	}
}

func TestStorageCreateFact(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	d, err := s.CreateFact("default", "prefers dark mode", "preference", 0.9)
	if err != nil {
		t.Fatalf("CreateFact: %v", err)
	}

	if len(d.Facts) != 1 {
		t.Fatalf("Facts count = %d, want 1", len(d.Facts))
	}
	f := d.Facts[0]
	if f.Content != "prefers dark mode" {
		t.Errorf("Content = %q", f.Content)
	}
	if f.Category != "preference" {
		t.Errorf("Category = %q", f.Category)
	}
	if f.Confidence != 0.9 {
		t.Errorf("Confidence = %f", f.Confidence)
	}
	if f.ID == "" {
		t.Error("ID is empty")
	}
	if f.Source != "manual" {
		t.Errorf("Source = %q", f.Source)
	}
}

func TestStorageCreateFactValidation(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	_, err := s.CreateFact("default", "", "preference", 0.9)
	if err == nil {
		t.Error("empty content should fail")
	}

	_, err = s.CreateFact("default", "valid", "preference", 1.5)
	if err == nil {
		t.Error("confidence > 1 should fail")
	}

	_, err = s.CreateFact("default", "valid", "", 0.8)
	if err != nil {
		t.Errorf("empty category should default to 'context': %v", err)
	}
}

func TestStorageDeleteFact(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	d, _ := s.CreateFact("default", "fact1", "context", 0.8)
	factID := d.Facts[0].ID

	d, err := s.DeleteFact("default", factID)
	if err != nil {
		t.Fatalf("DeleteFact: %v", err)
	}
	if len(d.Facts) != 0 {
		t.Errorf("Facts count = %d, want 0", len(d.Facts))
	}

	_, err = s.DeleteFact("default", "nonexistent")
	if err == nil {
		t.Error("deleting nonexistent fact should fail")
	}
}

func TestStorageUpdateFact(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	d, _ := s.CreateFact("default", "old content", "context", 0.7)
	factID := d.Facts[0].ID

	newContent := "new content"
	newCategory := "preference"
	newConf := 0.95
	d, err := s.UpdateFact("default", factID, &newContent, &newCategory, &newConf)
	if err != nil {
		t.Fatalf("UpdateFact: %v", err)
	}

	f := d.Facts[0]
	if f.Content != "new content" {
		t.Errorf("Content = %q", f.Content)
	}
	if f.Category != "preference" {
		t.Errorf("Category = %q", f.Category)
	}
	if f.Confidence != 0.95 {
		t.Errorf("Confidence = %f", f.Confidence)
	}

	// Partial update.
	partialContent := "partial update"
	d, err = s.UpdateFact("default", factID, &partialContent, nil, nil)
	if err != nil {
		t.Fatalf("partial UpdateFact: %v", err)
	}
	if d.Facts[0].Content != "partial update" {
		t.Errorf("Content = %q", d.Facts[0].Content)
	}
	if d.Facts[0].Category != "preference" {
		t.Errorf("Category should remain 'preference', got %q", d.Facts[0].Category)
	}
}

func TestStorageClear(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	s.CreateFact("default", "fact1", "context", 0.8)
	s.CreateFact("default", "fact2", "context", 0.9)

	d, err := s.Clear("default")
	if err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if len(d.Facts) != 0 {
		t.Errorf("Facts count = %d, want 0", len(d.Facts))
	}
	if d.User.WorkContext.Summary != "" {
		t.Error("WorkContext should be cleared")
	}
}

func TestStorageCorruptFile(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	// Write corrupt JSON.
	os.MkdirAll(dir, 0755)
	os.WriteFile(filepath.Join(dir, "memory.json"), []byte("not json"), 0644)

	d := s.Load("default")
	if d.Version != "1.0" {
		t.Errorf("corrupt file should return Empty(), got Version = %q", d.Version)
	}
}

func TestStorageAtomicWrite(t *testing.T) {
	dir := t.TempDir()
	s := NewStorage(dir)

	d := Empty()
	d.User.WorkContext = ContextSection{Summary: "test atomicity"}
	if err := s.Save("default", d); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// No .tmp file should remain.
	if _, err := os.Stat(filepath.Join(dir, "memory.json.tmp")); err == nil {
		t.Error("temp file should not exist after save")
	}

	// Verify valid JSON.
	data, err := os.ReadFile(filepath.Join(dir, "memory.json"))
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	var parsed Data
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
}
