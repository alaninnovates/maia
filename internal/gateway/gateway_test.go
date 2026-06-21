package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/auth"
	"github.com/alaninnovates/maia/internal/channel"
	"github.com/alaninnovates/maia/internal/config"
	"github.com/alaninnovates/maia/internal/memory"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model/fake"
	"github.com/alaninnovates/maia/internal/skill"
	"github.com/alaninnovates/maia/internal/tool"
	"github.com/alaninnovates/maia/internal/tool/builtin"

	_ "modernc.org/sqlite"
)

// mockStore implements Store for testing.
type mockStore struct {
	threads    map[string]*threadEntry
	runs       map[string]*RunMeta
	checkpoints map[string]*Checkpoint
	nextID     int
}

type threadEntry struct {
	meta  ThreadMeta
	state state.State
}

func newMockStore() *mockStore {
	return &mockStore{
		threads: make(map[string]*threadEntry),
		runs:    make(map[string]*RunMeta),
	}
}

func (s *mockStore) CreateThread(_ context.Context, _ string, metadata map[string]any, threadID ...string) (ThreadMeta, error) {
	id := fmt.Sprintf("thread-%d", s.nextID)
	if len(threadID) > 0 && threadID[0] != "" {
		id = threadID[0]
	} else {
		s.nextID++
	}
	// If a specific ID was requested and the thread already exists, return it.
	if len(threadID) > 0 && threadID[0] != "" {
		if entry, ok := s.threads[id]; ok {
			return entry.meta, nil
		}
	}
	now := time.Now().UTC()
	if metadata == nil {
		metadata = map[string]any{}
	}
	meta := ThreadMeta{
		ID:        id,
		CreatedAt: now,
		UpdatedAt: now,
		Metadata:  metadata,
		Status:    "idle",
	}
	s.threads[id] = &threadEntry{meta: meta, state: state.State{}}
	return meta, nil
}

func (s *mockStore) GetThread(_ context.Context, threadID string) (ThreadMeta, state.State, error) {
	entry, ok := s.threads[threadID]
	if !ok {
		return ThreadMeta{}, state.State{}, fmt.Errorf("not found: %s", threadID)
	}
	return entry.meta, entry.state, nil
}

func (s *mockStore) UpdateThread(_ context.Context, threadID string, st state.State) error {
	entry, ok := s.threads[threadID]
	if !ok {
		return fmt.Errorf("not found: %s", threadID)
	}
	entry.state = st
	entry.meta.Title = st.Title
	entry.meta.UpdatedAt = time.Now().UTC()
	return nil
}

func (s *mockStore) UpdateThreadMeta(_ context.Context, threadID string, metadata map[string]any) error {
	entry, ok := s.threads[threadID]
	if !ok {
		return fmt.Errorf("not found: %s", threadID)
	}
	entry.meta.Metadata = metadata
	entry.meta.UpdatedAt = time.Now().UTC()
	return nil
}

func (s *mockStore) SearchThreads(_ context.Context, _ string, _ ThreadSearchQuery) ([]ThreadMeta, error) {
	var out []ThreadMeta
	for _, entry := range s.threads {
		out = append(out, entry.meta)
	}
	return out, nil
}

func (s *mockStore) DeleteThread(_ context.Context, threadID string) error {
	delete(s.threads, threadID)
	return nil
}

func (s *mockStore) ListRuns(_ context.Context, threadID string) ([]RunMeta, error) {
	var out []RunMeta
	for _, rm := range s.runs {
		if rm.ThreadID == threadID {
			out = append(out, *rm)
		}
	}
	return out, nil
}

func (s *mockStore) CreateRun(_ context.Context, threadID string, runID string, metadata map[string]any) error {
	if metadata == nil {
		metadata = map[string]any{}
	}
	now := time.Now().UTC()
	s.runs[runID] = &RunMeta{
		RunID:       runID,
		ThreadID:    threadID,
		AssistantID: "lead_agent",
		Status:      "running",
		CreatedAt:   now,
		UpdatedAt:   now,
		Metadata:    metadata,
	}
	return nil
}

func (s *mockStore) UpdateRunStatus(_ context.Context, runID string, status string) error {
	rm, ok := s.runs[runID]
	if !ok {
		return fmt.Errorf("not found: %s", runID)
	}
	rm.Status = status
	rm.UpdatedAt = time.Now().UTC()
	return nil
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestCreateThread(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/api/threads", "application/json", nil)
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, body)
	}

	var thread APIThread
	if err := json.NewDecoder(resp.Body).Decode(&thread); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if thread.ThreadID == "" {
		t.Fatal("expected thread_id in response")
	}
	if thread.Status != "idle" {
		t.Fatalf("expected idle status, got %q", thread.Status)
	}
}

func TestCreateThreadWithMetadata(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	body := `{"metadata":{"agent_name":"test"}}`
	resp, err := http.Post(srv.URL+"/api/threads", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", resp.StatusCode)
	}

	var thread APIThread
	if err := json.NewDecoder(resp.Body).Decode(&thread); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if thread.Metadata["agent_name"] != "test" {
		t.Fatalf("expected agent_name metadata, got %v", thread.Metadata)
	}
}

func TestCreateThreadWithCustomID(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	body := `{"thread_id":"my-custom-thread-id"}`
	resp, err := http.Post(srv.URL+"/api/threads", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, raw)
	}

	var thread APIThread
	if err := json.NewDecoder(resp.Body).Decode(&thread); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if thread.ThreadID != "my-custom-thread-id" {
		t.Fatalf("expected thread_id %q, got %q", "my-custom-thread-id", thread.ThreadID)
	}
}

func TestSuggestionsConfig(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/suggestions/config")
	if err != nil {
		t.Fatalf("get suggestions config: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if result["enabled"] != true {
		t.Fatalf("expected enabled=true, got %v", result["enabled"])
	}
}

func TestCreateThreadDuplicateIDReturnsExisting(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Create a thread with a custom ID.
	body1 := `{"thread_id":"dup-thread-id","metadata":{"key":"value1"}}`
	resp1, err := http.Post(srv.URL+"/api/threads", "application/json", strings.NewReader(body1))
	if err != nil {
		t.Fatalf("first create: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp1.Body)
		t.Fatalf("expected 201, got %d: %s", resp1.StatusCode, raw)
	}

	// Create the same thread again — should succeed (return existing).
	body2 := `{"thread_id":"dup-thread-id","metadata":{"key":"value2"}}`
	resp2, err := http.Post(srv.URL+"/api/threads", "application/json", strings.NewReader(body2))
	if err != nil {
		t.Fatalf("duplicate create: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp2.Body)
		t.Fatalf("expected 201 for duplicate, got %d: %s", resp2.StatusCode, raw)
	}
}

func TestSearchThreads(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	store.CreateThread(context.Background(), "default", nil)

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Test GET /api/threads/search
	resp, err := http.Get(srv.URL + "/api/threads/search")
	if err != nil {
		t.Fatalf("search threads: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var threads []APIThread
	if err := json.NewDecoder(resp.Body).Decode(&threads); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("expected 1 thread, got %d", len(threads))
	}

	// Test POST /api/threads/search
	resp2, err := http.Post(srv.URL+"/api/threads/search", "application/json", strings.NewReader(`{"limit":10}`))
	if err != nil {
		t.Fatalf("search threads POST: %v", err)
	}
	defer resp2.Body.Close()

	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for POST search, got %d", resp2.StatusCode)
	}

	// Test legacy GET /api/threads
	resp3, err := http.Get(srv.URL + "/api/threads")
	if err != nil {
		t.Fatalf("list threads: %v", err)
	}
	defer resp3.Body.Close()

	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for legacy list, got %d", resp3.StatusCode)
	}
}

func TestGetThread(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	meta, _ := store.CreateThread(context.Background(), "default", nil)

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/threads/" + meta.ID)
	if err != nil {
		t.Fatalf("get thread: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var thread APIThread
	if err := json.NewDecoder(resp.Body).Decode(&thread); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if thread.ThreadID != meta.ID {
		t.Fatalf("expected thread_id %q, got %q", meta.ID, thread.ThreadID)
	}
}

func TestDeleteThread(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	meta, _ := store.CreateThread(context.Background(), "default", nil)

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/threads/"+meta.ID, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete thread: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", resp.StatusCode)
	}
}

func TestGetThreadState(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	meta, _ := store.CreateThread(context.Background(), "default", nil)

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/threads/" + meta.ID + "/state")
	if err != nil {
		t.Fatalf("get thread state: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var ts APIThreadState
	if err := json.NewDecoder(resp.Body).Decode(&ts); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if ts.Checkpoint.ThreadID != meta.ID {
		t.Fatalf("expected checkpoint thread_id %q, got %q", meta.ID, ts.Checkpoint.ThreadID)
	}
}

func TestGetThreadHistory(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	meta, _ := store.CreateThread(context.Background(), "default", nil)

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/threads/" + meta.ID + "/history")
	if err != nil {
		t.Fatalf("get thread history: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var history []APIThreadState
	if err := json.NewDecoder(resp.Body).Decode(&history); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(history) != 1 {
		t.Fatalf("expected 1 history entry, got %d", len(history))
	}
}

func TestStreamRun(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider(
		fake.SimpleResponse("Hello! How can I help?"),
	)
	tools := tool.NewRegistry()
	store := newMockStore()
	meta, _ := store.CreateThread(context.Background(), "default", nil)

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	body := `{"input":{"messages":[{"type":"human","content":"hello"}]},"assistant_id":"lead_agent"}`
	resp, err := http.Post(srv.URL+"/api/threads/"+meta.ID+"/runs/stream", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("stream run: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, b)
	}

	ct := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", ct)
	}

	// Read the SSE stream.
	data, _ := io.ReadAll(resp.Body)
	s := string(data)

	// Should contain at least a "values" event and "end" event.
	if !strings.Contains(s, "event: values") && !strings.Contains(s, "event: updates") {
		t.Fatalf("expected SSE events in stream, got: %s", s[:min(len(s), 500)])
	}
	if !strings.Contains(s, "event: end") {
		t.Fatalf("expected end event in stream, got: %s", s[:min(len(s), 500)])
	}
}

func TestCreateRun(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider(
		fake.SimpleResponse("Hello! How can I help?"),
	)
	tools := tool.NewRegistry()
	store := newMockStore()
	meta, _ := store.CreateThread(context.Background(), "default", nil)

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	body := `{"input":{"messages":[{"type":"human","content":"hello"}]},"assistant_id":"lead_agent"}`
	resp, err := http.Post(srv.URL+"/api/threads/"+meta.ID+"/runs", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, b)
	}

	var run APIRun
	if err := json.NewDecoder(resp.Body).Decode(&run); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if run.Status != "success" {
		t.Fatalf("expected success status, got %q", run.Status)
	}
}

func TestCORS(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Preflight request.
	req, _ := http.NewRequest(http.MethodOptions, srv.URL+"/api/threads", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	req.Header.Set("Access-Control-Request-Method", "POST")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("cors preflight: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 for preflight, got %d", resp.StatusCode)
	}
	acao := resp.Header.Get("Access-Control-Allow-Origin")
	if acao != "http://localhost:3000" {
		t.Fatalf("expected Access-Control-Allow-Origin, got %q", acao)
	}

	// Regular request with Origin header.
	req2, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/threads/search", nil)
	req2.Header.Set("Origin", "http://localhost:3000")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("cors regular: %v", err)
	}
	defer resp2.Body.Close()

	acao2 := resp2.Header.Get("Access-Control-Allow-Origin")
	if acao2 != "http://localhost:3000" {
		t.Fatalf("expected Access-Control-Allow-Origin on regular request, got %q", acao2)
	}
}

func TestAuthRequired(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	cfg.Auth.Keys = []string{"valid-key"}
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// No auth header — should fail.
	resp, err := http.Post(srv.URL+"/api/threads", "application/json", nil)
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}

	// Valid auth + CSRF token — should succeed.
	// First get a CSRF token from a GET request.
	getResp, err := http.Get(srv.URL + "/api/health")
	if err != nil {
		t.Fatalf("health: %v", err)
	}
	getResp.Body.Close()

	var csrfToken string
	for _, c := range getResp.Cookies() {
		if c.Name == "csrf_token" {
			csrfToken = c.Value
			break
		}
	}

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/threads", nil)
	req.Header.Set("Authorization", "Bearer valid-key")
	req.Header.Set("X-CSRF-Token", csrfToken)
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: csrfToken})
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create thread with auth: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 with valid auth, got %d", resp.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Memory endpoint tests
// ---------------------------------------------------------------------------

func TestMemoryEndpointsNoStore(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// GET /api/memory without memory store returns empty data.
	resp, err := http.Get(srv.URL + "/api/memory")
	if err != nil {
		t.Fatalf("get memory: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	// DELETE /api/memory without store returns 404.
	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/memory", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete memory: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", resp.StatusCode)
	}

	// POST /api/memory/facts without store returns 404.
	resp, err = http.Post(srv.URL+"/api/memory/facts", "application/json", strings.NewReader(`{"content":"test"}`))
	if err != nil {
		t.Fatalf("create fact: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", resp.StatusCode)
	}
}

func TestMemoryEndpointsWithStore(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	memStore := memory.NewStorage(t.TempDir())

	gw := New(cfg, provider, tools, nil, store, memStore, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// GET /api/memory returns empty memory.
	resp, err := http.Get(srv.URL + "/api/memory")
	if err != nil {
		t.Fatalf("get memory: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	// Create a fact.
	resp, err = http.Post(srv.URL+"/api/memory/facts", "application/json",
		strings.NewReader(`{"content":"likes Go","category":"preference","confidence":0.9}`))
	if err != nil {
		t.Fatalf("create fact: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, body)
	}

	var createResult memory.Data
	json.NewDecoder(resp.Body).Decode(&createResult)
	if len(createResult.Facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(createResult.Facts))
	}
	factID := createResult.Facts[0].ID

	// GET /api/memory now has the fact.
	resp, err = http.Get(srv.URL + "/api/memory")
	if err != nil {
		t.Fatalf("get memory: %v", err)
	}
	defer resp.Body.Close()
	var getResult memory.Data
	json.NewDecoder(resp.Body).Decode(&getResult)
	if len(getResult.Facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(getResult.Facts))
	}

	// Update the fact.
	req, _ := http.NewRequest(http.MethodPatch, srv.URL+"/api/memory/facts/"+factID,
		strings.NewReader(`{"content":"loves Go","confidence":0.95}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("update fact: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var updateResult memory.Data
	json.NewDecoder(resp.Body).Decode(&updateResult)
	if updateResult.Facts[0].Content != "loves Go" {
		t.Errorf("fact content = %q", updateResult.Facts[0].Content)
	}

	// Delete the fact.
	req, _ = http.NewRequest(http.MethodDelete, srv.URL+"/api/memory/facts/"+factID, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete fact: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	// Clear all memory.
	req, _ = http.NewRequest(http.MethodDelete, srv.URL+"/api/memory", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("clear memory: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
}

func TestMemoryCreateFactValidation(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	memStore := memory.NewStorage(t.TempDir())

	gw := New(cfg, provider, tools, nil, store, memStore, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Empty content should return 400.
	resp, err := http.Post(srv.URL+"/api/memory/facts", "application/json",
		strings.NewReader(`{"content":"","category":"test","confidence":0.8}`))
	if err != nil {
		t.Fatalf("create fact: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (s *mockStore) SaveCheckpoint(_ context.Context, threadID string, st state.State, _ string) (string, error) {
	id := fmt.Sprintf("ckpt-%d", len(st.Messages))
	return id, nil
}

func (s *mockStore) ListCheckpoints(_ context.Context, threadID string, limit int) ([]Checkpoint, error) {
	return []Checkpoint{}, nil
}

func (s *mockStore) GetCheckpoint(_ context.Context, checkpointID string) (*Checkpoint, error) {
	if s.checkpoints != nil {
		if cp, ok := s.checkpoints[checkpointID]; ok {
			return cp, nil
		}
	}
	return nil, nil
}

func (s *mockStore) GetLatestCheckpointID(_ context.Context, _ string) (string, error) {
	return "", nil
}

func (s *mockStore) GetCheckpointBeforeMessage(_ context.Context, threadID string, messageID string) (*Checkpoint, error) {
	return nil, nil
}

func (s *mockStore) DeleteCheckpointsAfter(_ context.Context, threadID string, after time.Time) error {
	return nil
}

func (s *mockStore) DB() *sql.DB {
	return nil
}

func (s *mockStore) SaveFeedback(_ context.Context, _, _, _ string, _ int, _ string) (string, error) {
	return "fb-mock", nil
}

func (s *mockStore) GetFeedback(_ context.Context, _, _ string) (*FeedbackRecord, error) {
	return nil, nil
}

func (s *mockStore) DeleteFeedback(_ context.Context, _, _, _ string) error {
	return nil
}

func TestGetThreadHistoryWithCheckpoints(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider(
		fake.SimpleResponse("Hello!"),
	)
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	meta, _ := store.CreateThread(context.Background(), "default", nil)

	// Run a stream to create a checkpoint.
	body := `{"input":{"messages":[{"type":"human","content":"hello"}]},"assistant_id":"lead_agent"}`
	resp, err := http.Post(srv.URL+"/api/threads/"+meta.ID+"/runs/stream", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("stream run: %v", err)
	}
	io.ReadAll(resp.Body)
	resp.Body.Close()

	// Get history.
	resp, err = http.Get(srv.URL + "/api/threads/" + meta.ID + "/history")
	if err != nil {
		t.Fatalf("get history: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var history []APIThreadState
	if err := json.NewDecoder(resp.Body).Decode(&history); err != nil {
		t.Fatalf("decode history: %v", err)
	}
	if len(history) < 1 {
		t.Fatalf("expected at least 1 history entry, got %d", len(history))
	}
}

func TestRegeneratePrepare(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider(
		fake.SimpleResponse("Hello!"),
	)
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	meta, _ := store.CreateThread(context.Background(), "default", nil)

	// Run a stream to create messages.
	body := `{"input":{"messages":[{"type":"human","content":"hello"}]},"assistant_id":"lead_agent"}`
	resp, err := http.Post(srv.URL+"/api/threads/"+meta.ID+"/runs/stream", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("stream run: %v", err)
	}
	io.ReadAll(resp.Body)
	resp.Body.Close()

	// Get current state to find the assistant message ID.
	_, s, _ := store.GetThread(context.Background(), meta.ID)
	var assistantMsgID string
	for _, msg := range s.Messages {
		if msg.Role == "assistant" {
			assistantMsgID = msg.ID
			break
		}
	}
	if assistantMsgID == "" {
		t.Fatal("no assistant message found after run")
	}

	// Call regenerate prepare.
	regenBody := fmt.Sprintf(`{"message_id":"%s"}`, assistantMsgID)
	resp, err = http.Post(srv.URL+"/api/threads/"+meta.ID+"/runs/regenerate/prepare", "application/json", strings.NewReader(regenBody))
	if err != nil {
		t.Fatalf("regenerate prepare: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, b)
	}

	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode result: %v", err)
	}

	// Verify the response structure.
	if _, ok := result["input"]; !ok {
		t.Error("expected 'input' in response")
	}
	if _, ok := result["checkpoint"]; !ok {
		t.Error("expected 'checkpoint' in response")
	}
	if _, ok := result["metadata"]; !ok {
		t.Error("expected 'metadata' in response")
	}
}

func TestRegeneratePrepareInvalidMessageID(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	meta, _ := store.CreateThread(context.Background(), "default", nil)

	// Try with a non-existent message ID.
	regenBody := `{"message_id":"nonexistent-msg"}`
	resp, err := http.Post(srv.URL+"/api/threads/"+meta.ID+"/runs/regenerate/prepare", "application/json", strings.NewReader(regenBody))
	if err != nil {
		t.Fatalf("regenerate prepare: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404, got %d", resp.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Tests: Models, MCP, Feedback, Artifacts
// ---------------------------------------------------------------------------

func TestListModels(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	cfg.Model.Provider = "openai"
	cfg.Model.Name = "gpt-4o"
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/models")
	if err != nil {
		t.Fatalf("get models: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}

	var result struct {
		Models []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Model   string `json:"model"`
		} `json:"models"`
		TokenUsage struct {
			Enabled bool `json:"enabled"`
		} `json:"token_usage"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(result.Models) != 1 {
		t.Fatalf("expected 1 model, got %d", len(result.Models))
	}
	if result.Models[0].Name != "gpt-4o" {
		t.Errorf("model name = %q, want gpt-4o", result.Models[0].Name)
	}
	if !result.TokenUsage.Enabled {
		t.Error("token_usage should be enabled")
	}
}

func TestGetMCPConfig(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	cfg.ExtensionsConfigPath = t.TempDir() + "/nonexistent.json"
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/mcp/config")
	if err != nil {
		t.Fatalf("get mcp config: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}

	var result struct {
		MCPServers map[string]any `json:"mcp_servers"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// No servers configured — should return empty map.
	if len(result.MCPServers) != 0 {
		t.Errorf("expected 0 mcp servers, got %d", len(result.MCPServers))
	}
}

func TestGetMCPConfigWithServers(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false

	// Write a temporary extensions config.
	tmpDir := t.TempDir()
	configPath := tmpDir + "/extensions.json"
	configContent := `{"mcpServers":{"test":{"enabled":true,"command":"echo","args":[],"env":{"SECRET":"mysecret"},"description":"Test server"}}}`
	if err := os.WriteFile(configPath, []byte(configContent), 0644); err != nil {
		t.Fatal(err)
	}
	cfg.ExtensionsConfigPath = configPath

	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/mcp/config")
	if err != nil {
		t.Fatalf("get mcp config: %v", err)
	}
	defer resp.Body.Close()

	var result struct {
		MCPServers map[string]struct {
			Enabled     bool              `json:"enabled"`
			Command     string            `json:"command"`
			Env         map[string]string `json:"env"`
			Description string            `json:"description"`
		} `json:"mcp_servers"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode: %v", err)
	}

	srv1, ok := result.MCPServers["test"]
	if !ok {
		t.Fatal("expected 'test' server in response")
	}
	if !srv1.Enabled {
		t.Error("test server should be enabled")
	}
	if srv1.Command != "echo" {
		t.Errorf("command = %q, want echo", srv1.Command)
	}
	// Env values should be masked.
	if v, ok := srv1.Env["SECRET"]; !ok || v != "***" {
		t.Errorf("SECRET env = %q, want ***", srv1.Env["SECRET"])
	}
}

func TestUpsertFeedback(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Create a thread first.
	threadMeta, _ := store.CreateThread(context.Background(), "default", nil)

	// Submit feedback.
	body := `{"rating":1,"comment":"great response"}`
	req, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/threads/"+threadMeta.ID+"/runs/run-1/feedback", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{}
	httpResp, err := client.Do(req)
	if err != nil {
		t.Fatalf("upsert feedback: %v", err)
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(httpResp.Body)
		t.Fatalf("expected 200, got %d: %s", httpResp.StatusCode, respBody)
	}

	var result map[string]any
	json.NewDecoder(httpResp.Body).Decode(&result)
	if result["rating"] != float64(1) {
		t.Errorf("rating = %v, want 1", result["rating"])
	}
}

func TestUpsertFeedbackInvalidRating(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	threadMeta, _ := store.CreateThread(context.Background(), "default", nil)

	body := `{"rating":5}`
	req, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/threads/"+threadMeta.ID+"/runs/run-1/feedback", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("upsert feedback: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for invalid rating, got %d", resp.StatusCode)
	}
}

func TestGetArtifactNoSandbox(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/threads/thread-0/artifacts/output/test.txt")
	if err != nil {
		t.Fatalf("get artifact: %v", err)
	}
	defer resp.Body.Close()

	// Should return 503 when sandbox is not configured.
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", resp.StatusCode)
	}
}

func TestGetArtifactWithSandbox(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	// Create a real sandbox with a test file.
	sandboxDir := t.TempDir()
	sandbox, err := builtin.NewSandbox(sandboxDir)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(sandboxDir+"/outputs", 0755)
	os.WriteFile(sandboxDir+"/outputs/report.md", []byte("# Report\nHello world"), 0644)

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, sandbox, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Create a thread with an artifact.
	threadMeta, _ := store.CreateThread(context.Background(), "default", nil)
	threadState := state.State{
		Artifacts: []string{"/outputs/report.md"},
	}
	store.UpdateThread(context.Background(), threadMeta.ID, threadState)

	// Request the artifact.
	resp, err := http.Get(srv.URL + "/api/threads/" + threadMeta.ID + "/artifacts/outputs/report.md")
	if err != nil {
		t.Fatalf("get artifact: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}

	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "Hello world") {
		t.Errorf("artifact body = %q, want to contain 'Hello world'", string(body))
	}
}

func TestGetArtifactNotFound(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	sandboxDir := t.TempDir()
	sandbox, _ := builtin.NewSandbox(sandboxDir)

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, sandbox, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	threadMeta, _ := store.CreateThread(context.Background(), "default", nil)

	// Request an artifact that doesn't exist in thread state.
	resp, err := http.Get(srv.URL + "/api/threads/" + threadMeta.ID + "/artifacts/outputs/missing.txt")
	if err != nil {
		t.Fatalf("get artifact: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404, got %d", resp.StatusCode)
	}
}

func TestDeleteFeedback(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	threadMeta, _ := store.CreateThread(context.Background(), "default", nil)

	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/threads/"+threadMeta.ID+"/runs/run-1/feedback", nil)
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("delete feedback: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
}

func TestAuthMeWithoutAuth(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/v1/auth/me")
	if err != nil {
		t.Fatalf("auth me: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if result["id"] != "default" {
		t.Errorf("id = %v, want default", result["id"])
	}
	if result["is_admin"] != true {
		t.Errorf("is_admin = %v, want true", result["is_admin"])
	}
}

func TestAuthMeWithJWT(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	userStore := auth.NewUserStore()
	userStore.Create(&auth.User{ID: "alice", Name: "Alice", Email: "alice@test.com", Role: "admin", Password: "secret"})

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Create a JWT token for alice.
	token, err := tokenSigner.CreateToken("alice")
	if err != nil {
		t.Fatalf("create token: %v", err)
	}

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("auth me with JWT: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}

	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if result["id"] != "alice" {
		t.Errorf("id = %v, want alice", result["id"])
	}
	if result["name"] != "Alice" {
		t.Errorf("name = %v, want Alice", result["name"])
	}
	if result["is_admin"] != true {
		t.Errorf("is_admin = %v, want true", result["is_admin"])
	}
}

func TestAuthMeUnauthorized(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/v1/auth/me")
	if err != nil {
		t.Fatalf("auth me: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", resp.StatusCode)
	}
}

func TestOIDCProvidersNotConfigured(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/auth/oidc/providers")
	if err != nil {
		t.Fatalf("oidc providers: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	providers, ok := result["providers"].([]any)
	if !ok || len(providers) != 0 {
		t.Errorf("providers = %v, want empty list", result["providers"])
	}
}

func TestOIDCLoginNotConfigured(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/auth/oidc/google/login")
	if err != nil {
		t.Fatalf("oidc login: %v", err)
	}
	defer resp.Body.Close()

	// Should return 501 (Not Implemented) when OIDC is not configured.
	if resp.StatusCode != http.StatusNotImplemented {
		t.Errorf("expected 501, got %d", resp.StatusCode)
	}
}

func TestOIDCCallbackNotConfigured(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/auth/oidc/callback?state=x&code=y")
	if err != nil {
		t.Fatalf("oidc callback: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotImplemented {
		t.Errorf("expected 501, got %d", resp.StatusCode)
	}
}

func TestLoginAndRegister(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	userStore := auth.NewUserStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Register a new user.
	resp, err := http.Post(srv.URL+"/api/auth/register", "application/json",
		strings.NewReader(`{"user_id":"bob","name":"Bob","password":"pass123"}`))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, body)
	}

	var regResult map[string]any
	json.NewDecoder(resp.Body).Decode(&regResult)
	if regResult["user_id"] != "bob" {
		t.Errorf("user_id = %v, want bob", regResult["user_id"])
	}
	if regResult["access_token"] == nil {
		t.Error("expected access_token in register response")
	}

	// Login with the same user.
	resp, err = http.Post(srv.URL+"/api/auth/login", "application/json",
		strings.NewReader(`{"user_id":"bob","password":"pass123"}`))
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}

	var loginResult map[string]any
	json.NewDecoder(resp.Body).Decode(&loginResult)
	if loginResult["token_type"] != "Bearer" {
		t.Errorf("token_type = %v, want Bearer", loginResult["token_type"])
	}

	// Login with wrong password should fail.
	resp, err = http.Post(srv.URL+"/api/auth/login", "application/json",
		strings.NewReader(`{"user_id":"bob","password":"wrong"}`))
	if err != nil {
		t.Fatalf("login wrong password: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", resp.StatusCode)
	}
}

func TestUpdateThreadStateRestoreCheckpoint(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider(
		fake.SimpleResponse("Hello!"),
	)
	tools := tool.NewRegistry()
	store := newMockStore()

	// Pre-populate a checkpoint.
	threadMeta, _ := store.CreateThread(context.Background(), "default", nil)
	checkpointState := state.State{
		Title:    "Old State",
		Messages: []message.Message{message.NewUserMessage("old message")},
	}
	ckptID, _ := store.SaveCheckpoint(context.Background(), threadMeta.ID, checkpointState, "")

	// Configure mock to return the checkpoint.
	store.checkpoints = map[string]*Checkpoint{
		ckptID: {
			ID:       ckptID,
			ThreadID: threadMeta.ID,
			State:    checkpointState,
		},
	}

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Update thread state with checkpoint_id to restore.
	body := fmt.Sprintf(`{"checkpoint_id":"%s"}`, ckptID)
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/threads/"+threadMeta.ID+"/state", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("restore checkpoint: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, respBody)
	}
}

// ---------------------------------------------------------------------------
// CSRF Protection tests
// ---------------------------------------------------------------------------

func TestCSRFCookieSetOnGetRequests(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/health")
	if err != nil {
		t.Fatalf("health: %v", err)
	}
	defer resp.Body.Close()

	// CSRF cookie should be set on every response.
	var csrfCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "csrf_token" {
			csrfCookie = c
			break
		}
	}
	if csrfCookie == nil {
		t.Fatal("expected csrf_token cookie to be set")
	}
	if csrfCookie.Value == "" {
		t.Error("csrf_token cookie value should not be empty")
	}
	if csrfCookie.HttpOnly {
		t.Error("csrf_token cookie should not be HttpOnly (frontend JS must read it)")
	}
	if csrfCookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("csrf_token SameSite = %v, want Lax", csrfCookie.SameSite)
	}
}

func TestCSRFEnforcedOnPostWithAuth(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	cfg.Auth.Keys = []string{"test-key"}
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// POST without CSRF token header — should be rejected.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/threads", nil)
	req.Header.Set("Authorization", "Bearer test-key")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post without csrf: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 (CSRF missing), got %d", resp.StatusCode)
	}
}

func TestCSRFPassesWithValidToken(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	cfg.Auth.Keys = []string{"test-key"}
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// First, make a GET request to get the CSRF cookie.
	getResp, err := http.Get(srv.URL + "/api/health")
	if err != nil {
		t.Fatalf("get health: %v", err)
	}
	getResp.Body.Close()

	var csrfToken string
	for _, c := range getResp.Cookies() {
		if c.Name == "csrf_token" {
			csrfToken = c.Value
			break
		}
	}
	if csrfToken == "" {
		t.Fatal("no csrf_token cookie in GET response")
	}

	// Now make a POST request with the CSRF token in both cookie and header.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/threads", nil)
	req.Header.Set("Authorization", "Bearer test-key")
	req.Header.Set("X-CSRF-Token", csrfToken)
	// Set the cookie on the request too.
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: csrfToken})

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post with csrf: %v", err)
	}
	defer resp.Body.Close()

	// Should NOT be 403 — CSRF check should pass.
	if resp.StatusCode == http.StatusForbidden {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected CSRF to pass, got 403: %s", body)
	}
}

func TestCSRFExemptWhenAuthDisabled(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// POST without CSRF token — should pass because auth is disabled.
	resp, err := http.Post(srv.URL+"/api/threads", "application/json", nil)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden {
		t.Fatal("CSRF should not be enforced when auth is disabled")
	}
}

func TestCSRFExemptOIDCCallback(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// GET to OIDC callback without CSRF — should not be 403.
	resp, err := http.Get(srv.URL + "/api/auth/oidc/callback?state=x&code=y")
	if err != nil {
		t.Fatalf("oidc callback: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden {
		t.Fatal("OIDC callback should be CSRF-exempt")
	}
}

func TestCSRFTokenMismatch(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	cfg.Auth.Keys = []string{"test-key"}
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/threads", nil)
	req.Header.Set("Authorization", "Bearer test-key")
	req.Header.Set("X-CSRF-Token", "wrong-token-value")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: "different-cookie-value"})

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post with mismatched csrf: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for CSRF mismatch, got %d", resp.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Health endpoint tests
// ---------------------------------------------------------------------------

func TestHealthEndpoint(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/health")
	if err != nil {
		t.Fatalf("health: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if result["status"] != "ok" {
		t.Errorf("status = %v, want ok", result["status"])
	}
}

// ---------------------------------------------------------------------------
// Skill CRUD endpoint tests
// ---------------------------------------------------------------------------

func TestListSkillsNoStorage(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/skills")
	if err != nil {
		t.Fatalf("list skills: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	skills, ok := result["skills"].([]any)
	if !ok {
		t.Fatal("skills should be a list")
	}
	if len(skills) != 0 {
		t.Errorf("expected 0 skills, got %d", len(skills))
	}
}

func TestSkillCRUDWithStorage(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	skillDir := t.TempDir()
	skillStorage := skill.NewStorage(skillDir)

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, skillStorage, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Create a skill.
	createBody := `{"name":"my-custom","description":"A custom skill","content":"# My Skill\nDo things."}`
	resp, err := http.Post(srv.URL+"/api/skills", "application/json", strings.NewReader(createBody))
	if err != nil {
		t.Fatalf("create skill: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, b)
	}

	var created map[string]any
	json.NewDecoder(resp.Body).Decode(&created)
	if created["name"] != "my-custom" {
		t.Errorf("name = %v, want my-custom", created["name"])
	}
	if created["category"] != "custom" {
		t.Errorf("category = %v, want custom", created["category"])
	}

	// List skills — should contain the created skill.
	resp, err = http.Get(srv.URL + "/api/skills")
	if err != nil {
		t.Fatalf("list skills: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var listResult map[string]any
	json.NewDecoder(resp.Body).Decode(&listResult)
	skills := listResult["skills"].([]any)
	if len(skills) != 1 {
		t.Fatalf("expected 1 skill, got %d", len(skills))
	}

	// Get the skill.
	resp, err = http.Get(srv.URL + "/api/skills/my-custom")
	if err != nil {
		t.Fatalf("get skill: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, b)
	}
	var getResult map[string]any
	json.NewDecoder(resp.Body).Decode(&getResult)
	if getResult["content"] != "# My Skill\nDo things." {
		t.Errorf("content = %v", getResult["content"])
	}

	// Update the skill.
	updateBody := `{"description":"Updated description","content":"# Updated\nNew content."}`
	req, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/skills/my-custom", strings.NewReader(updateBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("update skill: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, b)
	}
	var updateResult map[string]any
	json.NewDecoder(resp.Body).Decode(&updateResult)
	if updateResult["description"] != "Updated description" {
		t.Errorf("description = %v, want Updated description", updateResult["description"])
	}

	// Delete the skill.
	req, _ = http.NewRequest(http.MethodDelete, srv.URL+"/api/skills/my-custom", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete skill: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", resp.StatusCode)
	}

	// Get should now return 404.
	resp, err = http.Get(srv.URL + "/api/skills/my-custom")
	if err != nil {
		t.Fatalf("get skill after delete: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404, got %d", resp.StatusCode)
	}
}

func TestCreateSkillValidation(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	skillDir := t.TempDir()
	skillStorage := skill.NewStorage(skillDir)

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, skillStorage, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Missing name.
	resp, err := http.Post(srv.URL+"/api/skills", "application/json", strings.NewReader(`{"description":"d","content":"c"}`))
	if err != nil {
		t.Fatalf("create skill: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for missing name, got %d", resp.StatusCode)
	}

	// Invalid name (uppercase).
	resp, err = http.Post(srv.URL+"/api/skills", "application/json", strings.NewReader(`{"name":"INVALID","description":"d","content":"c"}`))
	if err != nil {
		t.Fatalf("create skill: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for invalid name, got %d", resp.StatusCode)
	}
}

func TestDeletePublicSkillForbidden(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	skillDir := t.TempDir()
	skillStorage := skill.NewStorage(skillDir)

	// Create a public skill manually.
	publicDir := skillDir + "/public/my-skill"
	os.MkdirAll(publicDir, 0o755)
	os.WriteFile(publicDir+"/SKILL.md", []byte("---\nname: my-skill\ndescription: A public skill\n---\n\nBody."), 0o644)

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, skillStorage, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/skills/my-skill", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete skill: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 for deleting public skill, got %d", resp.StatusCode)
	}
}

func TestUpdatePublicSkillForbidden(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	skillDir := t.TempDir()
	skillStorage := skill.NewStorage(skillDir)

	// Create a public skill manually.
	publicDir := skillDir + "/public/my-skill"
	os.MkdirAll(publicDir, 0o755)
	os.WriteFile(publicDir+"/SKILL.md", []byte("---\nname: my-skill\ndescription: A public skill\n---\n\nBody."), 0o644)

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, skillStorage, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/skills/my-skill", strings.NewReader(`{"description":"hacked"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("update skill: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("expected 403 for updating public skill, got %d", resp.StatusCode)
	}
}

func TestGetSkillNotFound(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	skillDir := t.TempDir()
	skillStorage := skill.NewStorage(skillDir)

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, skillStorage, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/skills/nonexistent")
	if err != nil {
		t.Fatalf("get skill: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404, got %d", resp.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Run Cancel tests
// ---------------------------------------------------------------------------

func TestRunRegistryRegisterAndCancel(t *testing.T) {
	reg := newRunRegistry()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	reg.Register("run-1", cancel)

	// The context should not be cancelled yet.
	if ctx.Err() != nil {
		t.Error("context should not be cancelled before Cancel()")
	}

	// Cancel should find and cancel the run.
	if !reg.Cancel("run-1") {
		t.Error("Cancel should return true for existing run")
	}

	// The context should now be cancelled.
	time.Sleep(10 * time.Millisecond)
	if ctx.Err() == nil {
		t.Error("context should be cancelled after Cancel()")
	}
}

func TestRunRegistryCancelNotFound(t *testing.T) {
	reg := newRunRegistry()

	if reg.Cancel("nonexistent") {
		t.Error("Cancel should return false for nonexistent run")
	}
}

func TestRunRegistryUnregister(t *testing.T) {
	reg := newRunRegistry()

	_, cancel := context.WithCancel(context.Background())
	defer cancel()

	reg.Register("run-1", cancel)
	reg.Unregister("run-1")

	// Cancel should not find the run after unregister.
	if reg.Cancel("run-1") {
		t.Error("Cancel should return false after Unregister")
	}
}

func TestHandleCancelRunNotFound(t *testing.T) {
	store := newMockStore()
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	cfg := config.DefaultConfig()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Cancel a non-existent run.
	body := strings.NewReader("")
	resp, err := http.Post(srv.URL+"/api/threads/thread-1/runs/run-nonexistent/cancel", "application/json", body)
	if err != nil {
		t.Fatalf("cancel run: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404, got %d", resp.StatusCode)
	}
}

func TestSetupStatusNeedsSetup(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	userStore := auth.NewUserStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/auth/setup-status")
	if err != nil {
		t.Fatalf("setup-status: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}

	var result map[string]any
	json.NewDecoder(resp.Body).Decode(&result)
	if result["needs_setup"] != true {
		t.Errorf("needs_setup = %v, want true (no admin exists)", result["needs_setup"])
	}
	if result["auth_enabled"] != true {
		t.Errorf("auth_enabled = %v, want true", result["auth_enabled"])
	}
}

func TestSetupStatusAlreadyInitialized(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	userStore := auth.NewUserStore()

	// Create an admin user before starting the server.
	userStore.Create(&auth.User{ID: "admin", Name: "Admin", Email: "admin@test.com", Role: "admin", Password: "password123"})

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/auth/setup-status")
	if err != nil {
		t.Fatalf("setup-status: %v", err)
	}
	defer resp.Body.Close()

	var result map[string]any
	json.NewDecoder(resp.Body).Decode(&result)
	if result["needs_setup"] != false {
		t.Errorf("needs_setup = %v, want false (admin exists)", result["needs_setup"])
	}
}

func TestSetupStatusAuthDisabled(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/auth/setup-status")
	if err != nil {
		t.Fatalf("setup-status: %v", err)
	}
	defer resp.Body.Close()

	var result map[string]any
	json.NewDecoder(resp.Body).Decode(&result)
	if result["needs_setup"] != false {
		t.Errorf("needs_setup = %v, want false (auth disabled)", result["needs_setup"])
	}
	if result["auth_enabled"] != false {
		t.Errorf("auth_enabled = %v, want false", result["auth_enabled"])
	}
}

func TestInitializeAdmin(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	userStore := auth.NewUserStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/api/auth/initialize", "application/json",
		strings.NewReader(`{"email":"admin@example.com","password":"securepass1","name":"Admin"}`))
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, body)
	}

	var result map[string]any
	json.NewDecoder(resp.Body).Decode(&result)
	if result["role"] != "admin" {
		t.Errorf("role = %v, want admin", result["role"])
	}
	if result["email"] != "admin@example.com" {
		t.Errorf("email = %v, want admin@example.com", result["email"])
	}
	if result["access_token"] == nil || result["access_token"] == "" {
		t.Error("expected access_token in initialize response")
	}

	// Now setup-status should return needs_setup=false.
	resp2, err := http.Get(srv.URL + "/api/auth/setup-status")
	if err != nil {
		t.Fatalf("setup-status after init: %v", err)
	}
	defer resp2.Body.Close()

	var status map[string]any
	json.NewDecoder(resp2.Body).Decode(&status)
	if status["needs_setup"] != false {
		t.Errorf("needs_setup = %v after init, want false", status["needs_setup"])
	}
}

func TestInitializeAlreadyInitialized(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	userStore := auth.NewUserStore()

	// Pre-create an admin.
	userStore.Create(&auth.User{ID: "existing", Name: "Existing", Role: "admin", Password: "password123"})

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/api/auth/initialize", "application/json",
		strings.NewReader(`{"email":"new@example.com","password":"securepass1","name":"New"}`))
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusConflict {
		t.Errorf("expected 409, got %d", resp.StatusCode)
	}
}

func TestInitializeValidation(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	userStore := auth.NewUserStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	tests := []struct {
		name     string
		body     string
		wantCode int
	}{
		{"missing email", `{"password":"securepass1"}`, http.StatusBadRequest},
		{"missing password", `{"email":"admin@example.com"}`, http.StatusBadRequest},
		{"short password", `{"email":"admin@example.com","password":"short"}`, http.StatusBadRequest},
		{"invalid json", `{not json}`, http.StatusBadRequest},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := http.Post(srv.URL+"/api/auth/initialize", "application/json",
				strings.NewReader(tc.body))
			if err != nil {
				t.Fatalf("initialize: %v", err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != tc.wantCode {
				body, _ := io.ReadAll(resp.Body)
				t.Errorf("expected %d, got %d: %s", tc.wantCode, resp.StatusCode, body)
			}
		})
	}
}

func TestInitializeNoAuth(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/api/auth/initialize", "application/json",
		strings.NewReader(`{"email":"admin@example.com","password":"securepass1"}`))
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotImplemented {
		t.Errorf("expected 501, got %d", resp.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Cookie-based auth & login/register format tests
// ---------------------------------------------------------------------------

// helperAuthGateway creates an auth-enabled gateway with a token signer and user store.
func helperAuthGateway(t *testing.T) (*Gateway, *httptest.Server) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	userStore := auth.NewUserStore()
	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	t.Cleanup(srv.Close)
	return gw, srv
}

// findCookie searches for a cookie by name in the response cookies.
func findCookie(resp *http.Response, name string) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestAuthMeWithCookie(t *testing.T) {
	_, srv := helperAuthGateway(t)
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	userStore := auth.NewUserStore()
	userStore.Create(&auth.User{ID: "carol", Name: "Carol", Email: "carol@test.com", Role: "user", Password: "secret"})

	token, _ := tokenSigner.CreateToken("carol")

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("auth me with cookie: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}

	var result map[string]any
	json.NewDecoder(resp.Body).Decode(&result)
	if result["id"] != "carol" {
		t.Errorf("id = %v, want carol", result["id"])
	}
	if result["is_admin"] != false {
		t.Errorf("is_admin = %v, want false", result["is_admin"])
	}
}

func TestAuthMeWithMaiaTokenCookie(t *testing.T) {
	_, srv := helperAuthGateway(t)
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	userStore := auth.NewUserStore()
	userStore.Create(&auth.User{ID: "dave", Name: "Dave", Email: "dave@test.com", Role: "user", Password: "secret"})

	token, _ := tokenSigner.CreateToken("dave")

	// The legacy maia_token cookie (set by OIDC callback) should also authenticate.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: "maia_token", Value: token})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("auth me with maia_token cookie: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
}

func TestAuthMeAuthorizationHeaderTakesPrecedence(t *testing.T) {
	_, srv := helperAuthGateway(t)
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	userStore := auth.NewUserStore()
	userStore.Create(&auth.User{ID: "eve", Name: "Eve", Email: "eve@test.com", Role: "admin", Password: "secret"})

	validToken, _ := tokenSigner.CreateToken("eve")

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+validToken)
	// Also set a cookie with an invalid token — Authorization header should win.
	req.AddCookie(&http.Cookie{Name: "access_token", Value: "invalid-token"})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("auth me: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
	var result map[string]any
	json.NewDecoder(resp.Body).Decode(&result)
	if result["id"] != "eve" {
		t.Errorf("id = %v, want eve (should use Authorization header)", result["id"])
	}
}

func TestLoginFormEncoded(t *testing.T) {
	_, _ = helperAuthGateway(t)

	// Register a user first.
	userStore := auth.NewUserStore()
	userStore.Create(&auth.User{ID: "frank", Name: "Frank", Email: "frank@test.com", Role: "user", Password: "mypass123"})

	// Re-create gateway with the populated user store.
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv2 := httptest.NewServer(gw.Handler())
	defer srv2.Close()

	// Login with form-encoded data (as the browser sends it).
	resp, err := http.Post(srv2.URL+"/api/auth/login",
		"application/x-www-form-urlencoded",
		strings.NewReader("username=frank&password=mypass123"))
	if err != nil {
		t.Fatalf("login form: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}

	var result map[string]any
	json.NewDecoder(resp.Body).Decode(&result)
	if result["access_token"] == nil || result["access_token"] == "" {
		t.Error("expected access_token in form-encoded login response")
	}

	// Verify access_token cookie is set.
	cookie := findCookie(resp, "access_token")
	if cookie == nil {
		t.Fatal("expected access_token cookie to be set on login")
	}
	if cookie.HttpOnly != true {
		t.Error("expected access_token cookie to be HttpOnly")
	}
}

func TestLoginJSON(t *testing.T) {
	_, _ = helperAuthGateway(t)

	userStore := auth.NewUserStore()
	userStore.Create(&auth.User{ID: "grace", Name: "Grace", Email: "grace@test.com", Role: "user", Password: "mypass123"})

	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Login with JSON body (as API callers send it).
	resp, err := http.Post(srv.URL+"/api/auth/login",
		"application/json",
		strings.NewReader(`{"user_id":"grace","password":"mypass123"}`))
	if err != nil {
		t.Fatalf("login json: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}

	var result map[string]any
	json.NewDecoder(resp.Body).Decode(&result)
	if result["access_token"] == nil || result["access_token"] == "" {
		t.Error("expected access_token in JSON login response")
	}

	cookie := findCookie(resp, "access_token")
	if cookie == nil {
		t.Fatal("expected access_token cookie to be set on JSON login")
	}
}

func TestRegisterSetsCookie(t *testing.T) {
	_, _ = helperAuthGateway(t)

	userStore := auth.NewUserStore()

	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/api/auth/register", "application/json",
		strings.NewReader(`{"email":"heidi@test.com","password":"pass123456"}`))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, body)
	}

	// Verify access_token cookie is set.
	cookie := findCookie(resp, "access_token")
	if cookie == nil {
		t.Fatal("expected access_token cookie to be set on register")
	}
}

func TestRegisterUsesEmailAsUserID(t *testing.T) {
	_, _ = helperAuthGateway(t)

	userStore := auth.NewUserStore()

	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Register with {email, password} but no user_id — email should be used as user_id.
	resp, err := http.Post(srv.URL+"/api/auth/register", "application/json",
		strings.NewReader(`{"email":"ivan@test.com","password":"pass123456"}`))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, body)
	}

	var result map[string]any
	json.NewDecoder(resp.Body).Decode(&result)
	if result["user_id"] != "ivan@test.com" {
		t.Errorf("user_id = %v, want ivan@test.com (should fall back to email)", result["user_id"])
	}
}

func TestInitializeSetsCookie(t *testing.T) {
	_, _ = helperAuthGateway(t)

	userStore := auth.NewUserStore()

	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/api/auth/initialize", "application/json",
		strings.NewReader(`{"email":"admin@test.com","password":"securepass1"}`))
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, body)
	}

	// Verify access_token cookie is set.
	cookie := findCookie(resp, "access_token")
	if cookie == nil {
		t.Fatal("expected access_token cookie to be set on initialize")
	}
	if cookie.HttpOnly != true {
		t.Error("expected access_token cookie to be HttpOnly")
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Error("expected access_token cookie SameSite=Lax")
	}
}

func TestLogoutClearsAccessCookie(t *testing.T) {
	_, _ = helperAuthGateway(t)

	userStore := auth.NewUserStore()
	userStore.Create(&auth.User{ID: "judy", Name: "Judy", Email: "judy@test.com", Role: "user", Password: "secret"})

	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	token, _ := tokenSigner.CreateToken("judy")

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/auth/logout", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: "test-csrf"})
	req.Header.Set("X-CSRF-Token", "test-csrf")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("logout: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}

	// Both access_token and maia_token cookies should be cleared (MaxAge=-1).
	accessToken := findCookie(resp, "access_token")
	if accessToken == nil {
		t.Fatal("expected access_token Set-Cookie in logout response")
	}
	if accessToken.MaxAge != -1 {
		t.Errorf("access_token MaxAge = %d, want -1 (delete)", accessToken.MaxAge)
	}

	maiaToken := findCookie(resp, "maia_token")
	if maiaToken == nil {
		t.Fatal("expected maia_token Set-Cookie in logout response")
	}
	if maiaToken.MaxAge != -1 {
		t.Errorf("maia_token MaxAge = %d, want -1 (delete)", maiaToken.MaxAge)
	}
}

func TestChangePasswordCurrentPasswordAlias(t *testing.T) {
	_, _ = helperAuthGateway(t)

	userStore := auth.NewUserStore()
	userStore.Create(&auth.User{ID: "karl", Name: "Karl", Email: "karl@test.com", Role: "user", Password: "oldpass123"})

	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	token, _ := tokenSigner.CreateToken("karl")

	// Use current_password (frontend alias) instead of old_password.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/auth/change-password",
		strings.NewReader(`{"current_password":"oldpass123","new_password":"newpass456"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: "test-csrf"})
	req.Header.Set("X-CSRF-Token", "test-csrf")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("change password: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
}

func TestChangePasswordOldPasswordAlsoWorks(t *testing.T) {
	_, _ = helperAuthGateway(t)

	userStore := auth.NewUserStore()
	userStore.Create(&auth.User{ID: "leo", Name: "Leo", Email: "leo@test.com", Role: "user", Password: "oldpass123"})

	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	token, _ := tokenSigner.CreateToken("leo")

	// Use old_password (original field name).
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/auth/change-password",
		strings.NewReader(`{"old_password":"oldpass123","new_password":"newpass456"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: "test-csrf"})
	req.Header.Set("X-CSRF-Token", "test-csrf")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("change password: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}
}

func TestChangePasswordWithNewEmail(t *testing.T) {
	_, _ = helperAuthGateway(t)

	userStore := auth.NewUserStore()
	userStore.Create(&auth.User{ID: "mallory", Name: "Mallory", Email: "mallory@old.com", Role: "user", Password: "oldpass123"})

	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	token, _ := tokenSigner.CreateToken("mallory")

	// Change password and update email in one request.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/auth/change-password",
		strings.NewReader(`{"current_password":"oldpass123","new_password":"newpass456","new_email":"mallory@new.com"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: "test-csrf"})
	req.Header.Set("X-CSRF-Token", "test-csrf")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("change password: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}

	// Verify email was updated.
	user, ok := userStore.Get("mallory")
	if !ok {
		t.Fatal("user mallory not found")
	}
	if user.Email != "mallory@new.com" {
		t.Errorf("email = %q, want mallory@new.com", user.Email)
	}
}

func TestCookieAuthFlow(t *testing.T) {
	// End-to-end test: initialize → cookie → /auth/me → login → cookie → /auth/me
	_, _ = helperAuthGateway(t)

	userStore := auth.NewUserStore()

	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Step 1: Initialize admin.
	resp, err := http.Post(srv.URL+"/api/auth/initialize", "application/json",
		strings.NewReader(`{"email":"admin@test.com","password":"adminpass1"}`))
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("initialize: expected 201, got %d: %s", resp.StatusCode, body)
	}

	// Step 2: Extract access_token cookie from initialize response.
	initCookie := findCookie(resp, "access_token")
	if initCookie == nil {
		t.Fatal("initialize: expected access_token cookie")
	}

	// Step 3: Use the cookie to call /auth/me.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: initCookie.Value})
	meResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("auth/me: %v", err)
	}
	defer meResp.Body.Close()
	if meResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(meResp.Body)
		t.Fatalf("auth/me: expected 200, got %d: %s", meResp.StatusCode, body)
	}
	var meResult map[string]any
	json.NewDecoder(meResp.Body).Decode(&meResult)
	if meResult["id"] != "admin@test.com" {
		t.Errorf("id = %v, want admin@test.com", meResult["id"])
	}
	if meResult["is_admin"] != true {
		t.Errorf("is_admin = %v, want true", meResult["is_admin"])
	}

	// Step 4: Login with form data.
	loginResp, err := http.Post(srv.URL+"/api/auth/login",
		"application/x-www-form-urlencoded",
		strings.NewReader("username=admin@test.com&password=adminpass1"))
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	defer loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(loginResp.Body)
		t.Fatalf("login: expected 200, got %d: %s", loginResp.StatusCode, body)
	}

	loginCookie := findCookie(loginResp, "access_token")
	if loginCookie == nil {
		t.Fatal("login: expected access_token cookie")
	}

	// Step 5: Use login cookie to call /auth/me.
	req2, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/auth/me", nil)
	req2.AddCookie(&http.Cookie{Name: "access_token", Value: loginCookie.Value})
	meResp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("auth/me after login: %v", err)
	}
	defer meResp2.Body.Close()
	if meResp2.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(meResp2.Body)
		t.Fatalf("auth/me after login: expected 200, got %d: %s", meResp2.StatusCode, body)
	}
}

// ---------------------------------------------------------------------------
// Channel connection tests
// ---------------------------------------------------------------------------

func TestChannelConnectionsNoStore(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	userStore := auth.NewUserStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Login to get a token.
	userStore.Create(&auth.User{ID: "user-1", Name: "Test", Role: "user", Password: "pass12345"})
	resp, err := http.Post(srv.URL+"/api/auth/login", "application/json",
		strings.NewReader(`{"user_id":"user-1","password":"pass12345"}`))
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	var loginResult map[string]any
	json.NewDecoder(resp.Body).Decode(&loginResult)
	resp.Body.Close()
	token := loginResult["access_token"].(string)

	// Without channel stores, should return empty connections list (not 503).
	// Persistent channels like WhatsApp work without a connection store.
	req, _ := http.NewRequest("GET", srv.URL+"/api/channels/connections", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list connections: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
	var result map[string]any
	json.NewDecoder(resp.Body).Decode(&result)
	conns, ok := result["connections"].([]any)
	if !ok || len(conns) != 0 {
		t.Errorf("expected empty connections array, got %v", result["connections"])
	}
}

func TestChannelConnectionsWithStore(t *testing.T) {
	// Create an in-memory SQLite DB with the channel tables.
	db, err := sql.Open("sqlite", "file::memory:?cache=shared")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()

	// Run channel table migrations.
	migrations := []string{
		`CREATE TABLE IF NOT EXISTS channel_mappings (
			mapping_id  INTEGER PRIMARY KEY AUTOINCREMENT,
			channel     TEXT NOT NULL,
			chat_id     TEXT NOT NULL,
			topic_id    TEXT NOT NULL DEFAULT '',
			thread_id   TEXT NOT NULL,
			user_id     TEXT NOT NULL DEFAULT '',
			created_at  DATETIME NOT NULL DEFAULT (datetime('now')),
			updated_at  DATETIME NOT NULL DEFAULT (datetime('now')),
			UNIQUE(channel, chat_id, topic_id)
		)`,
		`CREATE TABLE IF NOT EXISTS channel_connections (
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
		)`,
		`CREATE TABLE IF NOT EXISTS channel_oauth_states (
			state          TEXT PRIMARY KEY,
			owner_user_id  TEXT NOT NULL,
			provider       TEXT NOT NULL,
			expires_at     DATETIME NOT NULL,
			created_at     DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
	}
	for _, m := range migrations {
		if _, err := db.Exec(m); err != nil {
			t.Fatalf("migration: %v", err)
		}
	}

	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = true
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()
	tokenSigner := auth.NewTokenSigner("test-secret", time.Hour)
	userStore := auth.NewUserStore()
	userStore.Create(&auth.User{ID: "user-1", Name: "Test", Role: "user", Password: "pass12345"})

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, tokenSigner, userStore, nil, nil)

	// Wire channel stores using the in-memory DB.
	gw.SetChannelStores(
		newDBMappingStore(db),
		newDBConnectionStore(db),
		newDBOAuthStateStore(db),
	)

	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Login.
	resp, err := http.Post(srv.URL+"/api/auth/login", "application/json",
		strings.NewReader(`{"user_id":"user-1","password":"pass12345"}`))
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	var loginResult map[string]any
	json.NewDecoder(resp.Body).Decode(&loginResult)
	resp.Body.Close()
	token := loginResult["access_token"].(string)

	// List connections (should be empty).
	req, _ := http.NewRequest("GET", srv.URL+"/api/channels/connections", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list connections: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, body)
	}

	var result map[string]any
	json.NewDecoder(resp.Body).Decode(&result)
	conns, _ := result["connections"].([]any)
	if len(conns) != 0 {
		t.Errorf("expected 0 connections, got %d", len(conns))
	}

	// List mappings (should be empty).
	req, _ = http.NewRequest("GET", srv.URL+"/api/channels/mappings", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list mappings: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}

	// Get CSRF token from a GET request.
	csrfResp, err := http.Get(srv.URL + "/api/health")
	if err != nil {
		t.Fatalf("get health for csrf: %v", err)
	}
	csrfResp.Body.Close()
	var csrfToken string
	for _, c := range csrfResp.Cookies() {
		if c.Name == "csrf_token" {
			csrfToken = c.Value
			break
		}
	}

	// Connect without the provider registered should return 404.
	req, _ = http.NewRequest("POST", srv.URL+"/api/channels/slack/connect", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-CSRF-Token", csrfToken)
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: csrfToken})
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404 (unregistered provider), got %d", resp.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Channel → Agent execution tests
// ---------------------------------------------------------------------------

// mockChannel implements channel.Channel for testing.
type mockChannel struct {
	name        string
	sentMsgs    []string // texts sent via SendMessage
	editedMsgs  []editCall
	editErr     error // if set, EditMessage returns this error
}

type editCall struct {
	channelID string
	messageID string
	text      string
}

func (mc *mockChannel) Name() string { return mc.name }

func (mc *mockChannel) HandleWebhook(_ context.Context, body []byte) (*channel.Message, error) {
	// Not used in channel message tests — we call handleChannelMessage directly.
	return nil, nil
}

func (mc *mockChannel) SendMessage(_ context.Context, channelID, text string) error {
	mc.sentMsgs = append(mc.sentMsgs, text)
	return nil
}

func (mc *mockChannel) EditMessage(_ context.Context, channelID, messageID, text string) error {
	if mc.editErr != nil {
		return mc.editErr
	}
	mc.editedMsgs = append(mc.editedMsgs, editCall{channelID, messageID, text})
	return nil
}

func TestHandleChannelMessageCreatesThread(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider(fake.SimpleResponse("Hello from agent!"))
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)

	mc := &mockChannel{name: "testchan"}
	msg := &channel.Message{
		ChannelType: "testchan",
		ChannelID:   "chat-1",
		UserID:      "user-1",
		UserName:    "Alice",
		Text:        "Hi there",
	}

	gw.handleChannelMessage(context.Background(), mc, "testchan", msg)

	// Agent should have responded via SendMessage.
	if len(mc.sentMsgs) != 1 {
		t.Fatalf("expected 1 sent message, got %d", len(mc.sentMsgs))
	}
	if mc.sentMsgs[0] != "Hello from agent!" {
		t.Errorf("response = %q, want %q", mc.sentMsgs[0], "Hello from agent!")
	}

	// Thread should have been created.
	if store.nextID != 1 {
		t.Errorf("expected 1 thread created, got %d", store.nextID)
	}

	// Run should be recorded and successful.
	var run *RunMeta
	for _, r := range store.runs {
		run = r
		break
	}
	if run == nil {
		t.Fatal("expected a run to be recorded")
	}
	if run.Status != "success" {
		t.Errorf("run status = %q, want success", run.Status)
	}
}

func TestHandleChannelMessageReusesThread(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider(
		fake.SimpleResponse("First response"),
		fake.SimpleResponse("Second response"),
	)
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)

	mc := &mockChannel{name: "testchan"}

	// First message — creates a new thread.
	msg1 := &channel.Message{
		ChannelType: "testchan",
		ChannelID:   "chat-1",
		UserID:      "user-1",
		Text:        "Hello",
	}
	gw.handleChannelMessage(context.Background(), mc, "testchan", msg1)

	// Second message — uses the same thread.
	msg2 := &channel.Message{
		ChannelType: "testchan",
		ChannelID:   "chat-1",
		UserID:      "user-1",
		Text:        "Follow up",
		ThreadID:    "thread-0", // Set by the webhook handler from mapping store
	}
	gw.handleChannelMessage(context.Background(), mc, "testchan", msg2)

	if len(mc.sentMsgs) != 2 {
		t.Fatalf("expected 2 sent messages, got %d", len(mc.sentMsgs))
	}
	if mc.sentMsgs[0] != "First response" {
		t.Errorf("first response = %q, want %q", mc.sentMsgs[0], "First response")
	}
	if mc.sentMsgs[1] != "Second response" {
		t.Errorf("second response = %q, want %q", mc.sentMsgs[1], "Second response")
	}

	// Both messages should have been added to the same thread.
	thread := store.threads["thread-0"]
	if thread == nil {
		t.Fatal("thread-0 should exist")
	}
	// After 2 messages the thread should have 4 messages total (2 user + 2 assistant).
	if len(thread.state.Messages) != 4 {
		t.Errorf("expected 4 messages in thread, got %d", len(thread.state.Messages))
	}
}

func TestHandleChannelMessageAgentError(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	// Provider with no responses configured — will return ErrExhausted.
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)

	mc := &mockChannel{name: "testchan"}
	msg := &channel.Message{
		ChannelType: "testchan",
		ChannelID:   "chat-1",
		Text:        "This will fail",
	}

	gw.handleChannelMessage(context.Background(), mc, "testchan", msg)

	// Should send an error message.
	if len(mc.sentMsgs) != 1 {
		t.Fatalf("expected 1 sent message, got %d", len(mc.sentMsgs))
	}
	if !strings.Contains(mc.sentMsgs[0], "wrong") && !strings.Contains(mc.sentMsgs[0], "Sorry") {
		t.Errorf("error response = %q, want something apologetic", mc.sentMsgs[0])
	}

	// Run should be recorded as error.
	var run *RunMeta
	for _, r := range store.runs {
		run = r
		break
	}
	if run == nil {
		t.Fatal("expected a run to be recorded")
	}
	if run.Status != "error" {
		t.Errorf("run status = %q, want error", run.Status)
	}
}

func TestHandleChannelMessageEditInPlace(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider(fake.SimpleResponse("Edited response"))
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)

	mc := &mockChannel{name: "testchan"}
	msg := &channel.Message{
		ChannelType: "testchan",
		ChannelID:   "chat-1",
		Text:        "Hello",
		MessageID:   "msg-123", // Has a message ID — should try EditMessage first
	}

	gw.handleChannelMessage(context.Background(), mc, "testchan", msg)

	// Should edit the existing message, not send a new one.
	if len(mc.editedMsgs) != 1 {
		t.Fatalf("expected 1 edited message, got %d", len(mc.editedMsgs))
	}
	if mc.editedMsgs[0].messageID != "msg-123" {
		t.Errorf("edit messageID = %q, want %q", mc.editedMsgs[0].messageID, "msg-123")
	}
	if mc.editedMsgs[0].text != "Edited response" {
		t.Errorf("edit text = %q, want %q", mc.editedMsgs[0].text, "Edited response")
	}

	// Should NOT have called SendMessage since edit succeeded.
	if len(mc.sentMsgs) != 0 {
		t.Errorf("expected 0 sent messages (edit succeeded), got %d", len(mc.sentMsgs))
	}
}

func TestHandleChannelMessageEditFallsBackToSend(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider(fake.SimpleResponse("Fallback response"))
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)

	mc := &mockChannel{
		name:     "testchan",
		editErr:  channel.EditNotSupported, // Simulate channel that can't edit
	}
	msg := &channel.Message{
		ChannelType: "testchan",
		ChannelID:   "chat-1",
		Text:        "Hello",
		MessageID:   "msg-123",
	}

	gw.handleChannelMessage(context.Background(), mc, "testchan", msg)

	// EditMessage was attempted but failed, so should fall back to SendMessage.
	if len(mc.sentMsgs) != 1 {
		t.Fatalf("expected 1 sent message (fallback), got %d", len(mc.sentMsgs))
	}
	if mc.sentMsgs[0] != "Fallback response" {
		t.Errorf("response = %q, want %q", mc.sentMsgs[0], "Fallback response")
	}
}

func TestHandleChannelMessageSavesMapping(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider(fake.SimpleResponse("Hi!"))
	tools := tool.NewRegistry()
	store := newMockStore()

	gw := New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)

	// Set up a mapping store to verify it's called.
	db, err := sql.Open("sqlite", "file::memory:?cache=shared")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	db.Exec(`CREATE TABLE IF NOT EXISTS channel_mappings (
		mapping_id  INTEGER PRIMARY KEY AUTOINCREMENT,
		channel     TEXT NOT NULL,
		chat_id     TEXT NOT NULL,
		topic_id    TEXT NOT NULL DEFAULT '',
		thread_id   TEXT NOT NULL,
		user_id     TEXT NOT NULL DEFAULT '',
		created_at  DATETIME NOT NULL DEFAULT (datetime('now')),
		updated_at  DATETIME NOT NULL DEFAULT (datetime('now')),
		UNIQUE(channel, chat_id, topic_id)
	)`)
	gw.SetChannelStores(newDBMappingStore(db), nil, nil)

	mc := &mockChannel{name: "testchan"}
	msg := &channel.Message{
		ChannelType: "testchan",
		ChannelID:   "chat-42",
		UserID:      "user-1",
		Text:        "Hello",
	}

	gw.handleChannelMessage(context.Background(), mc, "testchan", msg)

	// Verify the mapping was saved.
	var threadID string
	err = db.QueryRow("SELECT thread_id FROM channel_mappings WHERE channel = ? AND chat_id = ?", "testchan", "chat-42").Scan(&threadID)
	if err != nil {
		t.Fatalf("mapping not found: %v", err)
	}
	if threadID == "" {
		t.Error("expected non-empty thread_id in mapping")
	}
}

func TestLastAssistantText(t *testing.T) {
	cfg := config.DefaultConfig()
	gw := New(cfg, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	// Empty state.
	s := state.State{}
	if text := gw.lastAssistantText(s); text != "" {
		t.Errorf("expected empty, got %q", text)
	}

	// State with only user message.
	s = state.State{
		Messages: []message.Message{message.NewUserMessage("hi")},
	}
	if text := gw.lastAssistantText(s); text != "" {
		t.Errorf("expected empty, got %q", text)
	}

	// State with user + assistant.
	s = state.State{
		Messages: []message.Message{
			message.NewUserMessage("hi"),
			message.NewAssistantTextMessage("hello!"),
		},
	}
	if text := gw.lastAssistantText(s); text != "hello!" {
		t.Errorf("expected %q, got %q", "hello!", text)
	}

	// State with multiple assistant messages — returns last.
	s = state.State{
		Messages: []message.Message{
			message.NewAssistantTextMessage("first"),
			message.NewUserMessage("ok"),
			message.NewAssistantTextMessage("second"),
		},
	}
	if text := gw.lastAssistantText(s); text != "second" {
		t.Errorf("expected %q, got %q", "second", text)
	}
}
