// Package sqlite provides checkpoint persistence for thread state snapshots.
//
// A checkpoint captures the full thread state at a point in time, allowing
// the agent to rewind to any prior turn (for regeneration) or to list
// the history of state changes.
package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/gateway"
)



const checkpointSchema = `
CREATE TABLE IF NOT EXISTS checkpoints (
    checkpoint_id TEXT PRIMARY KEY,
    thread_id     TEXT NOT NULL,
    parent_id     TEXT NOT NULL DEFAULT '',
    state         TEXT NOT NULL,
    seq           INTEGER NOT NULL,
    created_at    DATETIME NOT NULL DEFAULT (datetime('now')),
    FOREIGN KEY (thread_id) REFERENCES threads(thread_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_checkpoints_thread_id ON checkpoints(thread_id);
CREATE INDEX IF NOT EXISTS idx_checkpoints_thread_seq ON checkpoints(thread_id, seq);
`

const checkpointMigrate = `
ALTER TABLE checkpoints ADD COLUMN seq INTEGER NOT NULL DEFAULT 0;
`

const checkpointMigrateParentID = `
ALTER TABLE checkpoints ADD COLUMN parent_id TEXT NOT NULL DEFAULT '';
`

// SaveCheckpoint persists a state snapshot for the given thread.
// parentID is the checkpoint ID of the previous state (empty for the first).
func (s *Store) SaveCheckpoint(ctx context.Context, threadID string, st state.State, parentID string) (string, error) {
	// Ensure the checkpoints table exists.
	if _, err := s.db.ExecContext(ctx, checkpointSchema); err != nil {
		return "", fmt.Errorf("ensure checkpoint schema: %w", err)
	}
	// Try to add seq column (idempotent — ignored if already exists).
	s.db.ExecContext(ctx, checkpointMigrate)
	// Try to add parent_id column (idempotent — ignored if already exists).
	s.db.ExecContext(ctx, checkpointMigrateParentID)

	checkpointID := fmt.Sprintf("ckpt-%d", time.Now().UnixNano())
	stateJSON, err := json.Marshal(st)
	if err != nil {
		return "", fmt.Errorf("marshal state: %w", err)
	}

	// Get the next sequence number for this thread.
	var maxSeq sql.NullInt64
	s.db.QueryRowContext(ctx,
		"SELECT MAX(seq) FROM checkpoints WHERE thread_id = ?",
		threadID,
	).Scan(&maxSeq)
	nextSeq := 1
	if maxSeq.Valid {
		nextSeq = int(maxSeq.Int64) + 1
	}

	_, err = s.db.ExecContext(ctx,
		"INSERT INTO checkpoints (checkpoint_id, thread_id, parent_id, state, seq) VALUES (?, ?, ?, ?, ?)",
		checkpointID, threadID, parentID, string(stateJSON), nextSeq,
	)
	if err != nil {
		return "", fmt.Errorf("insert checkpoint: %w", err)
	}
	return checkpointID, nil
}

// ListCheckpoints returns checkpoints for a thread, newest first.
func (s *Store) ListCheckpoints(ctx context.Context, threadID string, limit int) ([]gateway.Checkpoint, error) {
	if _, err := s.db.ExecContext(ctx, checkpointSchema); err != nil {
		return nil, fmt.Errorf("ensure checkpoint schema: %w", err)
	}

	if limit <= 0 {
		limit = 10
	}

	rows, err := s.db.QueryContext(ctx,
		"SELECT checkpoint_id, parent_id, state, created_at FROM checkpoints WHERE thread_id = ? ORDER BY seq DESC LIMIT ?",
		threadID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("query checkpoints: %w", err)
	}
	defer rows.Close()

	var checkpoints []gateway.Checkpoint
	for rows.Next() {
		var cp gateway.Checkpoint
		var stateJSON, createdAt string
		if err := rows.Scan(&cp.ID, &cp.ParentID, &stateJSON, &createdAt); err != nil {
			return nil, fmt.Errorf("scan checkpoint: %w", err)
		}
		if err := json.Unmarshal([]byte(stateJSON), &cp.State); err != nil {
			return nil, fmt.Errorf("unmarshal checkpoint state: %w", err)
		}
		cp.ThreadID = threadID
		cp.CreatedAt = parseTime(createdAt)
		checkpoints = append(checkpoints, cp)
	}
	return checkpoints, rows.Err()
}

// GetCheckpoint returns a specific checkpoint by ID.
func (s *Store) GetCheckpoint(ctx context.Context, checkpointID string) (*gateway.Checkpoint, error) {
	if _, err := s.db.ExecContext(ctx, checkpointSchema); err != nil {
		return nil, fmt.Errorf("ensure checkpoint schema: %w", err)
	}

	var cp gateway.Checkpoint
	var stateJSON, createdAt string
	err := s.db.QueryRowContext(ctx,
		"SELECT checkpoint_id, thread_id, parent_id, state, created_at FROM checkpoints WHERE checkpoint_id = ?",
		checkpointID,
	).Scan(&cp.ID, &cp.ThreadID, &cp.ParentID, &stateJSON, &createdAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query checkpoint: %w", err)
	}
	if err := json.Unmarshal([]byte(stateJSON), &cp.State); err != nil {
		return nil, fmt.Errorf("unmarshal checkpoint state: %w", err)
	}
	cp.CreatedAt = parseTime(createdAt)
	return &cp, nil
}

// DeleteCheckpointsAfter removes all checkpoints for a thread that were
// created at or after the given time.  Used during regeneration to
// discard future history.
func (s *Store) DeleteCheckpointsAfter(ctx context.Context, threadID string, after time.Time) error {
	if _, err := s.db.ExecContext(ctx, checkpointSchema); err != nil {
		return fmt.Errorf("ensure checkpoint schema: %w", err)
	}

	_, err := s.db.ExecContext(ctx,
		"DELETE FROM checkpoints WHERE thread_id = ? AND created_at > ?",
		threadID, after.UTC().Format("2006-01-02 15:04:05"),
	)
	if err != nil {
		return fmt.Errorf("delete checkpoints: %w", err)
	}
	return nil
}

// GetLatestCheckpointID returns the checkpoint_id of the most recent
// checkpoint for a thread, or empty string if none exists.
func (s *Store) GetLatestCheckpointID(ctx context.Context, threadID string) (string, error) {
	if _, err := s.db.ExecContext(ctx, checkpointSchema); err != nil {
		return "", fmt.Errorf("ensure checkpoint schema: %w", err)
	}

	var id string
	err := s.db.QueryRowContext(ctx,
		"SELECT checkpoint_id FROM checkpoints WHERE thread_id = ? ORDER BY seq DESC LIMIT 1",
		threadID,
	).Scan(&id)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("query latest checkpoint: %w", err)
	}
	return id, nil
}

// GetCheckpointBeforeMessage finds the most recent checkpoint whose messages
// do NOT contain the given message ID.  This is the checkpoint to roll
// back to when regenerating from an assistant message.
func (s *Store) GetCheckpointBeforeMessage(ctx context.Context, threadID string, messageID string) (*gateway.Checkpoint, error) {
	checkpoints, err := s.ListCheckpoints(ctx, threadID, 50)
	if err != nil {
		return nil, err
	}

	// Walk from newest to oldest, find the first checkpoint that does NOT
	// contain the target message ID.  This is the state right before the
	// assistant message was generated.
	for _, cp := range checkpoints {
		found := false
		for _, msg := range cp.State.Messages {
			if msg.ID == messageID {
				found = true
				break
			}
		}
		if !found {
			return &cp, nil
		}
	}

	// If all checkpoints contain the message, return the oldest one.
	if len(checkpoints) > 0 {
		return &checkpoints[len(checkpoints)-1], nil
	}
	return nil, nil
}
