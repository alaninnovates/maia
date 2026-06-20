package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/alaninnovates/maia/internal/channel"
)

func newTestChannelStores(t *testing.T) (*ChannelMappingStore, *ChannelConnectionStore, *ChannelOAuthStateStore) {
	t.Helper()
	dir := t.TempDir()
	store, err := New(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return NewChannelMappingStore(store.db),
		NewChannelConnectionStore(store.db),
		NewChannelOAuthStateStore(store.db)
}

// ---------------------------------------------------------------------------
// ChannelMappingStore tests
// ---------------------------------------------------------------------------

func TestChannelMappingSetAndGet(t *testing.T) {
	ms, _, _ := newTestChannelStores(t)
	ctx := context.Background()

	threadID, err := ms.GetThreadID(ctx, "slack", "C123", "")
	if err != nil {
		t.Fatalf("GetThreadID (empty): %v", err)
	}
	if threadID != "" {
		t.Errorf("expected empty threadID, got %q", threadID)
	}

	if err := ms.SetThreadID(ctx, "slack", "C123", "thread-1", "", "user-1"); err != nil {
		t.Fatalf("SetThreadID: %v", err)
	}

	threadID, err = ms.GetThreadID(ctx, "slack", "C123", "")
	if err != nil {
		t.Fatalf("GetThreadID: %v", err)
	}
	if threadID != "thread-1" {
		t.Errorf("threadID = %q, want %q", threadID, "thread-1")
	}
}

func TestChannelMappingWithTopic(t *testing.T) {
	ms, _, _ := newTestChannelStores(t)
	ctx := context.Background()

	if err := ms.SetThreadID(ctx, "feishu", "chat-1", "thread-a", "topic-1", "user-1"); err != nil {
		t.Fatalf("SetThreadID: %v", err)
	}
	if err := ms.SetThreadID(ctx, "feishu", "chat-1", "thread-b", "topic-2", "user-1"); err != nil {
		t.Fatalf("SetThreadID: %v", err)
	}

	threadID, err := ms.GetThreadID(ctx, "feishu", "chat-1", "topic-1")
	if err != nil {
		t.Fatalf("GetThreadID: %v", err)
	}
	if threadID != "thread-a" {
		t.Errorf("threadID = %q, want %q", threadID, "thread-a")
	}

	threadID, err = ms.GetThreadID(ctx, "feishu", "chat-1", "topic-2")
	if err != nil {
		t.Fatalf("GetThreadID: %v", err)
	}
	if threadID != "thread-b" {
		t.Errorf("threadID = %q, want %q", threadID, "thread-b")
	}
}

func TestChannelMappingUpsert(t *testing.T) {
	ms, _, _ := newTestChannelStores(t)
	ctx := context.Background()

	if err := ms.SetThreadID(ctx, "slack", "C123", "thread-1", "", "user-1"); err != nil {
		t.Fatalf("SetThreadID: %v", err)
	}
	// Update the same mapping.
	if err := ms.SetThreadID(ctx, "slack", "C123", "thread-2", "", "user-2"); err != nil {
		t.Fatalf("SetThreadID (update): %v", err)
	}

	threadID, err := ms.GetThreadID(ctx, "slack", "C123", "")
	if err != nil {
		t.Fatalf("GetThreadID: %v", err)
	}
	if threadID != "thread-2" {
		t.Errorf("threadID = %q, want %q", threadID, "thread-2")
	}
}

func TestChannelMappingRemove(t *testing.T) {
	ms, _, _ := newTestChannelStores(t)
	ctx := context.Background()

	ms.SetThreadID(ctx, "slack", "C123", "thread-1", "", "user-1")
	ms.SetThreadID(ctx, "slack", "C123", "thread-2", "topic-1", "user-1")

	// Remove specific topic.
	n, err := ms.Remove(ctx, "slack", "C123", "topic-1")
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if n != 1 {
		t.Errorf("removed = %d, want 1", n)
	}

	// Base mapping should still exist.
	threadID, _ := ms.GetThreadID(ctx, "slack", "C123", "")
	if threadID != "thread-1" {
		t.Errorf("base threadID = %q, want %q", threadID, "thread-1")
	}

	// Remove all for this chat.
	n, err = ms.Remove(ctx, "slack", "C123", "")
	if err != nil {
		t.Fatalf("Remove (all): %v", err)
	}
	if n != 1 {
		t.Errorf("removed = %d, want 1", n)
	}

	threadID, _ = ms.GetThreadID(ctx, "slack", "C123", "")
	if threadID != "" {
		t.Errorf("expected empty threadID after remove, got %q", threadID)
	}
}

func TestChannelMappingList(t *testing.T) {
	ms, _, _ := newTestChannelStores(t)
	ctx := context.Background()

	ms.SetThreadID(ctx, "slack", "C1", "thread-1", "", "user-1")
	ms.SetThreadID(ctx, "feishu", "F1", "thread-2", "", "user-2")
	ms.SetThreadID(ctx, "slack", "C2", "thread-3", "", "user-1")

	// List all.
	all, err := ms.List(ctx, "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != 3 {
		t.Errorf("len(all) = %d, want 3", len(all))
	}

	// Filter by channel.
	slack, err := ms.List(ctx, "slack")
	if err != nil {
		t.Fatalf("List (slack): %v", err)
	}
	if len(slack) != 2 {
		t.Errorf("len(slack) = %d, want 2", len(slack))
	}
}

func TestChannelMappingPersistence(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "persist.db")

	store1, err := New(dbPath)
	if err != nil {
		t.Fatalf("open store1: %v", err)
	}
	ms1 := NewChannelMappingStore(store1.db)
	ms1.SetThreadID(context.Background(), "slack", "C123", "thread-1", "", "user-1")
	store1.Close()

	// Reopen and verify.
	store2, err := New(dbPath)
	if err != nil {
		t.Fatalf("open store2: %v", err)
	}
	defer store2.Close()
	ms2 := NewChannelMappingStore(store2.db)

	threadID, err := ms2.GetThreadID(context.Background(), "slack", "C123", "")
	if err != nil {
		t.Fatalf("GetThreadID: %v", err)
	}
	if threadID != "thread-1" {
		t.Errorf("threadID = %q, want %q", threadID, "thread-1")
	}
}

// ---------------------------------------------------------------------------
// ChannelConnectionStore tests
// ---------------------------------------------------------------------------

func TestChannelConnectionCreateAndList(t *testing.T) {
	_, cs, _ := newTestChannelStores(t)
	ctx := context.Background()

	conn := &channel.Connection{
		ID:                  "conn-1",
		OwnerUserID:         "user-1",
		Provider:            "slack",
		Status:              "connected",
		ExternalAccountID:   "U123",
		ExternalAccountName: "TestUser",
		Scopes:              []string{"chat:write", "channels:read"},
		Metadata:            map[string]any{"team": "T123"},
	}
	if err := cs.Create(ctx, conn); err != nil {
		t.Fatalf("Create: %v", err)
	}

	conns, err := cs.ListConnections(ctx, "user-1")
	if err != nil {
		t.Fatalf("ListConnections: %v", err)
	}
	if len(conns) != 1 {
		t.Fatalf("len(conns) = %d, want 1", len(conns))
	}
	c := conns[0]
	if c.ID != "conn-1" {
		t.Errorf("ID = %q, want %q", c.ID, "conn-1")
	}
	if c.Provider != "slack" {
		t.Errorf("Provider = %q, want %q", c.Provider, "slack")
	}
	if c.Status != "connected" {
		t.Errorf("Status = %q, want %q", c.Status, "connected")
	}
	if len(c.Scopes) != 2 {
		t.Errorf("len(Scopes) = %d, want 2", len(c.Scopes))
	}
	if c.Metadata["team"] != "T123" {
		t.Errorf("Metadata[team] = %v, want T123", c.Metadata["team"])
	}
}

func TestChannelConnectionDisconnect(t *testing.T) {
	_, cs, _ := newTestChannelStores(t)
	ctx := context.Background()

	cs.Create(ctx, &channel.Connection{
		ID: "conn-1", OwnerUserID: "user-1", Provider: "slack", Status: "connected",
	})

	found, err := cs.Disconnect(ctx, "conn-1", "user-1")
	if err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if !found {
		t.Error("expected found=true")
	}

	conns, _ := cs.ListConnections(ctx, "user-1")
	if len(conns) != 1 {
		t.Fatalf("len(conns) = %d, want 1", len(conns))
	}
	if conns[0].Status != "disconnected" {
		t.Errorf("Status = %q, want %q", conns[0].Status, "disconnected")
	}
}

func TestChannelConnectionDisconnectWrongOwner(t *testing.T) {
	_, cs, _ := newTestChannelStores(t)
	ctx := context.Background()

	cs.Create(ctx, &channel.Connection{
		ID: "conn-1", OwnerUserID: "user-1", Provider: "slack", Status: "connected",
	})

	found, err := cs.Disconnect(ctx, "conn-1", "user-2")
	if err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if found {
		t.Error("expected found=false (wrong owner)")
	}
}

func TestChannelConnectionDisconnectProvider(t *testing.T) {
	_, cs, _ := newTestChannelStores(t)
	ctx := context.Background()

	cs.Create(ctx, &channel.Connection{ID: "conn-1", OwnerUserID: "user-1", Provider: "slack", Status: "connected"})
	cs.Create(ctx, &channel.Connection{ID: "conn-2", OwnerUserID: "user-1", Provider: "feishu", Status: "connected"})

	if err := cs.DisconnectProvider(ctx, "slack"); err != nil {
		t.Fatalf("DisconnectProvider: %v", err)
	}

	conns, _ := cs.ListConnections(ctx, "user-1")
	for _, c := range conns {
		if c.Provider == "slack" && c.Status != "disconnected" {
			t.Errorf("slack connection should be disconnected, got %q", c.Status)
		}
		if c.Provider == "feishu" && c.Status != "connected" {
			t.Errorf("feishu connection should remain connected, got %q", c.Status)
		}
	}
}

func TestChannelConnectionNewestByProvider(t *testing.T) {
	_, cs, _ := newTestChannelStores(t)
	ctx := context.Background()

	cs.Create(ctx, &channel.Connection{ID: "conn-1", OwnerUserID: "user-1", Provider: "slack", Status: "connected"})
	cs.Create(ctx, &channel.Connection{ID: "conn-2", OwnerUserID: "user-1", Provider: "feishu", Status: "connected"})

	byProvider, err := cs.NewestByProvider(ctx, "user-1")
	if err != nil {
		t.Fatalf("NewestByProvider: %v", err)
	}
	if len(byProvider) != 2 {
		t.Errorf("len(byProvider) = %d, want 2", len(byProvider))
	}
	slack, ok := byProvider["slack"]
	if !ok {
		t.Fatal("expected slack entry")
	}
	if slack.ID != "conn-1" {
		t.Errorf("slack ID = %q, want %q", slack.ID, "conn-1")
	}
	feishu, ok := byProvider["feishu"]
	if !ok {
		t.Fatal("expected feishu entry")
	}
	if feishu.ID != "conn-2" {
		t.Errorf("feishu ID = %q, want %q", feishu.ID, "conn-2")
	}
}

func TestChannelConnectionListEmpty(t *testing.T) {
	_, cs, _ := newTestChannelStores(t)
	ctx := context.Background()

	conns, err := cs.ListConnections(ctx, "nonexistent")
	if err != nil {
		t.Fatalf("ListConnections: %v", err)
	}
	if len(conns) != 0 {
		t.Errorf("len(conns) = %d, want 0", len(conns))
	}
}

// ---------------------------------------------------------------------------
// ChannelOAuthStateStore tests
// ---------------------------------------------------------------------------

func TestChannelOAuthStateCreateAndConsume(t *testing.T) {
	_, _, os := newTestChannelStores(t)
	ctx := context.Background()

	expiresAt := time.Now().Add(10 * time.Minute).UTC().Format("2006-01-02 15:04:05")
	state := &channel.OAuthState{
		State:       "test-state-123",
		OwnerUserID: "user-1",
		Provider:    "slack",
		ExpiresAt:   expiresAt,
	}

	inserted, err := os.Create(ctx, state, 5)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !inserted {
		t.Error("expected inserted=true")
	}

	// Consume the state.
	consumed, err := os.Consume(ctx, "test-state-123")
	if err != nil {
		t.Fatalf("Consume: %v", err)
	}
	if consumed == nil {
		t.Fatal("expected state to be found")
	}
	if consumed.OwnerUserID != "user-1" {
		t.Errorf("OwnerUserID = %q, want %q", consumed.OwnerUserID, "user-1")
	}
	if consumed.Provider != "slack" {
		t.Errorf("Provider = %q, want %q", consumed.Provider, "slack")
	}

	// Second consume should return nil (already consumed).
	consumed2, err := os.Consume(ctx, "test-state-123")
	if err != nil {
		t.Fatalf("Consume (2nd): %v", err)
	}
	if consumed2 != nil {
		t.Error("expected nil on second consume")
	}
}

func TestChannelOAuthStateMaxPending(t *testing.T) {
	_, _, os := newTestChannelStores(t)
	ctx := context.Background()

	maxPending := 2
	expiresAt := time.Now().Add(10 * time.Minute).UTC().Format("2006-01-02 15:04:05")

	for i := 0; i < maxPending; i++ {
		inserted, err := os.Create(ctx, &channel.OAuthState{
			State:       fmt.Sprintf("state-%d", i),
			OwnerUserID: "user-1",
			Provider:    "slack",
			ExpiresAt:   expiresAt,
		}, maxPending)
		if err != nil {
			t.Fatalf("Create %d: %v", i, err)
		}
		if !inserted {
			t.Errorf("expected inserted=true for state %d", i)
		}
	}

	// Third should fail (over cap).
	inserted, err := os.Create(ctx, &channel.OAuthState{
		State:       "state-3",
		OwnerUserID: "user-1",
		Provider:    "slack",
		ExpiresAt:   expiresAt,
	}, maxPending)
	if err != nil {
		t.Fatalf("Create (over cap): %v", err)
	}
	if inserted {
		t.Error("expected inserted=false (over cap)")
	}
}

func TestChannelOAuthStateExpired(t *testing.T) {
	_, _, os := newTestChannelStores(t)
	ctx := context.Background()

	// Already expired.
	expiredAt := time.Now().Add(-1 * time.Second).UTC().Format("2006-01-02 15:04:05")
	os.Create(ctx, &channel.OAuthState{
		State:       "expired-state",
		OwnerUserID: "user-1",
		Provider:    "slack",
		ExpiresAt:   expiredAt,
	}, 5)

	consumed, err := os.Consume(ctx, "expired-state")
	if err != nil {
		t.Fatalf("Consume: %v", err)
	}
	if consumed != nil {
		t.Error("expected nil for expired state")
	}
}
