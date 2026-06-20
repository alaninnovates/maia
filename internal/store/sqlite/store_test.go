package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/auth"
	"github.com/alaninnovates/maia/internal/gateway"
	"github.com/alaninnovates/maia/internal/message"
)

func TestCreateAndGetThread(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	meta, err := store.CreateThread(ctx, "user-1", nil)
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	if meta.ID == "" {
		t.Fatal("expected non-empty thread ID")
	}
	if meta.Status != "idle" {
		t.Fatalf("expected idle status, got %q", meta.Status)
	}

	m, s, err := store.GetThread(ctx, meta.ID)
	if err != nil {
		t.Fatalf("get thread: %v", err)
	}
	if len(s.Messages) != 0 {
		t.Fatalf("expected empty messages, got %d", len(s.Messages))
	}
	if m.ID != meta.ID {
		t.Fatalf("expected thread ID %q, got %q", meta.ID, m.ID)
	}
}

func TestCreateThreadWithCustomID(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	meta, err := store.CreateThread(ctx, "user-1", nil, "my-custom-id")
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	if meta.ID != "my-custom-id" {
		t.Fatalf("expected thread ID %q, got %q", "my-custom-id", meta.ID)
	}

	// Verify we can retrieve the thread by the custom ID.
	m, _, err := store.GetThread(ctx, "my-custom-id")
	if err != nil {
		t.Fatalf("get thread: %v", err)
	}
	if m.ID != "my-custom-id" {
		t.Fatalf("expected thread ID %q, got %q", "my-custom-id", m.ID)
	}
}

func TestCreateThreadDuplicateIDReturnsExisting(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()

	// Create a thread with a custom ID.
	meta1, err := store.CreateThread(ctx, "user-1", map[string]any{"key": "value1"}, "dup-id")
	if err != nil {
		t.Fatalf("first create: %v", err)
	}
	if meta1.ID != "dup-id" {
		t.Fatalf("expected ID %q, got %q", "dup-id", meta1.ID)
	}

	// Create the same thread again — should return the existing one.
	meta2, err := store.CreateThread(ctx, "user-1", map[string]any{"key": "value2"}, "dup-id")
	if err != nil {
		t.Fatalf("duplicate create: %v", err)
	}
	if meta2.ID != "dup-id" {
		t.Fatalf("expected ID %q, got %q", "dup-id", meta2.ID)
	}

	// The original metadata should be preserved (not overwritten).
	if meta2.Metadata["key"] != "value1" {
		t.Fatalf("expected original metadata preserved, got %v", meta2.Metadata)
	}
}

func TestUpdateThread(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	meta, _ := store.CreateThread(ctx, "user-1", nil)

	updated := state.State{
		Messages: []message.Message{
			message.NewUserMessage("hello"),
			message.NewAssistantTextMessage("hi there"),
		},
		Title: "Test Thread",
	}

	if err := store.UpdateThread(ctx, meta.ID, updated); err != nil {
		t.Fatalf("update thread: %v", err)
	}

	_, got, err := store.GetThread(ctx, meta.ID)
	if err != nil {
		t.Fatalf("get thread: %v", err)
	}
	if got.Title != "Test Thread" {
		t.Fatalf("expected title 'Test Thread', got %q", got.Title)
	}
	if len(got.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(got.Messages))
	}
}

func TestUpdateThreadMeta(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	meta, _ := store.CreateThread(ctx, "user-1", nil)

	newMeta := map[string]any{"agent_name": "test-agent"}
	if err := store.UpdateThreadMeta(ctx, meta.ID, newMeta); err != nil {
		t.Fatalf("update thread meta: %v", err)
	}

	m, _, _ := store.GetThread(ctx, meta.ID)
	if m.Metadata["agent_name"] != "test-agent" {
		t.Fatalf("expected agent_name 'test-agent', got %v", m.Metadata["agent_name"])
	}
}

func TestSearchThreads(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	store.CreateThread(ctx, "user-1", nil)
	store.CreateThread(ctx, "user-1", nil)

	threads, err := store.SearchThreads(ctx, "user-1", gateway.ThreadSearchQuery{
		SortBy:    "updated_at",
		SortOrder: "desc",
	})
	if err != nil {
		t.Fatalf("search threads: %v", err)
	}
	if len(threads) != 2 {
		t.Fatalf("expected 2 threads, got %d", len(threads))
	}

	// Different user should see no threads.
	threads, err = store.SearchThreads(ctx, "user-2", gateway.ThreadSearchQuery{
		SortBy:    "updated_at",
		SortOrder: "desc",
	})
	if err != nil {
		t.Fatalf("search threads: %v", err)
	}
	if len(threads) != 0 {
		t.Fatalf("expected 0 threads for user-2, got %d", len(threads))
	}
}

func TestDeleteThread(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	meta, _ := store.CreateThread(ctx, "user-1", nil)

	if err := store.DeleteThread(ctx, meta.ID); err != nil {
		t.Fatalf("delete thread: %v", err)
	}

	_, _, err = store.GetThread(ctx, meta.ID)
	if err == nil {
		t.Fatal("expected error getting deleted thread")
	}
}

func TestCreateAndListRuns(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	meta, _ := store.CreateThread(ctx, "user-1", nil)

	// Create a run.
	runID := "run-123"
	if err := store.CreateRun(ctx, meta.ID, runID, map[string]any{"key": "value"}); err != nil {
		t.Fatalf("create run: %v", err)
	}

	// Thread should be busy.
	m, _, _ := store.GetThread(ctx, meta.ID)
	if m.Status != "busy" {
		t.Fatalf("expected busy status, got %q", m.Status)
	}

	// List runs.
	runs, err := store.ListRuns(ctx, meta.ID)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("expected 1 run, got %d", len(runs))
	}
	if runs[0].RunID != "run-123" {
		t.Fatalf("expected run_id 'run-123', got %q", runs[0].RunID)
	}
	if runs[0].Status != "running" {
		t.Fatalf("expected running status, got %q", runs[0].Status)
	}

	// Update run status.
	if err := store.UpdateRunStatus(ctx, runID, "success"); err != nil {
		t.Fatalf("update run status: %v", err)
	}

	// Thread should be idle again.
	m, _, _ = store.GetThread(ctx, meta.ID)
	if m.Status != "idle" {
		t.Fatalf("expected idle status after run completion, got %q", m.Status)
	}
}

func TestSaveAndGetFeedback(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()

	// Create a thread and run first.
	threadMeta, _ := store.CreateThread(ctx, "user-1", nil)
	store.CreateRun(ctx, threadMeta.ID, "run-1", nil)

	// Save feedback.
	fbID, err := store.SaveFeedback(ctx, threadMeta.ID, "run-1", "user-1", 1, "great")
	if err != nil {
		t.Fatalf("save feedback: %v", err)
	}
	if fbID == "" {
		t.Fatal("expected non-empty feedback ID")
	}

	// Get feedback.
	fb, err := store.GetFeedback(ctx, threadMeta.ID, "run-1")
	if err != nil {
		t.Fatalf("get feedback: %v", err)
	}
	if fb == nil {
		t.Fatal("expected feedback, got nil")
	}
	if fb.Rating != 1 {
		t.Errorf("rating = %d, want 1", fb.Rating)
	}
	if fb.Comment != "great" {
		t.Errorf("comment = %q, want 'great'", fb.Comment)
	}
}

func TestSaveFeedbackUpsert(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	threadMeta, _ := store.CreateThread(ctx, "user-1", nil)
	store.CreateRun(ctx, threadMeta.ID, "run-1", nil)

	// Save initial feedback.
	fbID1, _ := store.SaveFeedback(ctx, threadMeta.ID, "run-1", "user-1", 1, "good")

	// Upsert with new rating.
	fbID2, _ := store.SaveFeedback(ctx, threadMeta.ID, "run-1", "user-1", -1, "not good")

	// Should return the same feedback ID.
	if fbID1 != fbID2 {
		t.Errorf("upsert changed feedback ID: %q -> %q", fbID1, fbID2)
	}

	fb, _ := store.GetFeedback(ctx, threadMeta.ID, "run-1")
	if fb.Rating != -1 {
		t.Errorf("rating = %d, want -1", fb.Rating)
	}
	if fb.Comment != "not good" {
		t.Errorf("comment = %q, want 'not good'", fb.Comment)
	}
}

func TestDeleteFeedback(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	threadMeta, _ := store.CreateThread(ctx, "user-1", nil)
	store.CreateRun(ctx, threadMeta.ID, "run-1", nil)

	// Save then delete.
	store.SaveFeedback(ctx, threadMeta.ID, "run-1", "user-1", 1, "")
	err = store.DeleteFeedback(ctx, threadMeta.ID, "run-1", "user-1")
	if err != nil {
		t.Fatalf("delete feedback: %v", err)
	}

	// Should be gone.
	fb, _ := store.GetFeedback(ctx, threadMeta.ID, "run-1")
	if fb != nil {
		t.Error("expected nil feedback after delete")
	}
}

func TestDeleteFeedbackNotFound(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	err = store.DeleteFeedback(ctx, "thread-x", "run-x", "user-x")
	if err == nil {
		t.Error("expected error deleting non-existent feedback")
	}
}

// ---------------------------------------------------------------------------
// OIDC State Persistence
// ---------------------------------------------------------------------------

func TestOIDCStateSaveAndLoad(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	ttl := 10 * time.Minute

	entry := auth.StateEntry{
		State:        "test-state-123",
		ProviderID:   "google",
		CodeVerifier: "verifier-abc",
		RedirectURL:  "http://localhost:3000/callback",
		CreatedAt:    time.Now(),
	}

	if err := store.SaveOIDCState(ctx, entry, ttl); err != nil {
		t.Fatalf("SaveOIDCState: %v", err)
	}

	got, err := store.GetOIDCState(ctx, "test-state-123", ttl)
	if err != nil {
		t.Fatalf("GetOIDCState: %v", err)
	}
	if got == nil {
		t.Fatal("expected state entry, got nil")
	}
	if got.ProviderID != "google" {
		t.Errorf("ProviderID = %q, want google", got.ProviderID)
	}
	if got.CodeVerifier != "verifier-abc" {
		t.Errorf("CodeVerifier = %q, want verifier-abc", got.CodeVerifier)
	}
	if got.RedirectURL != "http://localhost:3000/callback" {
		t.Errorf("RedirectURL = %q", got.RedirectURL)
	}
}

func TestOIDCStateConsumeOnRead(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	ttl := 10 * time.Minute

	entry := auth.StateEntry{
		State:        "consume-state",
		ProviderID:   "test",
		CodeVerifier: "v",
		RedirectURL:  "/",
		CreatedAt:    time.Now(),
	}
	store.SaveOIDCState(ctx, entry, ttl)

	// First read succeeds.
	got, err := store.GetOIDCState(ctx, "consume-state", ttl)
	if err != nil {
		t.Fatalf("first read: %v", err)
	}
	if got == nil {
		t.Fatal("first read should return entry")
	}

	// Second read returns nil (consumed / replay prevention).
	got2, err := store.GetOIDCState(ctx, "consume-state", ttl)
	if err != nil {
		t.Fatalf("second read: %v", err)
	}
	if got2 != nil {
		t.Error("second read should return nil (state consumed)")
	}
}

func TestOIDCStateExpired(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	ttl := 1 * time.Millisecond

	entry := auth.StateEntry{
		State:        "expired-state",
		ProviderID:   "test",
		CodeVerifier: "v",
		RedirectURL:  "/",
		CreatedAt:    time.Now(),
	}
	store.SaveOIDCState(ctx, entry, ttl)

	// Wait for expiry.
	time.Sleep(10 * time.Millisecond)

	got, err := store.GetOIDCState(ctx, "expired-state", ttl)
	if err != nil {
		t.Fatalf("GetOIDCState: %v", err)
	}
	if got != nil {
		t.Error("expired state should return nil")
	}
}

func TestOIDCStateNotFound(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	got, err := store.GetOIDCState(ctx, "nonexistent", 10*time.Minute)
	if err != nil {
		t.Fatalf("GetOIDCState: %v", err)
	}
	if got != nil {
		t.Error("nonexistent state should return nil")
	}
}

func TestOIDCStateCleanupExpired(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx := context.Background()
	shortTTL := 1 * time.Millisecond
	longTTL := 10 * time.Minute

	// Insert an entry that will expire quickly.
	entry := auth.StateEntry{
		State:        "old-state",
		ProviderID:   "test",
		CodeVerifier: "v",
		RedirectURL:  "/",
		CreatedAt:    time.Now(),
	}
	store.SaveOIDCState(ctx, entry, shortTTL)
	time.Sleep(10 * time.Millisecond)

	// Insert a fresh entry with long TTL — save triggers cleanup.
	fresh := auth.StateEntry{
		State:        "fresh-state",
		ProviderID:   "test",
		CodeVerifier: "v2",
		RedirectURL:  "/",
		CreatedAt:    time.Now(),
	}
	store.SaveOIDCState(ctx, fresh, longTTL)

	// The fresh entry should still be readable (has long TTL).
	got, err := store.GetOIDCState(ctx, "fresh-state", longTTL)
	if err != nil {
		t.Fatalf("GetOIDCState: %v", err)
	}
	if got == nil {
		t.Error("fresh state should be found")
	}
}

func TestOIDCStateManagerWithSQLiteStore(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	// Create an OIDC manager with SQLite-backed state store.
	mgr := auth.NewOIDCManagerWithStore(auth.OIDCConfig{
		Providers: map[string]auth.OIDCProviderConfig{
			"test": {
				Issuer:                "https://auth.example.com",
				ClientID:              "my-client",
				RedirectURI:           "http://localhost/callback",
				AuthorizationEndpoint: "https://auth.example.com/authorize",
				PKCEEnabled:           true,
			},
		},
	}, auth.NewUserStore(), auth.NewTokenSigner("secret", time.Hour), store)

	// Start login — should persist state to SQLite.
	url, err := mgr.StartLogin("test", "http://localhost:3000")
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	if url == "" {
		t.Error("expected non-empty authorization URL")
	}
}

// ---------------------------------------------------------------------------
// SQLite User Store tests
// ---------------------------------------------------------------------------

func TestSQLiteUserStoreCreateAndGet(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	us := NewSQLiteUserStore(store)
	user := &auth.User{ID: "u1", Name: "Alice", Role: "admin", Password: "secret"}

	if err := us.Create(user); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, ok := us.Get("u1")
	if !ok {
		t.Fatal("user should exist")
	}
	if got.Name != "Alice" {
		t.Errorf("Name = %q, want Alice", got.Name)
	}
	if got.PasswordHash == "" {
		t.Error("PasswordHash should be set after Create")
	}
}

func TestSQLiteUserStoreDuplicateCreate(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	us := NewSQLiteUserStore(store)
	us.Create(&auth.User{ID: "u1", Name: "Alice"})

	err = us.Create(&auth.User{ID: "u1", Name: "Bob"})
	if err == nil {
		t.Error("expected error for duplicate user")
	}
}

func TestSQLiteUserStoreAuthenticatePassword(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	us := NewSQLiteUserStore(store)
	us.Create(&auth.User{ID: "u1", Name: "Alice", Password: "correct"})

	u, err := us.AuthenticatePassword("u1", "correct")
	if err != nil {
		t.Fatalf("AuthenticatePassword: %v", err)
	}
	if u.Name != "Alice" {
		t.Errorf("Name = %q, want Alice", u.Name)
	}

	_, err = us.AuthenticatePassword("u1", "wrong")
	if err == nil {
		t.Error("expected error for wrong password")
	}
}

func TestSQLiteUserStoreGetNotFound(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	us := NewSQLiteUserStore(store)
	_, ok := us.Get("nonexistent")
	if ok {
		t.Error("expected not found for nonexistent user")
	}
}

func TestSQLiteUserStoreUpdate(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	us := NewSQLiteUserStore(store)
	us.Create(&auth.User{ID: "u1", Name: "Alice", Email: "alice@example.com"})

	err = us.Update("u1", auth.User{Name: "Alice Updated", Email: "new@example.com"})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}

	got, _ := us.Get("u1")
	if got.Name != "Alice Updated" {
		t.Errorf("Name = %q, want Alice Updated", got.Name)
	}
	if got.Email != "new@example.com" {
		t.Errorf("Email = %q, want new@example.com", got.Email)
	}
}

func TestSQLiteUserStoreUpdateNotFound(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	us := NewSQLiteUserStore(store)
	err = us.Update("nonexistent", auth.User{Name: "Nope"})
	if err == nil {
		t.Error("expected error for updating nonexistent user")
	}
}

func TestSQLiteUserStoreChangePassword(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	us := NewSQLiteUserStore(store)
	us.Create(&auth.User{ID: "u1", Name: "Alice", Password: "oldpass"})

	err = us.ChangePassword("u1", "oldpass", "newpass123")
	if err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}

	// Old password should no longer work.
	_, err = us.AuthenticatePassword("u1", "oldpass")
	if err == nil {
		t.Error("old password should no longer work after change")
	}

	// New password should work.
	_, err = us.AuthenticatePassword("u1", "newpass123")
	if err != nil {
		t.Fatalf("AuthenticatePassword with new password: %v", err)
	}
}

func TestSQLiteUserStoreChangePasswordWrongOld(t *testing.T) {
	store, err := New(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	us := NewSQLiteUserStore(store)
	us.Create(&auth.User{ID: "u1", Name: "Alice", Password: "oldpass"})

	err = us.ChangePassword("u1", "wrongold", "newpass123")
	if err == nil {
		t.Error("expected error when old password is wrong")
	}
}

func TestSQLiteUserStorePersistence(t *testing.T) {
	dir := t.TempDir()
	dbPath := dir + "/test.db"

	// Create store and add a user.
	store1, err := New(dbPath)
	if err != nil {
		t.Fatalf("open store1: %v", err)
	}
	us1 := NewSQLiteUserStore(store1)
	us1.Create(&auth.User{ID: "u1", Name: "Alice", Password: "secret"})
	store1.Close()

	// Reopen the store and verify the user is still there.
	store2, err := New(dbPath)
	if err != nil {
		t.Fatalf("open store2: %v", err)
	}
	defer store2.Close()
	us2 := NewSQLiteUserStore(store2)

	u, ok := us2.Get("u1")
	if !ok {
		t.Fatal("user should exist after reopen")
	}
	if u.Name != "Alice" {
		t.Errorf("Name = %q, want Alice", u.Name)
	}

	// Password should still work.
	_, err = us2.AuthenticatePassword("u1", "secret")
	if err != nil {
		t.Fatalf("AuthenticatePassword after reopen: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Schema tests
// ---------------------------------------------------------------------------

func TestSchemaIdempotent(t *testing.T) {
	dir := t.TempDir()
	dbPath := dir + "/test.db"

	// Open and close — runs schema once.
	store1, err := New(dbPath)
	if err != nil {
		t.Fatalf("open store1: %v", err)
	}
	store1.Close()

	// Reopen — schema should run again without error (IF NOT EXISTS).
	store2, err := New(dbPath)
	if err != nil {
		t.Fatalf("open store2: %v", err)
	}
	store2.Close()
}

func TestSchemaAllTablesExist(t *testing.T) {
	dir := t.TempDir()
	dbPath := dir + "/test.db"

	store, err := New(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	expectedTables := []string{
		"threads", "runs", "feedback", "oidc_states",
		"users", "channel_mappings", "channel_connections",
		"channel_oauth_states",
	}

	for _, table := range expectedTables {
		var count int
		err := store.db.QueryRow(
			"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?",
			table,
		).Scan(&count)
		if err != nil {
			t.Fatalf("check table %s: %v", table, err)
		}
		if count != 1 {
			t.Errorf("table %s not found (count=%d)", table, count)
		}
	}
}
