package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/alaninnovates/maia/internal/channel"
)

// ---------------------------------------------------------------------------
// ChannelMappingStore — implements channel.MappingStore
// ---------------------------------------------------------------------------

// ChannelMappingStore persists chat-to-thread mappings in SQLite.
type ChannelMappingStore struct {
	db *sql.DB
}

// NewChannelMappingStore creates a channel mapping store backed by the given DB.
func NewChannelMappingStore(db *sql.DB) *ChannelMappingStore {
	return &ChannelMappingStore{db: db}
}

// GetThreadID looks up the Maia thread ID for a given IM conversation.
// Returns ("", nil) if no mapping exists.
func (s *ChannelMappingStore) GetThreadID(ctx context.Context, ch, chatID, topicID string) (string, error) {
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

// SetThreadID creates or updates the mapping for an IM conversation.
func (s *ChannelMappingStore) SetThreadID(ctx context.Context, ch, chatID, threadID, topicID, userID string) error {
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

// Remove deletes a mapping. If topicID is empty, all mappings for the
// channel/chatID pair are removed (including topic-specific ones).
// Returns the number of rows removed.
func (s *ChannelMappingStore) Remove(ctx context.Context, ch, chatID, topicID string) (int, error) {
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

	// Remove all mappings for this channel/chatID (base + topic-specific).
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

// List returns all stored mappings, optionally filtered by channel name.
func (s *ChannelMappingStore) List(ctx context.Context, ch string) ([]channel.Mapping, error) {
	var rows *sql.Rows
	var err error

	if ch != "" {
		rows, err = s.db.QueryContext(ctx,
			"SELECT channel, chat_id, topic_id, thread_id, user_id, created_at, updated_at FROM channel_mappings WHERE channel = ?",
			ch,
		)
	} else {
		rows, err = s.db.QueryContext(ctx,
			"SELECT channel, chat_id, topic_id, thread_id, user_id, created_at, updated_at FROM channel_mappings",
		)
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

// ---------------------------------------------------------------------------
// ChannelConnectionStore — implements channel.ConnectionStore
// ---------------------------------------------------------------------------

// ChannelConnectionStore persists per-user channel bindings in SQLite.
type ChannelConnectionStore struct {
	db *sql.DB
}

// NewChannelConnectionStore creates a channel connection store backed by the given DB.
func NewChannelConnectionStore(db *sql.DB) *ChannelConnectionStore {
	return &ChannelConnectionStore{db: db}
}

// Create stores a new channel connection.
func (s *ChannelConnectionStore) Create(ctx context.Context, conn *channel.Connection) error {
	scopesJSON, _ := json.Marshal(conn.Scopes)
	if scopesJSON == nil {
		scopesJSON = []byte("[]")
	}
	metadataJSON, _ := json.Marshal(conn.Metadata)
	if metadataJSON == nil {
		metadataJSON = []byte("{}")
	}

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO channel_connections
			(connection_id, owner_user_id, provider, status, external_account_id, external_account_name,
			 workspace_id, workspace_name, scopes, metadata)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, conn.ID, conn.OwnerUserID, conn.Provider, conn.Status,
		conn.ExternalAccountID, conn.ExternalAccountName,
		conn.WorkspaceID, conn.WorkspaceName,
		string(scopesJSON), string(metadataJSON),
	)
	if err != nil {
		return fmt.Errorf("insert channel connection: %w", err)
	}
	return nil
}

// ListConnections returns all connections for a user.
func (s *ChannelConnectionStore) ListConnections(ctx context.Context, ownerUserID string) ([]channel.Connection, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT connection_id, owner_user_id, provider, status, external_account_id, external_account_name,
		       workspace_id, workspace_name, scopes, metadata, created_at, updated_at
		FROM channel_connections
		WHERE owner_user_id = ?
		ORDER BY updated_at DESC
	`, ownerUserID)
	if err != nil {
		return nil, fmt.Errorf("list channel connections: %w", err)
	}
	defer rows.Close()

	return scanConnections(rows)
}

// Disconnect marks a connection as "disconnected" (soft delete).
// Returns true if the connection was found and owned by the user.
func (s *ChannelConnectionStore) Disconnect(ctx context.Context, connectionID, ownerUserID string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE channel_connections
		SET status = 'disconnected', updated_at = datetime('now')
		WHERE connection_id = ? AND owner_user_id = ?
	`, connectionID, ownerUserID)
	if err != nil {
		return false, fmt.Errorf("disconnect channel connection: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// DisconnectProvider marks all connections for a provider as "disconnected".
func (s *ChannelConnectionStore) DisconnectProvider(ctx context.Context, provider string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE channel_connections
		SET status = 'disconnected', updated_at = datetime('now')
		WHERE provider = ? AND status = 'connected'
	`, provider)
	if err != nil {
		return fmt.Errorf("disconnect provider connections: %w", err)
	}
	return nil
}

// NewestByProvider returns the most recently updated connection per provider
// for a given user.
func (s *ChannelConnectionStore) NewestByProvider(ctx context.Context, ownerUserID string) (map[string]*channel.Connection, error) {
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

// ---------------------------------------------------------------------------
// ChannelOAuthStateStore — implements channel.OAuthStateStore
// ---------------------------------------------------------------------------

// ChannelOAuthStateStore persists channel OAuth states in SQLite.
type ChannelOAuthStateStore struct {
	db *sql.DB
}

// NewChannelOAuthStateStore creates a channel OAuth state store backed by the given DB.
func NewChannelOAuthStateStore(db *sql.DB) *ChannelOAuthStateStore {
	return &ChannelOAuthStateStore{db: db}
}

// Create inserts a new OAuth state. Returns false if the owner already has
// maxPending pending states for the provider (prevents abuse).
func (s *ChannelOAuthStateStore) Create(ctx context.Context, st *channel.OAuthState, maxPending int) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// Delete expired states for this owner+provider.
	_, err = tx.ExecContext(ctx,
		"DELETE FROM channel_oauth_states WHERE owner_user_id = ? AND provider = ? AND expires_at <= datetime('now')",
		st.OwnerUserID, st.Provider,
	)
	if err != nil {
		return false, fmt.Errorf("delete expired states: %w", err)
	}

	// Count pending states.
	var count int
	err = tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM channel_oauth_states WHERE owner_user_id = ? AND provider = ?",
		st.OwnerUserID, st.Provider,
	).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("count pending states: %w", err)
	}

	if count >= maxPending {
		return false, nil
	}

	// Insert new state.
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

// Consume looks up and deletes a state. Returns nil if not found or expired.
func (s *ChannelOAuthStateStore) Consume(ctx context.Context, state string) (*channel.OAuthState, error) {
	var st channel.OAuthState
	err := s.db.QueryRowContext(ctx, `
		SELECT state, owner_user_id, provider, expires_at, created_at
		FROM channel_oauth_states
		WHERE state = ? AND expires_at > datetime('now')
	`, state).Scan(&st.State, &st.OwnerUserID, &st.Provider, &st.ExpiresAt, &st.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query oauth state: %w", err)
	}

	// Delete after reading (one-time use).
	_, err = s.db.ExecContext(ctx, "DELETE FROM channel_oauth_states WHERE state = ?", state)
	if err != nil {
		return nil, fmt.Errorf("delete oauth state: %w", err)
	}

	return &st, nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func scanConnections(rows *sql.Rows) ([]channel.Connection, error) {
	var conns []channel.Connection
	for rows.Next() {
		var c channel.Connection
		var scopesJSON, metadataJSON string
		if err := rows.Scan(
			&c.ID, &c.OwnerUserID, &c.Provider, &c.Status,
			&c.ExternalAccountID, &c.ExternalAccountName,
			&c.WorkspaceID, &c.WorkspaceName,
			&scopesJSON, &metadataJSON,
			&c.CreatedAt, &c.UpdatedAt,
		); err != nil {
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

// GenerateConnectionID creates a unique channel connection ID.
func GenerateConnectionID() string {
	return fmt.Sprintf("conn-%d", time.Now().UnixNano())
}

// GenerateBindingCode creates a random binding code for channel connect flow.
func GenerateBindingCode() string {
	b := make([]byte, 12)
	for i := range b {
		b[i] = "abcdefghijklmnopqrstuvwxyz0123456789"[time.Now().UnixNano()%36]
	}
	return string(b)
}

// Ensure interface implementations at compile time.
var (
	_ channel.MappingStore     = (*ChannelMappingStore)(nil)
	_ channel.ConnectionStore  = (*ChannelConnectionStore)(nil)
	_ channel.OAuthStateStore  = (*ChannelOAuthStateStore)(nil)
)
