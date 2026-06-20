package sqlite

import (
	"context"
	"fmt"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
)

func TestSaveAndGetCheckpoint(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	meta, _ := store.CreateThread(context.Background(), "default", nil)

	s := state.State{
		Messages: []message.Message{
			message.NewUserMessage("hello"),
			message.NewAssistantTextMessage("hi there"),
		},
		Title: "Test Thread",
	}
	ckptID, err := store.SaveCheckpoint(context.Background(), meta.ID, s, "")
	if err != nil {
		t.Fatalf("SaveCheckpoint: %v", err)
	}
	if ckptID == "" {
		t.Fatal("expected checkpoint ID")
	}

	cp, err := store.GetCheckpoint(context.Background(), ckptID)
	if err != nil {
		t.Fatalf("GetCheckpoint: %v", err)
	}
	if cp == nil {
		t.Fatal("checkpoint not found")
	}
	if cp.ThreadID != meta.ID {
		t.Errorf("ThreadID = %q, want %q", cp.ThreadID, meta.ID)
	}
	if cp.State.Title != "Test Thread" {
		t.Errorf("Title = %q", cp.State.Title)
	}
	if len(cp.State.Messages) != 2 {
		t.Errorf("Messages count = %d, want 2", len(cp.State.Messages))
	}
}

func TestListCheckpoints(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	meta, _ := store.CreateThread(context.Background(), "default", nil)

	// Save multiple checkpoints with distinct titles.
	for i := 0; i < 5; i++ {
		s := state.State{
			Messages: []message.Message{
				message.NewUserMessage("hello"),
			},
			Title: fmt.Sprintf("Checkpoint %d", i),
		}
		_, err := store.SaveCheckpoint(context.Background(), meta.ID, s, "")
		if err != nil {
			t.Fatalf("SaveCheckpoint %d: %v", i, err)
		}
	}

	// List with limit.
	checkpoints, err := store.ListCheckpoints(context.Background(), meta.ID, 3)
	if err != nil {
		t.Fatalf("ListCheckpoints: %v", err)
	}
	if len(checkpoints) != 3 {
		t.Errorf("expected 3 checkpoints, got %d", len(checkpoints))
	}

	// Should be newest first — verify by title (seq ordering).
	if checkpoints[0].State.Title != "Checkpoint 4" {
		t.Errorf("expected newest (Checkpoint 4), got %q", checkpoints[0].State.Title)
	}
	if checkpoints[1].State.Title != "Checkpoint 3" {
		t.Errorf("expected second-newest (Checkpoint 3), got %q", checkpoints[1].State.Title)
	}
}

func TestListCheckpointsEmpty(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	meta, _ := store.CreateThread(context.Background(), "default", nil)

	checkpoints, err := store.ListCheckpoints(context.Background(), meta.ID, 10)
	if err != nil {
		t.Fatalf("ListCheckpoints: %v", err)
	}
	if len(checkpoints) != 0 {
		t.Errorf("expected 0 checkpoints, got %d", len(checkpoints))
	}
}

func TestGetCheckpointNotFound(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	cp, err := store.GetCheckpoint(context.Background(), "nonexistent")
	if err != nil {
		t.Fatalf("GetCheckpoint: %v", err)
	}
	if cp != nil {
		t.Error("expected nil for nonexistent checkpoint")
	}
}

func TestGetCheckpointBeforeMessage(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	meta, _ := store.CreateThread(context.Background(), "default", nil)

	// Save checkpoint 1: only user message.
	userMsg := message.NewUserMessage("hello")
	s1 := state.State{
		Messages: []message.Message{userMsg},
		Title:    "Before Assistant",
	}
	store.SaveCheckpoint(context.Background(), meta.ID, s1, "")

	// Save checkpoint 2: user + assistant message.
	asstMsg := message.NewAssistantTextMessage("hi there")
	s2 := state.State{
		Messages: []message.Message{userMsg, asstMsg},
		Title:    "After Assistant",
	}
	store.SaveCheckpoint(context.Background(), meta.ID, s2, "ckpt-1")

	// Find checkpoint before the assistant message.
	cp, err := store.GetCheckpointBeforeMessage(context.Background(), meta.ID, asstMsg.ID)
	if err != nil {
		t.Fatalf("GetCheckpointBeforeMessage: %v", err)
	}
	if cp == nil {
		t.Fatal("expected checkpoint before message")
	}
	// The checkpoint should contain the user message but NOT the assistant message.
	if len(cp.State.Messages) != 1 {
		t.Errorf("expected 1 message in prior checkpoint, got %d", len(cp.State.Messages))
	}
	if cp.State.Messages[0].ID != userMsg.ID {
		t.Errorf("expected user message ID %q, got %q", userMsg.ID, cp.State.Messages[0].ID)
	}
}

func TestCheckpointParentChain(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	meta, _ := store.CreateThread(context.Background(), "default", nil)

	// Save first checkpoint with no parent.
	s1 := state.State{Title: "First", Messages: []message.Message{message.NewUserMessage("a")}}
	ckpt1, err := store.SaveCheckpoint(context.Background(), meta.ID, s1, "")
	if err != nil {
		t.Fatalf("SaveCheckpoint 1: %v", err)
	}

	// Save second checkpoint with first as parent.
	s2 := state.State{Title: "Second", Messages: []message.Message{message.NewUserMessage("a"), message.NewAssistantTextMessage("b")}}
	ckpt2, err := store.SaveCheckpoint(context.Background(), meta.ID, s2, ckpt1)
	if err != nil {
		t.Fatalf("SaveCheckpoint 2: %v", err)
	}

	// Verify parent chain.
	cp1, _ := store.GetCheckpoint(context.Background(), ckpt1)
	if cp1.ParentID != "" {
		t.Errorf("first checkpoint parent_id = %q, want empty", cp1.ParentID)
	}

	cp2, _ := store.GetCheckpoint(context.Background(), ckpt2)
	if cp2.ParentID != ckpt1 {
		t.Errorf("second checkpoint parent_id = %q, want %q", cp2.ParentID, ckpt1)
	}

	// Verify history has parent_checkpoint_id.
	checkpoints, _ := store.ListCheckpoints(context.Background(), meta.ID, 10)
	if len(checkpoints) != 2 {
		t.Fatalf("expected 2 checkpoints, got %d", len(checkpoints))
	}
	// Newest first.
	if checkpoints[0].ParentID != ckpt1 {
		t.Errorf("newest checkpoint parent_id = %q, want %q", checkpoints[0].ParentID, ckpt1)
	}
	if checkpoints[1].ParentID != "" {
		t.Errorf("oldest checkpoint parent_id = %q, want empty", checkpoints[1].ParentID)
	}
}

func TestGetLatestCheckpointID(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	meta, _ := store.CreateThread(context.Background(), "default", nil)

	// No checkpoints yet.
	id, err := store.GetLatestCheckpointID(context.Background(), meta.ID)
	if err != nil {
		t.Fatalf("GetLatestCheckpointID: %v", err)
	}
	if id != "" {
		t.Errorf("expected empty ID, got %q", id)
	}

	// Save a checkpoint.
	s1 := state.State{Title: "First"}
	ckpt1, _ := store.SaveCheckpoint(context.Background(), meta.ID, s1, "")

	// Should return the first checkpoint.
	id, _ = store.GetLatestCheckpointID(context.Background(), meta.ID)
	if id != ckpt1 {
		t.Errorf("latest ID = %q, want %q", id, ckpt1)
	}

	// Save another checkpoint.
	s2 := state.State{Title: "Second"}
	ckpt2, _ := store.SaveCheckpoint(context.Background(), meta.ID, s2, ckpt1)

	// Should return the second checkpoint.
	id, _ = store.GetLatestCheckpointID(context.Background(), meta.ID)
	if id != ckpt2 {
		t.Errorf("latest ID = %q, want %q", id, ckpt2)
	}
}

func TestRestoreFromCheckpoint(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	meta, _ := store.CreateThread(ctx, "default", nil)

	// Save initial state with user message.
	s1 := state.State{
		Title:    "Before",
		Messages: []message.Message{message.NewUserMessage("hello")},
	}
	ckpt1, _ := store.SaveCheckpoint(ctx, meta.ID, s1, "")
	store.UpdateThread(ctx, meta.ID, s1)

	// Save state with both user and assistant message.
	s2 := state.State{
		Title:    "After",
		Messages: []message.Message{message.NewUserMessage("hello"), message.NewAssistantTextMessage("hi")},
	}
	_, _ = store.SaveCheckpoint(ctx, meta.ID, s2, ckpt1)
	store.UpdateThread(ctx, meta.ID, s2)

	// Restore from checkpoint 1 (before assistant message).
	cp, err := store.GetCheckpoint(ctx, ckpt1)
	if err != nil {
		t.Fatalf("GetCheckpoint: %v", err)
	}
	if err := store.UpdateThread(ctx, meta.ID, cp.State); err != nil {
		t.Fatalf("UpdateThread restore: %v", err)
	}

	// Verify the thread now has only the user message.
	_, restored, _ := store.GetThread(ctx, meta.ID)
	if len(restored.Messages) != 1 {
		t.Errorf("restored messages count = %d, want 1", len(restored.Messages))
	}
	if restored.Title != "Before" {
		t.Errorf("restored title = %q, want 'Before'", restored.Title)
	}
}
