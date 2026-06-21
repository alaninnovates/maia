// Package channel defines store interfaces and types for IM channel persistence.
//
// The channel store types live here (rather than in the gateway or sqlite
// packages) to avoid import cycles: both gateway and sqlite can import this
// package without creating a circular dependency.
package channel

import "context"

// ---------------------------------------------------------------------------
// Channel Mapping types
// ---------------------------------------------------------------------------

// Mapping maps an external IM conversation to a Maia thread.
type Mapping struct {
	Channel   string `json:"channel"`
	ChatID    string `json:"chat_id"`
	TopicID   string `json:"topic_id,omitempty"`
	ThreadID  string `json:"thread_id"`
	UserID    string `json:"user_id,omitempty"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// MappingStore persists chat-to-thread mappings.
type MappingStore interface {
	// GetThreadID looks up the Maia thread ID for a given IM conversation.
	// Returns ("", nil) if no mapping exists.
	GetThreadID(ctx context.Context, channel, chatID, topicID string) (string, error)
	// SetThreadID creates or updates the mapping for an IM conversation.
	SetThreadID(ctx context.Context, channel, chatID, threadID, topicID, userID string) error
	// Remove deletes a mapping. If topicID is empty, all mappings for the
	// channel/chatID pair are removed. Returns the number of rows removed.
	Remove(ctx context.Context, channel, chatID, topicID string) (int, error)
	// List returns all stored mappings, optionally filtered by channel name.
	List(ctx context.Context, channel string) ([]Mapping, error)
}

// ---------------------------------------------------------------------------
// Channel Connection types
// ---------------------------------------------------------------------------

// Connection represents a user's binding to an IM channel.
type Connection struct {
	ID                  string         `json:"id"`
	OwnerUserID         string         `json:"owner_user_id"`
	Provider            string         `json:"provider"`
	Status              string         `json:"status"`
	ExternalAccountID   string         `json:"external_account_id,omitempty"`
	ExternalAccountName string         `json:"external_account_name,omitempty"`
	WorkspaceID         string         `json:"workspace_id,omitempty"`
	WorkspaceName       string         `json:"workspace_name,omitempty"`
	Scopes              []string       `json:"scopes,omitempty"`
	Metadata            map[string]any `json:"metadata,omitempty"`
	CreatedAt           string         `json:"created_at"`
	UpdatedAt           string         `json:"updated_at"`
}

// ConnectionStore persists per-user channel bindings.
type ConnectionStore interface {
	// Create stores a new channel connection.
	Create(ctx context.Context, conn *Connection) error
	// ListConnections returns all connections for a user.
	ListConnections(ctx context.Context, ownerUserID string) ([]Connection, error)
	// Disconnect marks a connection as "disconnected". Returns true if found.
	Disconnect(ctx context.Context, connectionID, ownerUserID string) (bool, error)
	// DisconnectProvider marks all connections for a provider as "disconnected".
	DisconnectProvider(ctx context.Context, provider string) error
	// NewestByProvider returns the most recently updated connection per provider.
	NewestByProvider(ctx context.Context, ownerUserID string) (map[string]*Connection, error)
}

// ---------------------------------------------------------------------------
// Channel OAuth State types
// ---------------------------------------------------------------------------

// OAuthState holds a pending OAuth binding state.
type OAuthState struct {
	State       string `json:"state"`
	OwnerUserID string `json:"owner_user_id"`
	Provider    string `json:"provider"`
	ExpiresAt   string `json:"expires_at"`
	CreatedAt   string `json:"created_at"`
}

// OAuthStateStore persists channel OAuth states.
type OAuthStateStore interface {
	// Create inserts a new OAuth state. Returns false if over maxPending cap.
	Create(ctx context.Context, state *OAuthState, maxPending int) (bool, error)
	// Consume looks up and deletes a state. Returns nil if not found or expired.
	Consume(ctx context.Context, state string) (*OAuthState, error)
}
