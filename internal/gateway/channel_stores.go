package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/alaninnovates/maia/internal/channel"
)

// ---------------------------------------------------------------------------
// SQLite-backed implementations of channel store interfaces.
//
// These live in the gateway package (rather than the sqlite package) to avoid
// an import cycle.  The SQL queries are simple and map directly to the schema
// created by the sqlite package's migration.
// ---------------------------------------------------------------------------

// dbMappingStore implements channel.MappingStore backed by SQLite.
type dbMappingStore struct {
	db *sql.DB
}

func newDBMappingStore(db *sql.DB) *dbMappingStore {
	return &dbMappingStore{db: db}
}

func (s *dbMappingStore) GetThreadID(ctx context.Context, ch, chatID, topicID string) (string, error) {
	var threadID string
	err := s.db.QueryRowContext(ctx,
		"SELECT thread_id FROM channel_mappings WHERE channel = ? AND chat_id = ? AND topic_id = ?",
		ch, chatID, topicID,
	).Scan(&threadID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("query channel mapping: %w", err)
	}
	return threadID, nil
}

func (s *dbMappingStore) SetThreadID(ctx context.Context, ch, chatID, threadID, topicID, userID string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO channel_mappings (channel, chat_id, topic_id, thread_id, user_id, updated_at)
		VALUES (?, ?, ?, ?, ?, datetime('now'))
		ON CONFLICT(channel, chat_id, topic_id) DO UPDATE SET
			thread_id = excluded.thread_id,
			user_id = excluded.user_id,
			updated_at = datetime('now')
	`, ch, chatID, topicID, threadID, userID)
	if err != nil {
		return fmt.Errorf("upsert channel mapping: %w", err)
	}
	return nil
}

func (s *dbMappingStore) Remove(ctx context.Context, ch, chatID, topicID string) (int, error) {
	if topicID != "" {
		res, err := s.db.ExecContext(ctx,
			"DELETE FROM channel_mappings WHERE channel = ? AND chat_id = ? AND topic_id = ?",
			ch, chatID, topicID,
		)
		if err != nil {
			return 0, fmt.Errorf("delete channel mapping: %w", err)
		}
		n, _ := res.RowsAffected()
		return int(n), nil
	}
	res, err := s.db.ExecContext(ctx,
		"DELETE FROM channel_mappings WHERE channel = ? AND chat_id = ?",
		ch, chatID,
	)
	if err != nil {
		return 0, fmt.Errorf("delete channel mappings: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *dbMappingStore) List(ctx context.Context, ch string) ([]channel.Mapping, error) {
	var rows *sql.Rows
	var err error
	if ch != "" {
		rows, err = s.db.QueryContext(ctx,
			"SELECT channel, chat_id, topic_id, thread_id, user_id, created_at, updated_at FROM channel_mappings WHERE channel = ?", ch)
	} else {
		rows, err = s.db.QueryContext(ctx,
			"SELECT channel, chat_id, topic_id, thread_id, user_id, created_at, updated_at FROM channel_mappings")
	}
	if err != nil {
		return nil, fmt.Errorf("list channel mappings: %w", err)
	}
	defer rows.Close()

	var mappings []channel.Mapping
	for rows.Next() {
		var m channel.Mapping
		if err := rows.Scan(&m.Channel, &m.ChatID, &m.TopicID, &m.ThreadID, &m.UserID, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan channel mapping: %w", err)
		}
		mappings = append(mappings, m)
	}
	return mappings, rows.Err()
}

// dbConnectionStore implements channel.ConnectionStore backed by SQLite.
type dbConnectionStore struct {
	db *sql.DB
}

func newDBConnectionStore(db *sql.DB) *dbConnectionStore {
	return &dbConnectionStore{db: db}
}

func (s *dbConnectionStore) Create(ctx context.Context, conn *channel.Connection) error {
	scopesJSON, _ := json.Marshal(conn.Scopes)
	metadataJSON, _ := json.Marshal(conn.Metadata)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO channel_connections
			(connection_id, owner_user_id, provider, status, external_account_id, external_account_name,
			 workspace_id, workspace_name, scopes, metadata)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, conn.ID, conn.OwnerUserID, conn.Provider, conn.Status,
		conn.ExternalAccountID, conn.ExternalAccountName,
		conn.WorkspaceID, conn.WorkspaceName,
		string(scopesJSON), string(metadataJSON))
	if err != nil {
		return fmt.Errorf("insert channel connection: %w", err)
	}
	return nil
}

func (s *dbConnectionStore) ListConnections(ctx context.Context, ownerUserID string) ([]channel.Connection, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT connection_id, owner_user_id, provider, status, external_account_id, external_account_name,
		       workspace_id, workspace_name, scopes, metadata, created_at, updated_at
		FROM channel_connections WHERE owner_user_id = ? ORDER BY updated_at DESC
	`, ownerUserID)
	if err != nil {
		return nil, fmt.Errorf("list channel connections: %w", err)
	}
	defer rows.Close()
	return scanChannelConnections(rows)
}

func (s *dbConnectionStore) Disconnect(ctx context.Context, connectionID, ownerUserID string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE channel_connections SET status = 'disconnected', updated_at = datetime('now')
		WHERE connection_id = ? AND owner_user_id = ?
	`, connectionID, ownerUserID)
	if err != nil {
		return false, fmt.Errorf("disconnect channel connection: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *dbConnectionStore) DisconnectProvider(ctx context.Context, provider string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE channel_connections SET status = 'disconnected', updated_at = datetime('now')
		WHERE provider = ? AND status = 'connected'
	`, provider)
	if err != nil {
		return fmt.Errorf("disconnect provider connections: %w", err)
	}
	return nil
}

func (s *dbConnectionStore) NewestByProvider(ctx context.Context, ownerUserID string) (map[string]*channel.Connection, error) {
	conns, err := s.ListConnections(ctx, ownerUserID)
	if err != nil {
		return nil, err
	}
	result := make(map[string]*channel.Connection)
	for i := range conns {
		c := &conns[i]
		existing, ok := result[c.Provider]
		if !ok || c.UpdatedAt > existing.UpdatedAt {
			result[c.Provider] = c
		}
	}
	return result, nil
}

// dbOAuthStateStore implements channel.OAuthStateStore backed by SQLite.
type dbOAuthStateStore struct {
	db *sql.DB
}

func newDBOAuthStateStore(db *sql.DB) *dbOAuthStateStore {
	return &dbOAuthStateStore{db: db}
}

func (s *dbOAuthStateStore) Create(ctx context.Context, st *channel.OAuthState, maxPending int) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	_, err = tx.ExecContext(ctx,
		"DELETE FROM channel_oauth_states WHERE owner_user_id = ? AND provider = ? AND expires_at <= datetime('now')",
		st.OwnerUserID, st.Provider)
	if err != nil {
		return false, fmt.Errorf("delete expired states: %w", err)
	}

	var count int
	err = tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM channel_oauth_states WHERE owner_user_id = ? AND provider = ?",
		st.OwnerUserID, st.Provider).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("count pending states: %w", err)
	}
	if count >= maxPending {
		return false, nil
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO channel_oauth_states (state, owner_user_id, provider, expires_at)
		VALUES (?, ?, ?, ?)
	`, st.State, st.OwnerUserID, st.Provider, st.ExpiresAt)
	if err != nil {
		return false, fmt.Errorf("insert oauth state: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit: %w", err)
	}
	return true, nil
}

func (s *dbOAuthStateStore) Consume(ctx context.Context, state string) (*channel.OAuthState, error) {
	var st channel.OAuthState
	err := s.db.QueryRowContext(ctx, `
		SELECT state, owner_user_id, provider, expires_at, created_at
		FROM channel_oauth_states WHERE state = ? AND expires_at > datetime('now')
	`, state).Scan(&st.State, &st.OwnerUserID, &st.Provider, &st.ExpiresAt, &st.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query oauth state: %w", err)
	}
	_, err = s.db.ExecContext(ctx, "DELETE FROM channel_oauth_states WHERE state = ?", state)
	if err != nil {
		return nil, fmt.Errorf("delete oauth state: %w", err)
	}
	return &st, nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func scanChannelConnections(rows *sql.Rows) ([]channel.Connection, error) {
	var conns []channel.Connection
	for rows.Next() {
		var c channel.Connection
		var scopesJSON, metadataJSON string
		if err := rows.Scan(
			&c.ID, &c.OwnerUserID, &c.Provider, &c.Status,
			&c.ExternalAccountID, &c.ExternalAccountName,
			&c.WorkspaceID, &c.WorkspaceName,
			&scopesJSON, &metadataJSON,
			&c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan channel connection: %w", err)
		}
		if err := json.Unmarshal([]byte(scopesJSON), &c.Scopes); err != nil {
			c.Scopes = []string{}
		}
		if err := json.Unmarshal([]byte(metadataJSON), &c.Metadata); err != nil {
			c.Metadata = map[string]any{}
		}
		conns = append(conns, c)
	}
	return conns, rows.Err()
}

// Ensure interface implementations at compile time.
var (
	_ channel.MappingStore    = (*dbMappingStore)(nil)
	_ channel.ConnectionStore = (*dbConnectionStore)(nil)
	_ channel.OAuthStateStore = (*dbOAuthStateStore)(nil)
)

// generateConnectionID creates a unique channel connection ID.
func generateConnectionID() string {
	return fmt.Sprintf("conn-%d", time.Now().UnixNano())
}
