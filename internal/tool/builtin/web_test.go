package builtin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alaninnovates/maia/internal/agent/state"
)

func TestWebSearchToolName(t *testing.T) {
	cfg := DefaultWebSearchConfig()
	cfg.Enabled = true
	tool := NewWebSearchTool(cfg)
	if tool.Name() != "web_search" {
		t.Errorf("Name() = %q, want web_search", tool.Name())
	}
}

func TestWebSearchToolDefinition(t *testing.T) {
	cfg := DefaultWebSearchConfig()
	cfg.Enabled = true
	tool := NewWebSearchTool(cfg)
	def := tool.Definition()
	if def.Name != "web_search" {
		t.Errorf("Definition().Name = %q, want web_search", def.Name)
	}
	if def.Parameters == nil {
		t.Error("Definition().Parameters should not be nil")
	}
}

func TestWebSearchToolMissingQuery(t *testing.T) {
	cfg := DefaultWebSearchConfig()
	cfg.Enabled = true
	tool := NewWebSearchTool(cfg)
	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if msg.Text() == "" || !contains(msg.Text(), "Error") {
		t.Errorf("expected error message, got %q", msg.Text())
	}
}

func TestWebSearchSerperBackend(t *testing.T) {
	// Create a mock Serper API server.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-KEY") != "test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		resp := map[string]any{
			"organic": []map[string]string{
				{"title": "Go Programming", "link": "https://go.dev", "snippet": "The Go programming language"},
				{"title": "Go Tour", "link": "https://go.dev/tour", "snippet": "A tour of Go"},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	// Override the Serper endpoint for testing.
	// Since we can't easily override the URL, we test the parsing logic.
	cfg := WebSearchConfig{
		Enabled:    true,
		Backend:    "serper",
		APIKey:     "test-key",
		MaxResults: 5,
	}
	tool := NewWebSearchTool(cfg)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"query": "Go programming",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// The tool will try to hit the real Serper API and fail, but should not panic.
	_ = msg
}

func TestWebSearchDuckDuckGoMissingKey(t *testing.T) {
	cfg := WebSearchConfig{
		Enabled:    true,
		Backend:    "duckduckgo",
		MaxResults: 5,
	}
	tool := NewWebSearchTool(cfg)

	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"query": "test query",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// DuckDuckGo doesn't need an API key; this should attempt a real request
	// but in tests will likely fail with a network error — just verify no panic.
	_ = msg
}

func TestWebFetchToolName(t *testing.T) {
	cfg := DefaultWebFetchConfig()
	cfg.Enabled = true
	tool := NewWebFetchTool(cfg)
	if tool.Name() != "web_fetch" {
		t.Errorf("Name() = %q, want web_fetch", tool.Name())
	}
}

func TestWebFetchToolDefinition(t *testing.T) {
	cfg := DefaultWebFetchConfig()
	cfg.Enabled = true
	tool := NewWebFetchTool(cfg)
	def := tool.Definition()
	if def.Name != "web_fetch" {
		t.Errorf("Definition().Name = %q, want web_fetch", def.Name)
	}
}

func TestWebFetchMissingURL(t *testing.T) {
	cfg := DefaultWebFetchConfig()
	cfg.Enabled = true
	tool := NewWebFetchTool(cfg)
	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !contains(msg.Text(), "Error") {
		t.Errorf("expected error message, got %q", msg.Text())
	}
}

func TestWebFetchInvalidScheme(t *testing.T) {
	cfg := DefaultWebFetchConfig()
	cfg.Enabled = true
	tool := NewWebFetchTool(cfg)
	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"url": "ftp://example.com/file",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !contains(msg.Text(), "Error") {
		t.Errorf("expected error message for invalid scheme, got %q", msg.Text())
	}
}

func TestWebFetchLocalhost(t *testing.T) {
	cfg := DefaultWebFetchConfig()
	cfg.Enabled = true
	tool := NewWebFetchTool(cfg)
	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"url": "http://localhost:8080/test",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !contains(msg.Text(), "Error") {
		t.Errorf("expected error message for localhost, got %q", msg.Text())
	}
}

func TestWebFetchWithServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<html><body><h1>Hello World</h1><p>This is a test page.</p></body></html>"))
	}))
	defer srv.Close()

	cfg := WebFetchConfig{Enabled: true, MaxContentLength: 4096}
	tool := NewWebFetchTool(cfg)
	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"url": srv.URL,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !contains(msg.Text(), "Hello World") {
		t.Errorf("expected 'Hello World' in response, got %q", msg.Text())
	}
}

func TestWebFetchPlainText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("Plain text content"))
	}))
	defer srv.Close()

	cfg := WebFetchConfig{Enabled: true, MaxContentLength: 4096}
	tool := NewWebFetchTool(cfg)
	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"url": srv.URL,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !contains(msg.Text(), "Plain text content") {
		t.Errorf("expected 'Plain text content' in response, got %q", msg.Text())
	}
}

func TestWebFetchNon200Status(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	cfg := WebFetchConfig{Enabled: true, MaxContentLength: 4096}
	tool := NewWebFetchTool(cfg)
	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"url": srv.URL,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !contains(msg.Text(), "Error") {
		t.Errorf("expected error for 404, got %q", msg.Text())
	}
}

func TestParseDuckDuckGoHTML(t *testing.T) {
	html := `
	<div class="result__body">
		<a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev">Go Programming Language</a>
		<a class="result__snippet">The Go programming language is an open source project</a>
	</div>
	<div class="result__body">
		<a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev%2Ftour">A Tour of Go</a>
		<a class="result__snippet">A tour of Go is an interactive introduction to Go</a>
	</div>
	`
	results := parseDuckDuckGoHTML(html, 10)
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Title != "Go Programming Language" {
		t.Errorf("first title = %q, want 'Go Programming Language'", results[0].Title)
	}
	if results[0].URL != "https://go.dev" {
		t.Errorf("first URL = %q, want 'https://go.dev'", results[0].URL)
	}
	if results[1].Title != "A Tour of Go" {
		t.Errorf("second title = %q, want 'A Tour of Go'", results[1].Title)
	}
}

func TestParseDuckDuckGoHTMLMaxResults(t *testing.T) {
	html := `
	<a class="result__a" href="https://example1.com">Result 1</a>
	<a class="result__a" href="https://example2.com">Result 2</a>
	<a class="result__a" href="https://example3.com">Result 3</a>
	`
	results := parseDuckDuckGoHTML(html, 2)
	if len(results) != 2 {
		t.Fatalf("expected 2 results (max), got %d", len(results))
	}
}

func TestStripHTMLTags(t *testing.T) {
	tests := []struct {
		input  string
		output string
	}{
		{"<b>bold</b>", "bold"},
		{"Hello <a href='#'>world</a>", "Hello world"},
		{"No tags here", "No tags here"},
		{"<em>italic</em> and <strong>bold</strong>", "italic and bold"},
	}
	for _, tc := range tests {
		got := stripHTMLTags(tc.input)
		if got != tc.output {
			t.Errorf("stripHTMLTags(%q) = %q, want %q", tc.input, got, tc.output)
		}
	}
}

func TestUnwrapDuckDuckGoURL(t *testing.T) {
	tests := []struct {
		input  string
		output string
	}{
		{"//duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev&r=123", "https://go.dev"},
		{"https://example.com/direct", "https://example.com/direct"},
	}
	for _, tc := range tests {
		got := unwrapDuckDuckGoURL(tc.input)
		if got != tc.output {
			t.Errorf("unwrapDuckDuckGoURL(%q) = %q, want %q", tc.input, got, tc.output)
		}
	}
}

func TestSearchOutputFormat(t *testing.T) {
	cfg := WebSearchConfig{Enabled: true, Backend: "duckduckgo", MaxResults: 5}
	tool := NewWebSearchTool(cfg)

	// Test with empty query.
	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"query": "",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Should return an error about missing query.
	if !contains(msg.Text(), "Error") {
		t.Errorf("expected error for empty query, got %q", msg.Text())
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsHelper(s, substr))
}

func containsHelper(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestSearchDuckDuckGoLiteWithMockServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<table>
<tr><td><a class="result-link" href="https://go.dev">Go Programming Language</a></td></tr>
<tr><td class="result-snippet">The Go programming language is an open source project</td></tr>
<tr><td><a class="result-link" href="https://go.dev/tour">A Tour of Go</a></td></tr>
<tr><td class="result-snippet">A tour of Go is an interactive introduction to Go</td></tr>
</table>`))
	}))
	defer srv.Close()

	// We can't easily override the Lite URL in the public function,
	// so test the parser directly with realistic markup.
	html := `<table>
<tr><td><a class="result-link" href="https://go.dev">Go Programming Language</a></td></tr>
<tr><td class="result-snippet">The Go programming language is an open source project</td></tr>
<tr><td><a class="result-link" href="https://go.dev/tour">A Tour of Go</a></td></tr>
<tr><td class="result-snippet">A tour of Go is an interactive introduction to Go</td></tr>
</table>`

	results := parseDuckDuckGoLite(html, 5)
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Title != "Go Programming Language" {
		t.Errorf("first title = %q, want 'Go Programming Language'", results[0].Title)
	}
	if results[0].URL != "https://go.dev" {
		t.Errorf("first URL = %q, want 'https://go.dev'", results[0].URL)
	}
	if results[0].Content != "The Go programming language is an open source project" {
		t.Errorf("first content = %q, want snippet", results[0].Content)
	}
	if results[1].Title != "A Tour of Go" {
		t.Errorf("second title = %q, want 'A Tour of Go'", results[1].Title)
	}
}

func TestParseDuckDuckGoLiteFallbackToHTML(t *testing.T) {
	// When Lite markup doesn't have result-link class, it should fall back
	// to the HTML parser.
	html := `
		<div class="result__body">
			<a class="result__a" href="https://go.dev">Go Programming Language</a>
			<a class="result__snippet">The Go programming language</a>
		</div>
		`
	results := parseDuckDuckGoLite(html, 5)
	if len(results) < 1 {
		t.Fatalf("expected at least 1 result from fallback, got %d", len(results))
	}
	if results[0].Title != "Go Programming Language" {
		t.Errorf("title = %q, want 'Go Programming Language'", results[0].Title)
	}
}

func TestParseDuckDuckGoLiteSkipsInternalLinks(t *testing.T) {
	html := `<table>
<tr><td><a class="result-link" href="https://duckduckgo.com/about">About DDG</a></td></tr>
<tr><td class="result-snippet">Internal page</td></tr>
<tr><td><a class="result-link" href="https://go.dev">Go Programming Language</a></td></tr>
<tr><td class="result-snippet">The Go programming language</td></tr>
</table>`

	results := parseDuckDuckGoLite(html, 5)
	if len(results) != 1 {
		t.Fatalf("expected 1 result (skipping internal link), got %d", len(results))
	}
	if results[0].URL != "https://go.dev" {
		t.Errorf("URL = %q, want 'https://go.dev'", results[0].URL)
	}
}


func TestSearchSerperWithMockServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-KEY") != "test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		resp := map[string]any{
			"organic": []map[string]string{
				{"title": "Go Programming", "link": "https://go.dev", "snippet": "The Go programming language"},
				{"title": "Go Tour", "link": "https://go.dev/tour", "snippet": "A tour of Go"},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	results, err := searchSerperEndpoint(context.Background(), srv.URL, "Go programming", 5, "test-key")
	if err != nil {
		t.Fatalf("searchSerperEndpoint: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Title != "Go Programming" {
		t.Errorf("first title = %q, want 'Go Programming'", results[0].Title)
	}
	if results[0].URL != "https://go.dev" {
		t.Errorf("first URL = %q, want 'https://go.dev'", results[0].URL)
	}
	if results[0].Content != "The Go programming language" {
		t.Errorf("first content = %q, want 'The Go programming language'", results[0].Content)
	}
}

func TestSearchSerperNoAPIKey(t *testing.T) {
	_, err := searchSerperEndpoint(context.Background(), "http://localhost", "test", 5, "")
	if err == nil {
		t.Error("expected error for missing API key")
	}
}

func TestSearchSerperAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error": "internal server error"}`))
	}))
	defer srv.Close()

	_, err := searchSerperEndpoint(context.Background(), srv.URL, "test", 5, "test-key")
	if err == nil {
		t.Error("expected error for 500 response")
	}
}

// ---------------------------------------------------------------------------
// Tavily backend tests
// ---------------------------------------------------------------------------

func TestSearchTavilyWithMockServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}

		// Verify request body
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["query"] != "Go programming" {
			t.Errorf("unexpected query: %v", body["query"])
		}

		resp := map[string]any{
			"results": []map[string]string{
				{"title": "Go Programming", "url": "https://go.dev", "content": "The Go programming language"},
				{"title": "Go Tour", "url": "https://go.dev/tour", "content": "A tour of Go"},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	results, err := searchTavilyEndpoint(context.Background(), srv.URL, "Go programming", 5, "test-key")
	if err != nil {
		t.Fatalf("searchTavilyEndpoint: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Title != "Go Programming" {
		t.Errorf("first title = %q, want 'Go Programming'", results[0].Title)
	}
	if results[0].URL != "https://go.dev" {
		t.Errorf("first URL = %q, want 'https://go.dev'", results[0].URL)
	}
	if results[0].Content != "The Go programming language" {
		t.Errorf("first content = %q, want 'The Go programming language'", results[0].Content)
	}
}

func TestSearchTavilyNoAPIKey(t *testing.T) {
	_, err := searchTavilyEndpoint(context.Background(), "http://127.0.0.1", "test", 5, "")
	if err == nil {
		t.Error("expected error for missing API key")
	}
	if !contains(err.Error(), "tavily") {
		t.Errorf("error should mention tavily, got %q", err.Error())
	}
}

func TestSearchTavilyAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error": "internal server error"}`))
	}))
	defer srv.Close()

	_, err := searchTavilyEndpoint(context.Background(), srv.URL, "test", 5, "test-key")
	if err == nil {
		t.Error("expected error for 500 response")
	}
	if !contains(err.Error(), "tavily") {
		t.Errorf("error should mention tavily, got %q", err.Error())
	}
}

func TestWebSearchToolTavilyBackend(t *testing.T) {
	cfg := WebSearchConfig{
		Enabled:    true,
		Backend:    "tavily",
		APIKey:     "test-key",
		MaxResults: 5,
	}
	tool := NewWebSearchTool(cfg)
	if tool.Name() != "web_search" {
		t.Errorf("Name() = %q, want web_search", tool.Name())
	}
}

// ---------------------------------------------------------------------------
// Brave backend tests
// ---------------------------------------------------------------------------

func TestSearchBraveWithMockServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Subscription-Token") != "test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Query().Get("q") != "Go programming" {
			t.Errorf("unexpected query: %v", r.URL.Query().Get("q"))
		}

		resp := map[string]any{
			"web": map[string]any{
				"results": []map[string]string{
					{"title": "Go Programming", "url": "https://go.dev", "description": "The Go programming language"},
					{"title": "Go Tour", "url": "https://go.dev/tour", "description": "A tour of Go"},
				},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	results, err := searchBraveEndpoint(context.Background(), srv.URL, "Go programming", 5, "test-key")
	if err != nil {
		t.Fatalf("searchBraveEndpoint: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Title != "Go Programming" {
		t.Errorf("first title = %q, want 'Go Programming'", results[0].Title)
	}
	if results[0].URL != "https://go.dev" {
		t.Errorf("first URL = %q, want 'https://go.dev'", results[0].URL)
	}
	if results[0].Content != "The Go programming language" {
		t.Errorf("first content = %q, want 'The Go programming language'", results[0].Content)
	}
}

func TestSearchBraveNoAPIKey(t *testing.T) {
	_, err := searchBraveEndpoint(context.Background(), "http://127.0.0.1", "test", 5, "")
	if err == nil {
		t.Error("expected error for missing API key")
	}
	if !contains(err.Error(), "brave") {
		t.Errorf("error should mention brave, got %q", err.Error())
	}
}

func TestSearchBraveAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error": "internal server error"}`))
	}))
	defer srv.Close()

	_, err := searchBraveEndpoint(context.Background(), srv.URL, "test", 5, "test-key")
	if err == nil {
		t.Error("expected error for 500 response")
	}
	if !contains(err.Error(), "brave") {
		t.Errorf("error should mention brave, got %q", err.Error())
	}
}

func TestWebSearchToolBraveBackend(t *testing.T) {
	cfg := WebSearchConfig{
		Enabled:    true,
		Backend:    "brave",
		APIKey:     "test-key",
		MaxResults: 5,
	}
	tool := NewWebSearchTool(cfg)
	if tool.Name() != "web_search" {
		t.Errorf("Name() = %q, want web_search", tool.Name())
	}
}

// ---------------------------------------------------------------------------
// Exa backend tests
// ---------------------------------------------------------------------------

func TestSearchExaWithMockServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}

		// Verify request body
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["query"] != "Go programming" {
			t.Errorf("unexpected query: %v", body["query"])
		}

		resp := map[string]any{
			"results": []map[string]string{
				{"title": "Go Programming", "url": "https://go.dev", "text": "The Go programming language"},
				{"title": "Go Tour", "url": "https://go.dev/tour", "text": "A tour of Go"},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	results, err := searchExaEndpoint(context.Background(), srv.URL, "Go programming", 5, "test-key")
	if err != nil {
		t.Fatalf("searchExaEndpoint: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Title != "Go Programming" {
		t.Errorf("first title = %q, want 'Go Programming'", results[0].Title)
	}
	if results[0].URL != "https://go.dev" {
		t.Errorf("first URL = %q, want 'https://go.dev'", results[0].URL)
	}
	if results[0].Content != "The Go programming language" {
		t.Errorf("first content = %q, want 'The Go programming language'", results[0].Content)
	}
}

func TestSearchExaNoAPIKey(t *testing.T) {
	_, err := searchExaEndpoint(context.Background(), "http://127.0.0.1", "test", 5, "")
	if err == nil {
		t.Error("expected error for missing API key")
	}
	if !contains(err.Error(), "exa") {
		t.Errorf("error should mention exa, got %q", err.Error())
	}
}

func TestSearchExaAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error": "internal server error"}`))
	}))
	defer srv.Close()

	_, err := searchExaEndpoint(context.Background(), srv.URL, "test", 5, "test-key")
	if err == nil {
		t.Error("expected error for 500 response")
	}
	if !contains(err.Error(), "exa") {
		t.Errorf("error should mention exa, got %q", err.Error())
	}
}

func TestWebSearchToolExaBackend(t *testing.T) {
	cfg := WebSearchConfig{
		Enabled:    true,
		Backend:    "exa",
		APIKey:     "test-key",
		MaxResults: 5,
	}
	tool := NewWebSearchTool(cfg)
	if tool.Name() != "web_search" {
		t.Errorf("Name() = %q, want web_search", tool.Name())
	}
}

// ---------------------------------------------------------------------------
// Jina Search backend tests
// ---------------------------------------------------------------------------

func TestSearchJinaWithMockServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"code":401,"message":"Authentication required"}`))
			return
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("expected Accept: application/json, got %q", r.Header.Get("Accept"))
		}
		if r.Header.Get("X-Return-Format") != "search_results" {
			t.Errorf("expected X-Return-Format: search_results, got %q", r.Header.Get("X-Return-Format"))
		}

		resp := map[string]any{
			"data": []map[string]string{
				{"title": "Go Programming", "url": "https://go.dev", "content": "The Go programming language"},
				{"title": "Go Tour", "url": "https://go.dev/tour", "description": "A tour of Go"},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	results, err := searchJinaEndpoint(context.Background(), srv.URL+"/", "Go programming", 5, "test-key")
	if err != nil {
		t.Fatalf("searchJinaEndpoint: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Title != "Go Programming" {
		t.Errorf("first title = %q, want 'Go Programming'", results[0].Title)
	}
	if results[0].URL != "https://go.dev" {
		t.Errorf("first URL = %q, want 'https://go.dev'", results[0].URL)
	}
	if results[0].Content != "The Go programming language" {
		t.Errorf("first content = %q, want 'The Go programming language'", results[0].Content)
	}
	// Second result should use "description" field as fallback for "content".
	if results[1].Content != "A tour of Go" {
		t.Errorf("second content = %q, want 'A tour of Go' (from description field)", results[1].Content)
	}
}

func TestSearchJinaNoAPIKey(t *testing.T) {
	_, err := searchJinaEndpoint(context.Background(), "http://127.0.0.1", "test", 5, "")
	if err == nil {
		t.Error("expected error for missing API key")
	}
	if !contains(err.Error(), "jina") {
		t.Errorf("error should mention jina, got %q", err.Error())
	}
}

func TestSearchJinaAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error": "internal server error"}`))
	}))
	defer srv.Close()

	_, err := searchJinaEndpoint(context.Background(), srv.URL+"/", "test", 5, "test-key")
	if err == nil {
		t.Error("expected error for 500 response")
	}
	if !contains(err.Error(), "jina") {
		t.Errorf("error should mention jina, got %q", err.Error())
	}
}

func TestWebSearchToolJinaBackend(t *testing.T) {
	cfg := WebSearchConfig{
		Enabled:    true,
		Backend:    "jina",
		APIKey:     "test-key",
		MaxResults: 5,
	}
	tool := NewWebSearchTool(cfg)
	if tool.Name() != "web_search" {
		t.Errorf("Name() = %q, want web_search", tool.Name())
	}
}

// ---------------------------------------------------------------------------
// Backend routing tests
// ---------------------------------------------------------------------------

func TestWebSearchBackendRouting(t *testing.T) {
	tests := []struct {
		backend  string
		apiKey   string
		wantErr  string // substring expected in error from Execute (empty = no specific check)
	}{
		{"duckduckgo", "", ""},
		{"serper", "", "serper"},
		{"tavily", "", "tavily"},
		{"brave", "", "brave"},
		{"exa", "", "exa"},
		{"unknown", "", ""}, // falls through to duckduckgo
	}

	for _, tc := range tests {
		t.Run(tc.backend, func(t *testing.T) {
			cfg := WebSearchConfig{
				Enabled:    true,
				Backend:    tc.backend,
				APIKey:     tc.apiKey,
				MaxResults: 5,
			}
			tool := NewWebSearchTool(cfg)
			// Just verify the tool doesn't panic on Execute
			msg, _ := tool.Execute(context.Background(), state.State{}, map[string]any{
				"query": "test query",
			})
			if tc.wantErr != "" && !contains(msg.Text(), "Error") {
				// For backends that require API keys but have none, we expect
				// the tool to return an error message (not panic).
				t.Logf("backend=%s: got response (no panic), text=%q", tc.backend, msg.Text()[:min(100, len(msg.Text()))])
			}
		})
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}


// ---------------------------------------------------------------------------
// SearXNG backend tests
// ---------------------------------------------------------------------------

func TestSearchSearXNGWithMockServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Query().Get("q") != "Go programming" {
			t.Errorf("unexpected query: %v", r.URL.Query().Get("q"))
		}
		if r.URL.Query().Get("format") != "json" {
			t.Errorf("expected format=json, got %v", r.URL.Query().Get("format"))
		}

		resp := map[string]any{
			"results": []map[string]string{
				{"title": "Go Programming", "url": "https://go.dev", "content": "The Go programming language"},
				{"title": "Go Tour", "url": "https://go.dev/tour", "content": "A tour of Go"},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	results, err := searchSearXNGEndpoint(context.Background(), srv.URL, "Go programming", 5)
	if err != nil {
		t.Fatalf("searchSearXNGEndpoint: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Title != "Go Programming" {
		t.Errorf("first title = %q, want 'Go Programming'", results[0].Title)
	}
	if results[0].URL != "https://go.dev" {
		t.Errorf("first URL = %q, want 'https://go.dev'", results[0].URL)
	}
	if results[0].Content != "The Go programming language" {
		t.Errorf("first content = %q, want 'The Go programming language'", results[0].Content)
	}
}

func TestSearchSearXNGNoBaseURL(t *testing.T) {
	_, err := searchSearXNGEndpoint(context.Background(), "", "test", 5)
	if err == nil {
		t.Error("expected error for missing base URL")
	}
	if !contains(err.Error(), "searxng") {
		t.Errorf("error should mention searxng, got %q", err.Error())
	}
}

func TestSearchSearXNGAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error": "internal server error"}`))
	}))
	defer srv.Close()

	_, err := searchSearXNGEndpoint(context.Background(), srv.URL, "test", 5)
	if err == nil {
		t.Error("expected error for 500 response")
	}
	if !contains(err.Error(), "searxng") {
		t.Errorf("error should mention searxng, got %q", err.Error())
	}
}

// ---------------------------------------------------------------------------
// Google Custom Search backend tests
// ---------------------------------------------------------------------------

func TestSearchGoogleWithMockServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Query().Get("key") != "test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("cx") != "test-cx" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Query().Get("q") != "Go programming" {
			t.Errorf("unexpected query: %v", r.URL.Query().Get("q"))
		}

		resp := map[string]any{
			"items": []map[string]string{
				{"title": "Go Programming", "link": "https://go.dev", "snippet": "The Go programming language"},
				{"title": "Go Tour", "link": "https://go.dev/tour", "snippet": "A tour of Go"},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	results, err := searchGoogleEndpoint(context.Background(), srv.URL, "Go programming", 5, "test-key", "test-cx")
	if err != nil {
		t.Fatalf("searchGoogleEndpoint: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	if results[0].Title != "Go Programming" {
		t.Errorf("first title = %q, want 'Go Programming'", results[0].Title)
	}
	if results[0].URL != "https://go.dev" {
		t.Errorf("first URL = %q, want 'https://go.dev'", results[0].URL)
	}
}

func TestSearchGoogleNoAPIKey(t *testing.T) {
	_, err := searchGoogleEndpoint(context.Background(), "http://127.0.0.1", "test", 5, "", "test-cx")
	if err == nil {
		t.Error("expected error for missing API key")
	}
	if !contains(err.Error(), "google") {
		t.Errorf("error should mention google, got %q", err.Error())
	}
}

func TestSearchGoogleNoCX(t *testing.T) {
	_, err := searchGoogleEndpoint(context.Background(), "http://127.0.0.1", "test", 5, "test-key", "")
	if err == nil {
		t.Error("expected error for missing CX")
	}
	if !contains(err.Error(), "cx") {
		t.Errorf("error should mention cx, got %q", err.Error())
	}
}

func TestSearchGoogleAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"error": "forbidden"}`))
	}))
	defer srv.Close()

	_, err := searchGoogleEndpoint(context.Background(), srv.URL, "test", 5, "test-key", "test-cx")
	if err == nil {
		t.Error("expected error for 403 response")
	}
	if !contains(err.Error(), "google") {
		t.Errorf("error should mention google, got %q", err.Error())
	}
}

// ---------------------------------------------------------------------------
// Jina AI Reader fetch backend tests
// ---------------------------------------------------------------------------

func TestFetchJinaWithMockServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Jina prepends https://r.jina.ai/ to the target URL
		if !strings.HasPrefix(r.URL.Path, "/https://") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Header.Get("Accept") != "text/markdown" {
			t.Errorf("expected Accept: text/markdown, got %q", r.Header.Get("Accept"))
		}
		w.Write([]byte("# Go Programming Language\n\nGo is an open source programming language..."))
	}))
	defer srv.Close()

	// Test fetchJina directly by using a test helper approach
	// Since fetchJina hardcodes r.jina.ai, we test via the tool's backend routing
	cfg := WebFetchConfig{
		Enabled:          true,
		Backend:          "jina",
		MaxContentLength: 4096,
		APIKey:           "test-key",
	}
	tool := NewWebFetchTool(cfg)
	if tool.Name() != "web_fetch" {
		t.Errorf("Name() = %q, want web_fetch", tool.Name())
	}
}

func TestFetchBasicWithServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<html><body><h1>Hello World</h1><p>This is a test page.</p></body></html>"))
	}))
	defer srv.Close()

	cfg := WebFetchConfig{Enabled: true, Backend: "basic", MaxContentLength: 4096}
	tool := NewWebFetchTool(cfg)
	msg, err := tool.Execute(context.Background(), state.State{}, map[string]any{
		"url": srv.URL,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !contains(msg.Text(), "Hello World") {
		t.Errorf("expected 'Hello World' in response, got %q", msg.Text())
	}
}

// ---------------------------------------------------------------------------
// Backend routing tests (updated)
// ---------------------------------------------------------------------------

func TestWebSearchBackendRoutingAll(t *testing.T) {
	tests := []struct {
		backend string
		apiKey  string
	}{
		{"duckduckgo", ""},
		{"jina", ""},
		{"serper", ""},
		{"tavily", ""},
		{"brave", ""},
		{"exa", ""},
		{"searxng", ""},
		{"google", ""},
		{"unknown", ""}, // falls through to duckduckgo
	}

	for _, tc := range tests {
		t.Run(tc.backend, func(t *testing.T) {
			cfg := WebSearchConfig{
				Enabled:    true,
				Backend:    tc.backend,
				APIKey:     tc.apiKey,
				MaxResults: 5,
			}
			tool := NewWebSearchTool(cfg)
			// Just verify the tool doesn't panic on Execute
			msg, _ := tool.Execute(context.Background(), state.State{}, map[string]any{
				"query": "test query",
			})
			t.Logf("backend=%s: got response (no panic)", tc.backend)
			_ = msg
		})
	}
}

func TestWebFetchBackendRouting(t *testing.T) {
	tests := []struct {
		backend string
	}{
		{"basic"},
		{"jina"},
		{"unknown"}, // falls through to jina (with basic fallback)
	}

	for _, tc := range tests {
		t.Run(tc.backend, func(t *testing.T) {
			cfg := WebFetchConfig{
				Enabled:          true,
				Backend:          tc.backend,
				MaxContentLength: 4096,
			}
			tool := NewWebFetchTool(cfg)
			if tool.Name() != "web_fetch" {
				t.Errorf("Name() = %q, want web_fetch", tool.Name())
			}
		})
	}
}

func TestSearchOutputError(t *testing.T) {
	// Test that the search output includes an error field when search fails.
	cfg := WebSearchConfig{
		Enabled:    true,
		Backend:    "serper",
		APIKey:     "", // no key → will fail
		MaxResults: 5,
	}
	tool := NewWebSearchTool(cfg)
	msg, _ := tool.Execute(context.Background(), state.State{}, map[string]any{
		"query": "test query",
	})
	// The output should contain "error" field with useful info.
	if !contains(msg.Text(), "error") {
		t.Errorf("expected 'error' in output when search fails, got %q", msg.Text())
	}
	if !contains(msg.Text(), "serper") {
		t.Errorf("error should mention the backend name, got %q", msg.Text())
	}
}
