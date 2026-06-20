// Package sqlite implements the gateway.Store interface using SQLite.
//
// For the MVP, each thread's full state is stored as a JSON blob.  This is
// simple and sufficient for single-node deployments.  A future iteration
// can normalise the schema for query performance or switch to Postgres.
package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/auth"
	"github.com/alaninnovates/maia/internal/gateway"

	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

// Store implements gateway.Store backed by SQLite.
type Store struct {
	db *sql.DB
}

// New creates a new SQLite store.  It opens the database at the given DSN
// and runs schema migrations.
func New(dsn string) (*Store, error) {
	db, err := sql.Open("sqlite", dsn+"?_journal_mode=WAL&_busy_timeout=5000")
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

// Close closes the database connection.
func (s *Store) Close() error {
	return s.db.Close()
}

// DB returns the underlying *sql.DB for direct access (e.g. journal flushing).
func (s *Store) DB() *sql.DB {
	return s.db
}

// ---------------------------------------------------------------------------
// Schema
// ---------------------------------------------------------------------------

const schema = `
CREATE TABLE IF NOT EXISTS threads (
    thread_id   TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL,
    state       TEXT NOT NULL DEFAULT '{}',
    metadata    TEXT NOT NULL DEFAULT '{}',
    status      TEXT NOT NULL DEFAULT 'idle',
    created_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    updated_at  DATETIME NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_threads_user_id ON threads(user_id);

CREATE TABLE IF NOT EXISTS runs (
    run_id        TEXT PRIMARY KEY,
    thread_id     TEXT NOT NULL,
    assistant_id  TEXT NOT NULL DEFAULT 'lead_agent',
    status        TEXT NOT NULL DEFAULT 'pending',
    metadata      TEXT NOT NULL DEFAULT '{}',
    created_at    DATETIME NOT NULL DEFAULT (datetime('now')),
    updated_at    DATETIME NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_runs_thread_id ON runs(thread_id);

CREATE TABLE IF NOT EXISTS feedback (
    feedback_id  TEXT PRIMARY KEY,
    run_id       TEXT NOT NULL,
    thread_id    TEXT NOT NULL,
    user_id      TEXT NOT NULL,
    rating       INTEGER NOT NULL,
    comment      TEXT NOT NULL DEFAULT '',
    created_at   DATETIME NOT NULL DEFAULT (datetime('now')),
    UNIQUE(run_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_feedback_run_id ON feedback(run_id);

CREATE TABLE IF NOT EXISTS oidc_states (
    state         TEXT PRIMARY KEY,
    provider_id   TEXT NOT NULL,
    code_verifier TEXT NOT NULL DEFAULT '',
    redirect_url  TEXT NOT NULL DEFAULT '',
    created_at    DATETIME NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE IF NOT EXISTS users (
    user_id        TEXT PRIMARY KEY,
    name           TEXT NOT NULL DEFAULT '',
    email          TEXT NOT NULL DEFAULT '',
    role           TEXT NOT NULL DEFAULT 'user',
    password_hash  TEXT NOT NULL DEFAULT '',
    created_at     DATETIME NOT NULL DEFAULT (datetime('now')),
    updated_at     DATETIME NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_users_email ON users(email);

CREATE TABLE IF NOT EXISTS channel_mappings (
    mapping_id  INTEGER PRIMARY KEY AUTOINCREMENT,
    channel     TEXT NOT NULL,
    chat_id     TEXT NOT NULL,
    topic_id    TEXT NOT NULL DEFAULT '',
    thread_id   TEXT NOT NULL,
    user_id     TEXT NOT NULL DEFAULT '',
    created_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    updated_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    UNIQUE(channel, chat_id, topic_id)
);
CREATE INDEX IF NOT EXISTS idx_channel_mappings_thread ON channel_mappings(thread_id);

CREATE TABLE IF NOT EXISTS channel_connections (
    connection_id        TEXT PRIMARY KEY,
    owner_user_id        TEXT NOT NULL,
    provider             TEXT NOT NULL,
    status               TEXT NOT NULL DEFAULT 'connected',
    external_account_id  TEXT NOT NULL DEFAULT '',
    external_account_name TEXT NOT NULL DEFAULT '',
    workspace_id         TEXT NOT NULL DEFAULT '',
    workspace_name       TEXT NOT NULL DEFAULT '',
    scopes               TEXT NOT NULL DEFAULT '[]',
    metadata             TEXT NOT NULL DEFAULT '{}',
    created_at           DATETIME NOT NULL DEFAULT (datetime('now')),
    updated_at           DATETIME NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_channel_connections_owner ON channel_connections(owner_user_id);
CREATE INDEX IF NOT EXISTS idx_channel_connections_provider ON channel_connections(provider);

CREATE TABLE IF NOT EXISTS channel_oauth_states (
    state          TEXT PRIMARY KEY,
    owner_user_id  TEXT NOT NULL,
    provider       TEXT NOT NULL,
    expires_at     DATETIME NOT NULL,
    created_at     DATETIME NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_channel_oauth_states_owner ON channel_oauth_states(owner_user_id, provider);
`

// migrate creates all tables and indexes.  Uses IF NOT EXISTS so it's
// idempotent — safe to run on every startup.  During development, just
// delete maia.db to start fresh.
func (s *Store) migrate() error {
	_, err := s.db.Exec(schema)
	return err
}

// parseTime parses a timestamp string from SQLite.  The go-sqlite3 driver
// may return timestamps in either "2006-01-02 15:04:05" (native SQLite
// datetime) or RFC3339 format depending on DSN parameters and version.
// This helper handles both.
func parseTime(s string) time.Time {
	for _, layout := range []string{
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02T15:04:05Z",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// ---------------------------------------------------------------------------
// gateway.Store implementation
// ---------------------------------------------------------------------------

// CreateThread creates a new thread and returns its metadata.
func (s *Store) CreateThread(ctx context.Context, userID string, metadata map[string]any, threadID ...string) (gateway.ThreadMeta, error) {
	id := fmt.Sprintf("thread-%d", time.Now().UnixNano())
	if len(threadID) > 0 && threadID[0] != "" {
		id = threadID[0]
	}

	// If a specific thread ID was requested, check if it already exists.
	// This supports the frontend's "ensure thread exists before streaming"
	// pattern — a duplicate create returns the existing thread instead of
	// failing with a UNIQUE constraint error.
	if len(threadID) > 0 && threadID[0] != "" {
		existing, state, err := s.GetThread(ctx, id)
		if err == nil {
			// Thread already exists — return it as-is.
			_ = state
			return existing, nil
		}
	}

	emptyState, err := json.Marshal(state.State{})
	if err != nil {
		return gateway.ThreadMeta{}, fmt.Errorf("marshal empty state: %w", err)
	}

	// Ensure metadata is never nil — the frontend expects {} not null.
	if metadata == nil {
		metadata = map[string]any{}
	}

	metaJSON, err := json.Marshal(metadata)
	if err != nil {
		metaJSON = []byte("{}")
	}

	_, err = s.db.ExecContext(ctx,
		"INSERT INTO threads (thread_id, user_id, state, metadata, status) VALUES (?, ?, ?, ?, 'idle')",
		id, userID, string(emptyState), string(metaJSON),
	)
	if err != nil {
		return gateway.ThreadMeta{}, fmt.Errorf("insert thread: %w", err)
	}

	now := time.Now().UTC()
	return gateway.ThreadMeta{
		ID:        id,
		CreatedAt: now,
		UpdatedAt: now,
		Metadata:  metadata,
		Status:    "idle",
	}, nil
}

// GetThread returns the thread state and metadata.
func (s *Store) GetThread(ctx context.Context, threadID string) (gateway.ThreadMeta, state.State, error) {
	var stateJSON, metadataJSON string
	var status, createdAt, updatedAt string
	err := s.db.QueryRowContext(ctx,
		"SELECT state, metadata, status, created_at, updated_at FROM threads WHERE thread_id = ?",
		threadID,
	).Scan(&stateJSON, &metadataJSON, &status, &createdAt, &updatedAt)
	if err != nil {
		return gateway.ThreadMeta{}, state.State{}, fmt.Errorf("query thread: %w", err)
	}

	var s2 state.State
	if err := json.Unmarshal([]byte(stateJSON), &s2); err != nil {
		return gateway.ThreadMeta{}, state.State{}, fmt.Errorf("unmarshal state: %w", err)
	}

	var metadata map[string]any
	if err := json.Unmarshal([]byte(metadataJSON), &metadata); err != nil {
		metadata = map[string]any{}
	}

	created := parseTime(createdAt)
	updated := parseTime(updatedAt)

	return gateway.ThreadMeta{
		ID:        threadID,
		Title:     s2.Title,
		CreatedAt: created,
		UpdatedAt: updated,
		Metadata:  metadata,
		Status:    status,
	}, s2, nil
}

// UpdateThread persists the thread state.
func (st *Store) UpdateThread(ctx context.Context, threadID string, s state.State) error {
	stateJSON, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}

	_, err = st.db.ExecContext(ctx,
		"UPDATE threads SET state = ?, status = 'idle', updated_at = datetime('now') WHERE thread_id = ?",
		string(stateJSON), threadID,
	)
	if err != nil {
		return fmt.Errorf("update thread: %w", err)
	}
	return nil
}

// UpdateThreadMeta updates thread metadata (e.g. rename).
func (st *Store) UpdateThreadMeta(ctx context.Context, threadID string, metadata map[string]any) error {
	metaJSON, err := json.Marshal(metadata)
	if err != nil {
		return fmt.Errorf("marshal metadata: %w", err)
	}

	_, err = st.db.ExecContext(ctx,
		"UPDATE threads SET metadata = ?, updated_at = datetime('now') WHERE thread_id = ?",
		string(metaJSON), threadID,
	)
	if err != nil {
		return fmt.Errorf("update thread meta: %w", err)
	}
	return nil
}

// SearchThreads returns threads matching the query.
func (s *Store) SearchThreads(ctx context.Context, userID string, query gateway.ThreadSearchQuery) ([]gateway.ThreadMeta, error) {
	q := "SELECT thread_id, state, metadata, status, created_at, updated_at FROM threads WHERE user_id = ?"
	args := []any{userID}

	if query.SortBy == "created_at" {
		q += " ORDER BY created_at"
	} else {
		q += " ORDER BY updated_at"
	}

	if query.SortOrder == "asc" {
		q += " ASC"
	} else {
		q += " DESC"
	}

	if query.Limit > 0 {
		q += " LIMIT ?"
		args = append(args, query.Limit)
	}
	if query.Offset > 0 {
		q += " OFFSET ?"
		args = append(args, query.Offset)
	}

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("query threads: %w", err)
	}
	defer rows.Close()

	var threads []gateway.ThreadMeta
	for rows.Next() {
		var meta gateway.ThreadMeta
		var stateJSON, metadataJSON, status, createdAt, updatedAt string
		if err := rows.Scan(&meta.ID, &stateJSON, &metadataJSON, &status, &createdAt, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan thread: %w", err)
		}

		// Extract title from state.
		var s2 state.State
		if err := json.Unmarshal([]byte(stateJSON), &s2); err == nil {
			meta.Title = s2.Title
		}

		var metadata map[string]any
		if err := json.Unmarshal([]byte(metadataJSON), &metadata); err != nil {
			metadata = map[string]any{}
		}

		meta.Metadata = metadata
		meta.Status = status
		meta.CreatedAt = parseTime(createdAt)
		meta.UpdatedAt = parseTime(updatedAt)
		threads = append(threads, meta)
	}
	return threads, rows.Err()
}

// DeleteThread removes a thread and its associated runs.
func (s *Store) DeleteThread(ctx context.Context, threadID string) error {
	// Delete runs first (foreign key constraint).
	_, _ = s.db.ExecContext(ctx, "DELETE FROM runs WHERE thread_id = ?", threadID)

	_, err := s.db.ExecContext(ctx,
		"DELETE FROM threads WHERE thread_id = ?",
		threadID,
	)
	if err != nil {
		return fmt.Errorf("delete thread: %w", err)
	}
	return nil
}

// ListRuns returns runs for a thread.
func (s *Store) ListRuns(ctx context.Context, threadID string) ([]gateway.RunMeta, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT run_id, thread_id, assistant_id, status, metadata, created_at, updated_at FROM runs WHERE thread_id = ? ORDER BY created_at DESC",
		threadID,
	)
	if err != nil {
		return nil, fmt.Errorf("query runs: %w", err)
	}
	defer rows.Close()

	var runs []gateway.RunMeta
	for rows.Next() {
		var rm gateway.RunMeta
		var metadataJSON, createdAt, updatedAt string
		if err := rows.Scan(&rm.RunID, &rm.ThreadID, &rm.AssistantID, &rm.Status, &metadataJSON, &createdAt, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan run: %w", err)
		}

		if err := json.Unmarshal([]byte(metadataJSON), &rm.Metadata); err != nil {
			rm.Metadata = map[string]any{}
		}

		rm.CreatedAt = parseTime(createdAt)
		rm.UpdatedAt = parseTime(updatedAt)
		runs = append(runs, rm)
	}
	return runs, rows.Err()
}

// CreateRun records a new run.
func (s *Store) CreateRun(ctx context.Context, threadID string, runID string, metadata map[string]any) error {
	metaJSON, err := json.Marshal(metadata)
	if err != nil {
		metaJSON = []byte("{}")
	}

	_, err = s.db.ExecContext(ctx,
		"INSERT INTO runs (run_id, thread_id, status, metadata) VALUES (?, ?, 'running', ?)",
		runID, threadID, string(metaJSON),
	)
	if err != nil {
		return fmt.Errorf("insert run: %w", err)
	}

	// Update thread status to busy.
	_, _ = s.db.ExecContext(ctx,
		"UPDATE threads SET status = 'busy', updated_at = datetime('now') WHERE thread_id = ?",
		threadID,
	)

	return nil
}

// UpdateRunStatus updates the status of a run.
func (s *Store) UpdateRunStatus(ctx context.Context, runID string, status string) error {
	_, err := s.db.ExecContext(ctx,
		"UPDATE runs SET status = ?, updated_at = datetime('now') WHERE run_id = ?",
		status, runID,
	)
	if err != nil {
		return fmt.Errorf("update run status: %w", err)
	}

	// If the run completed or was cancelled, update the thread status back to idle.
	if status == "success" || status == "error" || status == "cancelled" {
		var threadID string
		err := s.db.QueryRowContext(ctx,
			"SELECT thread_id FROM runs WHERE run_id = ?",
			runID,
		).Scan(&threadID)
		if err == nil {
			_, _ = s.db.ExecContext(ctx,
				"UPDATE threads SET status = 'idle', updated_at = datetime('now') WHERE thread_id = ?",
				threadID,
			)
		}
	}

	return nil
}

// ---------------------------------------------------------------------------
// Feedback
// ---------------------------------------------------------------------------

// SaveFeedback upserts feedback for a run.  If feedback already exists for
// this (run_id, user_id) pair, it is updated.  Returns the feedback ID.
func (s *Store) SaveFeedback(ctx context.Context, threadID, runID, userID string, rating int, comment string) (string, error) {
	feedbackID := fmt.Sprintf("fb-%d", time.Now().UnixNano())

	// Try UPDATE first (if existing feedback for this run+user).
	res, err := s.db.ExecContext(ctx,
		"UPDATE feedback SET rating = ?, comment = ? WHERE run_id = ? AND user_id = ?",
		rating, comment, runID, userID,
	)
	if err != nil {
		return "", fmt.Errorf("update feedback: %w", err)
	}

	if n, _ := res.RowsAffected(); n > 0 {
		// Updated existing — fetch the feedback_id.
		err := s.db.QueryRowContext(ctx,
			"SELECT feedback_id FROM feedback WHERE run_id = ? AND user_id = ?",
			runID, userID,
		).Scan(&feedbackID)
		if err != nil {
			return feedbackID, nil // Return the one we had.
		}
		return feedbackID, nil
	}

	// No existing row — INSERT.
	_, err = s.db.ExecContext(ctx,
		"INSERT INTO feedback (feedback_id, run_id, thread_id, user_id, rating, comment) VALUES (?, ?, ?, ?, ?, ?)",
		feedbackID, runID, threadID, userID, rating, comment,
	)
	if err != nil {
		return "", fmt.Errorf("insert feedback: %w", err)
	}
	return feedbackID, nil
}

// GetFeedback returns feedback for a run.
func (s *Store) GetFeedback(ctx context.Context, threadID, runID string) (*gateway.FeedbackRecord, error) {
	var fb gateway.FeedbackRecord
	var createdAt string
	err := s.db.QueryRowContext(ctx,
		"SELECT feedback_id, run_id, thread_id, user_id, rating, comment, created_at FROM feedback WHERE thread_id = ? AND run_id = ?",
		threadID, runID,
	).Scan(&fb.FeedbackID, &fb.RunID, &fb.ThreadID, &fb.UserID, &fb.Rating, &fb.Comment, &createdAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query feedback: %w", err)
	}
	fb.CreatedAt = parseTime(createdAt)
	return &fb, nil
}

// DeleteFeedback removes feedback for a run.
func (s *Store) DeleteFeedback(ctx context.Context, threadID, runID, userID string) error {
	res, err := s.db.ExecContext(ctx,
		"DELETE FROM feedback WHERE thread_id = ? AND run_id = ? AND user_id = ?",
		threadID, runID, userID,
	)
	if err != nil {
		return fmt.Errorf("delete feedback: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("feedback not found")
	}
	return nil
}

// ---------------------------------------------------------------------------
// OIDC State Persistence (implements auth.StateStore)
// ---------------------------------------------------------------------------

// SaveOIDCState persists an OIDC state entry via the auth.StateStore interface.
// It also cleans up expired states (older than ttl) before inserting.
func (s *Store) SaveOIDCState(ctx context.Context, entry any, ttl time.Duration) error {
	e, ok := entry.(auth.StateEntry)
	if !ok {
		return fmt.Errorf("expected auth.StateEntry, got %T", entry)
	}

	// Clean up expired states.
	if ttl > 0 {
		cutoff := time.Now().Add(-ttl).UTC().Format("2006-01-02T15:04:05Z")
		_, _ = s.db.ExecContext(ctx, "DELETE FROM oidc_states WHERE created_at < ?", cutoff)
	}

	_, err := s.db.ExecContext(ctx,
		"INSERT INTO oidc_states (state, provider_id, code_verifier, redirect_url, created_at) VALUES (?, ?, ?, ?, ?)",
		e.State, e.ProviderID, e.CodeVerifier, e.RedirectURL,
		e.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
	)
	if err != nil {
		return fmt.Errorf("insert oidc state: %w", err)
	}
	return nil
}

// GetOIDCState retrieves and deletes an OIDC state entry (consume-on-read
// to prevent replay attacks).  Returns nil if not found or expired.
func (s *Store) GetOIDCState(ctx context.Context, state string, ttl time.Duration) (*auth.StateEntry, error) {
	var entry auth.StateEntry
	var createdAt string

	err := s.db.QueryRowContext(ctx,
		"SELECT state, provider_id, code_verifier, redirect_url, created_at FROM oidc_states WHERE state = ?",
		state,
	).Scan(&entry.State, &entry.ProviderID, &entry.CodeVerifier, &entry.RedirectURL, &createdAt)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query oidc state: %w", err)
	}

	entry.CreatedAt = parseTime(createdAt)

	// Check TTL.
	if ttl > 0 && time.Since(entry.CreatedAt) > ttl {
		// Expired — delete and return nil.
		_, _ = s.db.ExecContext(ctx, "DELETE FROM oidc_states WHERE state = ?", state)
		return nil, nil
	}

	// Delete to prevent replay.
	_, _ = s.db.ExecContext(ctx, "DELETE FROM oidc_states WHERE state = ?", state)

	return &entry, nil
}

// SaveState implements auth.StateStore.
func (s *Store) SaveState(ctx context.Context, entry auth.StateEntry, ttl time.Duration) error {
	return s.SaveOIDCState(ctx, entry, ttl)
}

// LoadState implements auth.StateStore.
func (s *Store) LoadState(ctx context.Context, state string, ttl time.Duration) (*auth.StateEntry, error) {
	return s.GetOIDCState(ctx, state, ttl)
}

// ---------------------------------------------------------------------------
// SQLite-backed User Store (implements auth.UserStoreInterface)
// ---------------------------------------------------------------------------

// SQLiteUserStore implements auth.UserStoreInterface backed by the users table
// in the SQLite database.  Passwords are stored as bcrypt hashes.
type SQLiteUserStore struct {
	db *sql.DB
}

// NewSQLiteUserStore creates a new SQLite-backed user store using the same
// database as the main Store.  The users table must already exist (created
// by Store.migrate).
func NewSQLiteUserStore(s *Store) *SQLiteUserStore {
	return &SQLiteUserStore{db: s.db}
}

// Create adds a new user.  The Password field is hashed with bcrypt before
// storage.  Returns an error if the ID already exists.
func (s *SQLiteUserStore) Create(user *auth.User) error {
	// Hash the password if provided as plaintext.
	if user.Password != "" && user.PasswordHash == "" {
		hash, err := bcryptGenerateFromPassword([]byte(user.Password))
		if err != nil {
			return fmt.Errorf("hash password: %w", err)
		}
		user.PasswordHash = string(hash)
		user.Password = "" // Clear plaintext after hashing.
	}

	_, err := s.db.ExecContext(context.Background(),
		"INSERT INTO users (user_id, name, email, role, password_hash) VALUES (?, ?, ?, ?, ?)",
		user.ID, user.Name, user.Email, user.Role, user.PasswordHash,
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint") || strings.Contains(err.Error(), "PRIMARY KEY") {
			return fmt.Errorf("user %q already exists", user.ID)
		}
		return fmt.Errorf("insert user: %w", err)
	}
	return nil
}

// Get returns a user by ID.
func (s *SQLiteUserStore) Get(id string) (*auth.User, bool) {
	var u auth.User
	var passwordHash string
	err := s.db.QueryRowContext(context.Background(),
		"SELECT user_id, name, email, role, password_hash FROM users WHERE user_id = ?",
		id,
	).Scan(&u.ID, &u.Name, &u.Email, &u.Role, &passwordHash)
	if err != nil {
		return nil, false
	}
	u.PasswordHash = passwordHash
	return &u, true
}

// Update updates a user's fields.  Only non-empty fields are modified.
func (s *SQLiteUserStore) Update(id string, updates auth.User) error {
	u, ok := s.Get(id)
	if !ok {
		return fmt.Errorf("user %q not found", id)
	}

	if updates.Name != "" {
		u.Name = updates.Name
	}
	if updates.Email != "" {
		u.Email = updates.Email
	}
	if updates.Role != "" {
		u.Role = updates.Role
	}

	_, err := s.db.ExecContext(context.Background(),
		"UPDATE users SET name = ?, email = ?, role = ?, updated_at = datetime('now') WHERE user_id = ?",
		u.Name, u.Email, u.Role, id,
	)
	if err != nil {
		return fmt.Errorf("update user: %w", err)
	}
	return nil
}

// AuthenticatePassword checks a user's password against the stored bcrypt hash.
func (s *SQLiteUserStore) AuthenticatePassword(userID, password string) (*auth.User, error) {
	u, ok := s.Get(userID)
	if !ok {
		return nil, fmt.Errorf("user not found")
	}

	if u.PasswordHash == "" {
		return nil, fmt.Errorf("invalid password")
	}

	if err := bcryptCompareHashAndPassword([]byte(u.PasswordHash), []byte(password)); err != nil {
		return nil, fmt.Errorf("invalid password")
	}
	return u, nil
}

// ChangePassword updates a user's password after verifying the old one.
func (s *SQLiteUserStore) ChangePassword(userID, oldPassword, newPassword string) error {
	// Verify old password first.
	if _, err := s.AuthenticatePassword(userID, oldPassword); err != nil {
		return fmt.Errorf("current password incorrect")
	}

	hash, err := bcryptGenerateFromPassword([]byte(newPassword))
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}

	_, err = s.db.ExecContext(context.Background(),
		"UPDATE users SET password_hash = ?, updated_at = datetime('now') WHERE user_id = ?",
		string(hash), userID,
	)
	if err != nil {
		return fmt.Errorf("update password: %w", err)
	}
	return nil
}

// bcryptGenerateFromPassword and bcryptCompareHashAndPassword are thin wrappers
// around golang.org/x/crypto/bcrypt.  They exist so that tests can inject
// fakes if needed, but for now they just call the real bcrypt functions.
var (
	bcryptGenerateFromPassword = func(password []byte) ([]byte, error) {
		return bcrypt.GenerateFromPassword(password, bcrypt.DefaultCost)
	}
	bcryptCompareHashAndPassword = bcrypt.CompareHashAndPassword
)

// HasAdmin returns true if at least one admin user exists.
func (s *SQLiteUserStore) HasAdmin() bool {
	var count int
	err := s.db.QueryRowContext(context.Background(),
		"SELECT COUNT(*) FROM users WHERE role = 'admin' LIMIT 1",
	).Scan(&count)
	if err != nil {
		return false
	}
	return count > 0
}

// Ensure SQLiteUserStore implements auth.UserStoreInterface at compile time.
var _ auth.UserStoreInterface = (*SQLiteUserStore)(nil)
