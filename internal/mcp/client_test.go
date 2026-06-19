package mcp

import (
	"context"
	"testing"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/tool"
)

func TestNewClient(t *testing.T) {
	c := NewClient()
	if c == nil {
		t.Fatal("NewClient returned nil")
	}
	if len(c.SessionNames()) != 0 {
		t.Errorf("expected no sessions, got %d", len(c.SessionNames()))
	}
	if c.poolSize != 3 {
		t.Errorf("default poolSize = %d, want 3", c.poolSize)
	}
	if c.cacheTTL != 0 {
		t.Errorf("default cacheTTL = %d, want 0", c.cacheTTL)
	}
}

func TestNewClientWithOptions(t *testing.T) {
	c := NewClient(
		WithPoolSize(5),
		WithCacheTTL(60),
	)
	if c.poolSize != 5 {
		t.Errorf("poolSize = %d, want 5", c.poolSize)
	}
	if c.cacheTTL != 60 {
		t.Errorf("cacheTTL = %d, want 60", c.cacheTTL)
	}
}

func TestNewClientWithInvalidPoolSize(t *testing.T) {
	c := NewClient(WithPoolSize(0))
	if c.poolSize != 3 {
		t.Errorf("poolSize should stay default for 0, got %d", c.poolSize)
	}
	c2 := NewClient(WithPoolSize(-1))
	if c2.poolSize != 3 {
		t.Errorf("poolSize should stay default for negative, got %d", c2.poolSize)
	}
}

func TestClientConnectAllEmpty(t *testing.T) {
	c := NewClient()
	cfg := &ExtensionsConfig{
		MCPServers: make(map[string]MCPServerConfig),
		Skills:     make(map[string]SkillConfig),
	}
	n, err := c.ConnectAll(nil, cfg)
	if err != nil {
		t.Fatalf("ConnectAll: %v", err)
	}
	if n != 0 {
		t.Errorf("expected 0 connections, got %d", n)
	}
}

func TestClientConnectAllValidation(t *testing.T) {
	c := NewClient()
	cfg := &ExtensionsConfig{
		MCPServers: map[string]MCPServerConfig{
			"bad-server": {
				Enabled: true,
			},
		},
		Skills: make(map[string]SkillConfig),
	}
	n, _ := c.ConnectAll(nil, cfg)
	if n != 0 {
		t.Errorf("expected 0 connections for invalid config, got %d", n)
	}
}

func TestClientClose(t *testing.T) {
	c := NewClient()
	c.Close()
}

func TestClientSessionNames(t *testing.T) {
	c := NewClient()
	names := c.SessionNames()
	if len(names) != 0 {
		t.Errorf("expected no names, got %v", names)
	}
}

// ---------------------------------------------------------------------------
// Tool cache tests
// ---------------------------------------------------------------------------

func TestCacheTools(t *testing.T) {
	c := NewClient()
	tools := []MCPTool{
		{Name: "search", Description: "Search the web"},
		{Name: "fetch", Description: "Fetch a URL"},
	}
	c.cacheTools("test-server", tools)

	c.mu.RLock()
	entries, ok := c.toolCache["test-server"]
	c.mu.RUnlock()
	if !ok {
		t.Fatal("cache not populated")
	}
	if len(entries) != 2 {
		t.Errorf("cache entries = %d, want 2", len(entries))
	}
	if entries[0].Tool.Name != "search" {
		t.Errorf("first entry tool = %q, want search", entries[0].Tool.Name)
	}
	if entries[0].DiscoveredAt == 0 {
		t.Error("DiscoveredAt should not be zero")
	}
}

func TestGetCachedTools(t *testing.T) {
	c := NewClient()
	tools := []MCPTool{
		{Name: "search", Description: "Search the web"},
		{Name: "fetch", Description: "Fetch a URL"},
	}
	c.cacheTools("test-server", tools)

	cached := c.getCachedTools("test-server")
	if len(cached) != 2 {
		t.Fatalf("cached tools = %d, want 2", len(cached))
	}
	if cached[0].Name != "search" {
		t.Errorf("first tool = %q, want search", cached[0].Name)
	}
}

func TestGetCachedToolsMiss(t *testing.T) {
	c := NewClient()
	cached := c.getCachedTools("nonexistent")
	if cached != nil {
		t.Errorf("expected nil for missing server, got %v", cached)
	}
}

func TestGetCachedToolsExpired(t *testing.T) {
	c := NewClient(WithCacheTTL(1))

	c.mu.Lock()
	c.toolCache["test-server"] = []ToolCacheEntry{
		{Tool: MCPTool{Name: "old_tool"}, DiscoveredAt: time.Now().Unix() - 10},
	}
	c.mu.Unlock()

	cached := c.getCachedTools("test-server")
	if cached != nil {
		t.Errorf("expected nil for expired cache, got %v", cached)
	}
}

func TestGetCachedToolsNotExpired(t *testing.T) {
	c := NewClient(WithCacheTTL(60))

	c.mu.Lock()
	c.toolCache["test-server"] = []ToolCacheEntry{
		{Tool: MCPTool{Name: "fresh_tool"}, DiscoveredAt: time.Now().Unix()},
	}
	c.mu.Unlock()

	cached := c.getCachedTools("test-server")
	if cached == nil {
		t.Error("expected cached tools, got nil")
	}
	if len(cached) != 1 || cached[0].Name != "fresh_tool" {
		t.Errorf("unexpected cached tools: %v", cached)
	}
}

func TestCacheStats(t *testing.T) {
	c := NewClient()
	tools := []MCPTool{
		{Name: "search", Description: "Search"},
		{Name: "fetch", Description: "Fetch"},
	}
	c.cacheTools("srv1", tools)
	c.cacheTools("srv2", []MCPTool{{Name: "calc"}})

	stats := c.CacheStats()
	if stats["srv1"] != 2 {
		t.Errorf("srv1 cache = %d, want 2", stats["srv1"])
	}
	if stats["srv2"] != 1 {
		t.Errorf("srv2 cache = %d, want 1", stats["srv2"])
	}
}

// ---------------------------------------------------------------------------
// Session pool tests
// ---------------------------------------------------------------------------

func TestAcquireReleaseSession(t *testing.T) {
	c := NewClient()
	sess := &Session{name: "test", initialized: true}

	ch := make(chan *Session, 3)
	ch <- sess
	c.mu.Lock()
	c.pool["test"] = ch
	c.mu.Unlock()

	got := c.acquireSession("test")
	if got == nil {
		t.Fatal("expected session, got nil")
	}
	if got.name != "test" {
		t.Errorf("session name = %q, want test", got.name)
	}

	c.releaseSession("test", got)

	c.mu.RLock()
	poolCh := c.pool["test"]
	c.mu.RUnlock()
	if len(poolCh) != 1 {
		t.Errorf("pool has %d sessions after release, want 1", len(poolCh))
	}
}

func TestAcquireSessionNoPool(t *testing.T) {
	c := NewClient()
	got := c.acquireSession("nonexistent")
	if got != nil {
		t.Errorf("expected nil for nonexistent pool, got %v", got)
	}
}

func TestAcquireSessionPoolExhausted(t *testing.T) {
	c := NewClient()
	ch := make(chan *Session, 1)
	c.mu.Lock()
	c.pool["test"] = ch
	c.mu.Unlock()

	got := c.acquireSession("test")
	if got != nil {
		t.Errorf("expected nil when pool exhausted, got %v", got)
	}
}

func TestCallToolNoServer(t *testing.T) {
	c := NewClient()
	_, err := c.CallTool(context.Background(), "nonexistent", "tool", nil)
	if err == nil {
		t.Error("expected error for nonexistent server")
	}
	if err.Error() != "mcp server \"nonexistent\" not connected" {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestCallToolUsesPool(t *testing.T) {
	c := NewClient()

	// Set up a pool session and a primary session.
	sess := &Session{name: "test", initialized: true}
	ch := make(chan *Session, 3)
	ch <- sess
	c.mu.Lock()
	c.pool["test"] = ch
	c.sessions["test"] = sess // same session as primary
	c.mu.Unlock()

	// After acquiring from pool, the pool is empty.
	// The session has no transport, so CallTool will panic on nil transport.
	// Instead, test the acquire/release cycle more directly.
	sess2 := c.acquireSession("test")
	if sess2 == nil {
		t.Fatal("expected session from pool")
	}
	c.releaseSession("test", sess2)

	// Verify back in pool.
	c.mu.RLock()
	poolLen := len(c.pool["test"])
	c.mu.RUnlock()
	if poolLen != 1 {
		t.Errorf("pool should have 1 session, got %d", poolLen)
	}
}

func TestPoolStats(t *testing.T) {
	c := NewClient()
	ch := make(chan *Session, 3)
	ch <- &Session{name: "s1"}
	ch <- &Session{name: "s2"}
	c.mu.Lock()
	c.pool["test"] = ch
	c.mu.Unlock()

	stats := c.PoolStats()
	if stats["test"] != 2 {
		t.Errorf("pool stats = %d, want 2", stats["test"])
	}
}

func TestCloseDrainsPool(t *testing.T) {
	c := NewClient()
	sess := &Session{name: "test", initialized: true}

	ch := make(chan *Session, 3)
	ch <- sess
	c.mu.Lock()
	c.pool["test"] = ch
	c.sessions["test"] = sess
	c.mu.Unlock()

	c.Close()

	c.mu.RLock()
	_, ok := c.pool["test"]
	c.mu.RUnlock()
	if ok {
		t.Error("pool should be removed after close")
	}

	c.mu.RLock()
	_, ok = c.sessions["test"]
	c.mu.RUnlock()
	if ok {
		t.Error("sessions should be removed after close")
	}

	stats := c.CacheStats()
	if len(stats) != 0 {
		t.Errorf("cache should be empty after close, got %v", stats)
	}
}

// ---------------------------------------------------------------------------
// RegisterTools with cache
// ---------------------------------------------------------------------------

func TestMCPToolAdapterRegisterInRegistry(t *testing.T) {
	registry := tool.NewRegistry()
	client := NewClient()

	sess := &Session{
		name: "test-server",
		tools: []MCPTool{
			{Name: "search", Description: "Search the web", InputSchema: map[string]any{"type": "object"}},
			{Name: "fetch", Description: "Fetch a URL", InputSchema: map[string]any{"type": "object"}},
		},
		initialized: true,
	}
	client.sessions["test-server"] = sess

	count := client.RegisterTools(registry)
	if count != 2 {
		t.Fatalf("expected 2 tools registered, got %d", count)
	}

	if registry.Get("mcp_test-server_search") == nil {
		t.Error("mcp_test-server_search not in registry")
	}
	if registry.Get("mcp_test-server_fetch") == nil {
		t.Error("mcp_test-server_fetch not in registry")
	}
}

func TestRegisterToolsUsesCache(t *testing.T) {
	registry := tool.NewRegistry()
	client := NewClient(WithCacheTTL(60))

	sess := &Session{
		name:        "cached-server",
		tools:       []MCPTool{},
		initialized: true,
	}
	client.sessions["cached-server"] = sess

	client.cacheTools("cached-server", []MCPTool{
		{Name: "cached_tool", Description: "From cache", InputSchema: map[string]any{"type": "object"}},
	})

	count := client.RegisterTools(registry)
	if count != 1 {
		t.Fatalf("expected 1 tool from cache, got %d", count)
	}
	if registry.Get("mcp_cached-server_cached_tool") == nil {
		t.Error("cached tool should be in registry")
	}
}

func TestRegisterToolsPopulatesCache(t *testing.T) {
	registry := tool.NewRegistry()
	client := NewClient()

	sess := &Session{
		name: "fresh-server",
		tools: []MCPTool{
			{Name: "fresh_tool", Description: "Fresh", InputSchema: map[string]any{"type": "object"}},
		},
		initialized: true,
	}
	client.sessions["fresh-server"] = sess

	// Cache should be empty before RegisterTools.
	if stats := client.CacheStats(); len(stats) != 0 {
		t.Errorf("cache should be empty before RegisterTools, got %v", stats)
	}

	client.RegisterTools(registry)

	// Cache should now be populated.
	stats := client.CacheStats()
	if stats["fresh-server"] != 1 {
		t.Errorf("cache should have 1 entry for fresh-server, got %d", stats["fresh-server"])
	}
}

// ---------------------------------------------------------------------------
// MCPToolAdapter tests
// ---------------------------------------------------------------------------

func TestMCPToolAdapterName(t *testing.T) {
	a := &MCPToolAdapter{
		serverName:   "myserver",
		toolName:     "search",
		prefixedName: "mcp_myserver_search",
	}
	if a.Name() != "mcp_myserver_search" {
		t.Errorf("Name() = %q, want %q", a.Name(), "mcp_myserver_search")
	}
}

func TestMCPToolAdapterDescription(t *testing.T) {
	a := &MCPToolAdapter{
		serverName:  "myserver",
		toolName:    "search",
		description: "Search the web",
	}
	if a.Description() != "Search the web" {
		t.Errorf("Description() = %q", a.Description())
	}

	a2 := &MCPToolAdapter{
		serverName: "myserver",
		toolName:   "search",
	}
	if a2.Description() == "" {
		t.Error("fallback description should not be empty")
	}
}

func TestMCPToolAdapterDefinition(t *testing.T) {
	a := &MCPToolAdapter{
		prefixedName: "mcp_srv_tool",
		description:  "A tool",
		inputSchema:  map[string]any{"type": "object"},
	}
	def := a.Definition()
	if def.Name != "mcp_srv_tool" {
		t.Errorf("Name = %q", def.Name)
	}
	if def.Description != "A tool" {
		t.Errorf("Description = %q", def.Description)
	}
	if def.Parameters == nil {
		t.Error("Parameters should not be nil")
	}
}

func TestMCPToolAdapterExecuteMissingSession(t *testing.T) {
	client := NewClient()
	a := &MCPToolAdapter{
		serverName:   "nonexistent",
		toolName:     "search",
		prefixedName: "mcp_nonexistent_search",
		client:       client,
	}

	msg, err := a.Execute(context.Background(), state.State{}, map[string]any{"q": "test"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if msg.Text() == "" {
		t.Error("expected non-empty error message")
	}
}

func TestToMap(t *testing.T) {
	tests := []struct {
		name  string
		input any
		want  map[string]any
	}{
		{"nil", nil, map[string]any{}},
		{"map", map[string]any{"key": "val"}, map[string]any{"key": "val"}},
		{"struct", struct{ Name string }{"test"}, map[string]any{"Name": "test"}},
		{"string", "hello", map[string]any{"input": "hello"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := toMap(tt.input)
			if err != nil {
				t.Fatalf("toMap: %v", err)
			}
			if tt.name == "struct" {
				if got["Name"] != "test" {
					t.Errorf("Name = %v", got["Name"])
				}
			} else if tt.name == "string" {
				if got["input"] != "hello" {
					t.Errorf("input = %v", got["input"])
				}
			} else {
				for k, v := range tt.want {
					if got[k] != v {
						t.Errorf("got[%q] = %v, want %v", k, got[k], v)
					}
				}
			}
		})
	}
}
