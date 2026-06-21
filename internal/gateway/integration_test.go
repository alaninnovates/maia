// Package gateway_test contains end-to-end integration tests that exercise
// the full gateway stack: HTTP server → agent → fake provider → SSE stream.
//
// This file uses the external test package (gateway_test) to avoid an import
// cycle: the sqlite package imports gateway, so gateway's internal tests
// cannot import sqlite.
package gateway_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alaninnovates/maia/internal/config"
	"github.com/alaninnovates/maia/internal/gateway"
	"github.com/alaninnovates/maia/internal/memory"
	"github.com/alaninnovates/maia/internal/model/fake"
	"github.com/alaninnovates/maia/internal/store/sqlite"
	"github.com/alaninnovates/maia/internal/tool"
)

// ---------------------------------------------------------------------------
// Integration test: full SSE lifecycle
// ---------------------------------------------------------------------------

// TestIntegrationStreamRun exercises the complete streaming run lifecycle:
//  1. Create a thread
//  2. Start a streaming run with a user message
//  3. Verify SSE events: metadata, messages/partial, messages/complete, values, end
//  4. Verify the thread state is persisted
//  5. Verify a checkpoint was saved
//  6. Verify a run record exists
func TestIntegrationStreamRun(t *testing.T) {
	dbDir := t.TempDir()
	store, err := sqlite.New(dbDir + "/test.db")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer store.Close()

	provider := fake.NewProvider(
		fake.SimpleResponse("Hello! I can help you with that."),
	)

	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	cfg.Agent.MaxIterations = 5

	tools := tool.NewRegistry()

	gw := gateway.New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Step 1: Create a thread.
	thread := createThread(t, srv)

	// Step 2: Start a streaming run.
	events := streamRun(t, srv, thread.ID, "What can you help me with?")

	// Step 3: Verify SSE events.
	var (
		gotMetadata bool
		gotPartial  bool
		gotComplete bool
		gotValues   bool
		gotEnd      bool
	)

	for _, evt := range events {
		switch evt.Type {
		case "metadata":
			gotMetadata = true
			if evt.Data["run_id"] == nil || evt.Data["thread_id"] == nil {
				t.Errorf("metadata event missing run_id or thread_id: %v", evt.Data)
			}
		case "messages/partial":
			gotPartial = true
		case "messages/complete":
			gotComplete = true
		case "values":
			gotValues = true
		case "end":
			gotEnd = true
		}
	}

	if !gotMetadata {
		t.Error("expected 'metadata' SSE event")
	}
	if !gotPartial {
		t.Error("expected 'messages/partial' SSE event")
	}
	if !gotComplete {
		t.Error("expected 'messages/complete' SSE event")
	}
	if !gotValues {
		t.Error("expected 'values' SSE event")
	}
	if !gotEnd {
		t.Error("expected 'end' SSE event")
	}

	// Step 4: Verify thread state is persisted.
	_, threadState, err := store.GetThread(context.Background(), thread.ID)
	if err != nil {
		t.Fatalf("get thread after stream: %v", err)
	}
	if len(threadState.Messages) == 0 {
		t.Fatal("thread should have messages after run")
	}
	hasUser := false
	hasAssistant := false
	for _, m := range threadState.Messages {
		if string(m.Role) == "user" {
			hasUser = true
		}
		if string(m.Role) == "assistant" {
			hasAssistant = true
		}
	}
	if !hasUser {
		t.Error("expected user message in thread state")
	}
	if !hasAssistant {
		t.Error("expected assistant message in thread state")
	}

	// Step 5: Verify checkpoint was saved.
	checkpoints, err := store.ListCheckpoints(context.Background(), thread.ID, 10)
	if err != nil {
		t.Fatalf("list checkpoints: %v", err)
	}
	if len(checkpoints) == 0 {
		t.Error("expected at least one checkpoint after run")
	}

	// Step 6: Verify run record exists.
	runs, err := store.ListRuns(context.Background(), thread.ID)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) == 0 {
		t.Error("expected at least one run record")
	}
	if runs[0].Status != "success" {
		t.Errorf("run status = %q, want 'success'", runs[0].Status)
	}
}

// TestIntegrationWaitRun exercises the synchronous (wait) run path.
func TestIntegrationWaitRun(t *testing.T) {
	dbDir := t.TempDir()
	store, err := sqlite.New(dbDir + "/test.db")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer store.Close()

	provider := fake.NewProvider(
		fake.SimpleResponse("The answer is 42."),
	)

	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	cfg.Agent.MaxIterations = 5

	tools := tool.NewRegistry()
	gw := gateway.New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	thread := createThread(t, srv)

	// Run synchronously.
	body := `{"input":{"messages":[{"type":"human","content":"What is the answer?"}]}}`
	resp, err := http.Post(srv.URL+"/api/threads/"+thread.ID+"/runs/wait", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("wait run: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, respBody)
	}

	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	msgs, ok := result["messages"].([]any)
	if !ok || len(msgs) == 0 {
		t.Fatal("expected messages in wait response")
	}

	// Verify checkpoint after wait run.
	checkpoints, _ := store.ListCheckpoints(context.Background(), thread.ID, 10)
	if len(checkpoints) == 0 {
		t.Error("expected checkpoint after wait run")
	}
}

// TestIntegrationThreadCRUD exercises the full thread lifecycle.
func TestIntegrationThreadCRUD(t *testing.T) {
	dbDir := t.TempDir()
	store, err := sqlite.New(dbDir + "/test.db")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer store.Close()

	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	gw := gateway.New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Create.
	thread := createThread(t, srv)

	// Get.
	resp, err := http.Get(srv.URL + "/api/threads/" + thread.ID)
	if err != nil {
		t.Fatalf("get thread: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	// Update (rename).
	renameBody := `{"metadata":{"title":"My Thread"}}`
	req, _ := http.NewRequest(http.MethodPatch, srv.URL+"/api/threads/"+thread.ID, strings.NewReader(renameBody))
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{}
	patchResp, err := client.Do(req)
	if err != nil {
		t.Fatalf("patch thread: %v", err)
	}
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on PATCH, got %d", patchResp.StatusCode)
	}

	// Search.
	searchResp, err := http.Get(srv.URL + "/api/threads/search")
	if err != nil {
		t.Fatalf("search threads: %v", err)
	}
	defer searchResp.Body.Close()
	var searchResult []map[string]any
	json.NewDecoder(searchResp.Body).Decode(&searchResult)
	if len(searchResult) == 0 {
		t.Error("expected at least one thread in search results")
	}

	// Delete.
	delReq, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/threads/"+thread.ID, nil)
	delResp, err := client.Do(delReq)
	if err != nil {
		t.Fatalf("delete thread: %v", err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK && delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 200/204 on DELETE, got %d", delResp.StatusCode)
	}

	// Verify deleted.
	getResp, _ := http.Get(srv.URL + "/api/threads/" + thread.ID)
	if getResp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404 after delete, got %d", getResp.StatusCode)
	}
	getResp.Body.Close()
}

// TestIntegrationMemoryEndpoints exercises the memory CRUD API.
func TestIntegrationMemoryEndpoints(t *testing.T) {
	dbDir := t.TempDir()
	store, err := sqlite.New(dbDir + "/test.db")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer store.Close()

	memStorage := memory.NewStorage(dbDir + "/memory")

	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	provider := fake.NewProvider()
	tools := tool.NewRegistry()
	gw := gateway.New(cfg, provider, tools, nil, store, memStorage, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// Create a fact.
	createBody := `{"content":"User prefers dark mode","category":"preference","confidence":0.9}`
	resp, err := http.Post(srv.URL+"/api/memory/facts", "application/json", strings.NewReader(createBody))
	if err != nil {
		t.Fatalf("create fact: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 2xx, got %d: %s", resp.StatusCode, respBody)
	}

	// List facts.
	listResp, err := http.Get(srv.URL + "/api/memory")
	if err != nil {
		t.Fatalf("list memory: %v", err)
	}
	defer listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", listResp.StatusCode)
	}
}

// TestIntegrationCheckpoints verifies checkpoint creation and history retrieval.
func TestIntegrationCheckpoints(t *testing.T) {
	dbDir := t.TempDir()
	store, err := sqlite.New(dbDir + "/test.db")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer store.Close()

	provider := fake.NewProvider(
		fake.SimpleResponse("First response"),
		fake.SimpleResponse("Second response"),
	)

	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	cfg.Agent.MaxIterations = 5

	tools := tool.NewRegistry()
	gw := gateway.New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	thread := createThread(t, srv)

	// First run.
	_ = streamRun(t, srv, thread.ID, "First question")

	// Second run.
	provider.Reset()
	_ = streamRun(t, srv, thread.ID, "Second question")

	// Get history — should have 2 checkpoints.
	histResp, err := http.Get(srv.URL + "/api/threads/" + thread.ID + "/history?limit=10")
	if err != nil {
		t.Fatalf("get history: %v", err)
	}
	defer histResp.Body.Close()
	if histResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", histResp.StatusCode)
	}

	var history []map[string]any
	json.NewDecoder(histResp.Body).Decode(&history)
	if len(history) < 2 {
		t.Errorf("expected at least 2 history entries, got %d", len(history))
	}
}

// TestIntegrationModelsEndpoint verifies the models listing endpoint.
func TestIntegrationModelsEndpoint(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Auth.Enabled = false
	cfg.Model.Name = "test-model"
	provider := fake.NewProvider()
	tools := tool.NewRegistry()

	dbDir := t.TempDir()
	store, err := sqlite.New(dbDir + "/test.db")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer store.Close()

	gw := gateway.New(cfg, provider, tools, nil, store, nil, nil, nil, nil, nil, nil, nil, nil)
	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/models")
	if err != nil {
		t.Fatalf("get models: %v", err)
	}
	defer resp.Body.Close()

	var result struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	json.NewDecoder(resp.Body).Decode(&result)
	if len(result.Models) != 1 || result.Models[0].Name != "test-model" {
		t.Errorf("models = %v, want [{name:test-model}]", result.Models)
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// sseEvent represents a parsed SSE event.
type sseEvent struct {
	Type string
	Data map[string]any
}

// threadInfo holds the thread ID from the create-thread API response.
type threadInfo struct {
	ID string `json:"thread_id"`
}

// createThread creates a thread via the API and returns its metadata.
func createThread(t *testing.T, srv *httptest.Server) threadInfo {
	t.Helper()
	resp, err := http.Post(srv.URL+"/api/threads", "application/json", nil)
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201, got %d: %s", resp.StatusCode, body)
	}
	var info threadInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatalf("decode thread: %v", err)
	}
	return info
}

// streamRun starts a streaming run and returns the parsed SSE events.
func streamRun(t *testing.T, srv *httptest.Server, threadID, userMessage string) []sseEvent {
	t.Helper()
	body := fmt.Sprintf(`{"input":{"messages":[{"type":"human","content":%q}]}}`, userMessage)
	resp, err := http.Post(srv.URL+"/api/threads/"+threadID+"/runs/stream", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("stream run: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200 for stream, got %d: %s", resp.StatusCode, respBody)
	}

	return parseSSEEvents(resp.Body)
}

// parseSSEEvents reads an SSE stream and returns parsed events.
func parseSSEEvents(r io.Reader) []sseEvent {
	var events []sseEvent
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var currentEvent string
	for scanner.Scan() {
		line := scanner.Text()

		if strings.HasPrefix(line, "event: ") {
			currentEvent = strings.TrimPrefix(line, "event: ")
			continue
		}

		if strings.HasPrefix(line, "data: ") && currentEvent != "" {
			data := strings.TrimPrefix(line, "data: ")
			var parsed map[string]any
			if err := json.Unmarshal([]byte(data), &parsed); err != nil {
				parsed = map[string]any{"raw": data}
			}
			events = append(events, sseEvent{Type: currentEvent, Data: parsed})
			currentEvent = ""
		}
	}

	return events
}
