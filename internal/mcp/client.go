package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
	"github.com/alaninnovates/maia/internal/tool"
)

// ToolCacheEntry stores a cached MCP tool definition.
type ToolCacheEntry struct {
	Tool         MCPTool
	DiscoveredAt int64 // unix timestamp
}

// Client manages connections to MCP servers and provides a high-level API
// for discovering and calling tools.
//
// It supports:
//   - Session pool: maintains a pool of sessions per server for concurrent access
//   - Tool caching: caches discovered tools with TTL to avoid re-discovery on each call
type Client struct {
	sessions map[string]*Session
	mu       sync.RWMutex

	// Session pool: multiple sessions per server for concurrent tool calls.
	pool     map[string]chan *Session // server -> pool of available sessions
	poolSize int                      // max sessions per server (default: 3)

	// Tool cache: avoids re-fetching tool definitions on each call.
	toolCache map[string][]ToolCacheEntry // server -> cached tools
	cacheTTL  int64                       // cache TTL in seconds (0 = infinite)

	// Pool round-robin counter for CallTool.
	rrCounter atomic.Int64
}

// ClientOption configures a Client.
type ClientOption func(*Client)

// WithPoolSize sets the session pool size per server (default: 3).
func WithPoolSize(n int) ClientOption {
	return func(c *Client) {
		if n > 0 {
			c.poolSize = n
		}
	}
}

// WithCacheTTL sets the tool cache TTL in seconds (0 = infinite, default: 0).
func WithCacheTTL(seconds int64) ClientOption {
	return func(c *Client) {
		c.cacheTTL = seconds
	}
}

// NewClient creates a new MCP client.
func NewClient(opts ...ClientOption) *Client {
	c := &Client{
		sessions:  make(map[string]*Session),
		pool:      make(map[string]chan *Session),
		poolSize:  3,
		toolCache: make(map[string][]ToolCacheEntry),
		cacheTTL:  0, // infinite by default
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// ConnectAll initializes sessions for all enabled MCP servers in the config.
// It also pre-warms the session pool for each connected server.
// Returns the number of servers successfully connected.
func (c *Client) ConnectAll(ctx context.Context, cfg *ExtensionsConfig) (int, error) {
	enabled := cfg.EnabledMCPServers()
	if len(enabled) == 0 {
		return 0, nil
	}

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		success  int
		firstErr error
	)

	for name, srvCfg := range enabled {
		if err := ValidateServer(name, srvCfg); err != nil {
			slog.Warn("mcp server validation failed", "name", name, "error", err)
			continue
		}

		wg.Add(1)
		go func(name string, srvCfg MCPServerConfig) {
			defer wg.Done()
			sess := NewSession(name, srvCfg)
			if err := sess.Initialize(ctx); err != nil {
				slog.Warn("mcp server init failed", "name", name, "error", err)
				mu.Lock()
				if firstErr == nil {
					firstErr = fmt.Errorf("server %q: %w", name, err)
				}
				mu.Unlock()
				return
			}
			c.mu.Lock()
			c.sessions[name] = sess
			c.mu.Unlock()

			// Cache tools from this server.
			c.cacheTools(name, sess.Tools())

			// Pre-warm session pool.
			c.initPool(ctx, name, srvCfg)

			mu.Lock()
			success++
			mu.Unlock()
		}(name, srvCfg)
	}

	wg.Wait()
	return success, firstErr
}

// initPool creates additional sessions for the session pool.
// Pool sessions are initialized in the background to avoid blocking startup.
func (c *Client) initPool(ctx context.Context, serverName string, srvCfg MCPServerConfig) {
	poolCap := c.poolSize - 1 // primary session already exists
	if poolCap <= 0 {
		return
	}

	ch := make(chan *Session, c.poolSize)
	// Put the primary session into the pool as well.
	c.mu.RLock()
	primary, ok := c.sessions[serverName]
	c.mu.RUnlock()
	if ok {
		ch <- primary
	}

	c.mu.Lock()
	c.pool[serverName] = ch
	c.mu.Unlock()

	// Create additional pool sessions in the background.
	for i := 0; i < poolCap; i++ {
		go func() {
			sess := NewSession(serverName, srvCfg)
			if err := sess.Initialize(ctx); err != nil {
				slog.Warn("mcp pool session init failed", "server", serverName, "error", err)
				return
			}
			ch <- sess
			slog.Debug("mcp pool session ready", "server", serverName)
		}()
	}
}

// acquireSession gets a session from the pool for the given server.
func (c *Client) acquireSession(serverName string) *Session {
	c.mu.RLock()
	ch, ok := c.pool[serverName]
	c.mu.RUnlock()
	if !ok {
		return nil
	}

	// Non-blocking: try to get from pool.
	select {
	case sess := <-ch:
		return sess
	default:
		// Pool exhausted; return nil — caller should fall back.
		return nil
	}
}

// releaseSession returns a session to the pool.
func (c *Client) releaseSession(serverName string, sess *Session) {
	c.mu.RLock()
	ch, ok := c.pool[serverName]
	c.mu.RUnlock()
	if !ok {
		return
	}
	select {
	case ch <- sess:
	default:
		// Pool is full; discard this session.
		slog.Debug("mcp pool full, discarding session", "server", serverName)
	}
}

// cacheTools stores tools from a server in the tool cache.
func (c *Client) cacheTools(serverName string, tools []MCPTool) {
	now := time.Now().Unix()
	entries := make([]ToolCacheEntry, len(tools))
	for i, t := range tools {
		entries[i] = ToolCacheEntry{Tool: t, DiscoveredAt: now}
	}

	c.mu.Lock()
	c.toolCache[serverName] = entries
	c.mu.Unlock()
}

// getCachedTools returns cached tools for a server if the cache is still valid.
// Returns nil if no cache exists or if the cache is expired.
func (c *Client) getCachedTools(serverName string) []MCPTool {
	c.mu.RLock()
	entries, ok := c.toolCache[serverName]
	c.mu.RUnlock()
	if !ok || len(entries) == 0 {
		return nil
	}

	// Check TTL.
	if c.cacheTTL > 0 {
		now := time.Now().Unix()
		if now-entries[0].DiscoveredAt > c.cacheTTL {
			return nil // cache expired
		}
	}

	tools := make([]MCPTool, len(entries))
	for i, e := range entries {
		tools[i] = e.Tool
	}
	return tools
}

// RefreshTools re-discovers tools from all connected servers and updates the cache.
func (c *Client) RefreshTools(ctx context.Context) int {
	c.mu.RLock()
	servers := make(map[string]*Session, len(c.sessions))
	for name, sess := range c.sessions {
		servers[name] = sess
	}
	c.mu.RUnlock()

	count := 0
	for name, sess := range servers {
		if err := sess.discoverTools(ctx); err != nil {
			slog.Warn("mcp refresh tools failed", "server", name, "error", err)
			continue
		}
		c.cacheTools(name, sess.Tools())
		count += len(sess.Tools())
	}
	return count
}

// RegisterTools discovers tools from all connected sessions and registers
// them in the tool registry.  MCP tool names are prefixed with "mcp_{server}_"
// to avoid collisions with built-in tools.
//
// If the tool cache is valid, it uses cached definitions instead of
// re-fetching from each session.
func (c *Client) RegisterTools(registry *tool.Registry) int {
	c.mu.RLock()
	// Snapshot sessions to avoid holding the lock while registering.
	snapshot := make(map[string]*Session, len(c.sessions))
	for name, sess := range c.sessions {
		snapshot[name] = sess
	}
	c.mu.RUnlock()

	count := 0
	for serverName, sess := range snapshot {
		// Try cache first.
		tools := c.getCachedTools(serverName)
		if tools == nil {
			tools = sess.Tools()
			c.cacheTools(serverName, tools)
		}

		for _, mcpTool := range tools {
			prefixedName := "mcp_" + serverName + "_" + mcpTool.Name
			adapter := &MCPToolAdapter{
				serverName:   serverName,
				toolName:     mcpTool.Name,
				prefixedName: prefixedName,
				description:  mcpTool.Description,
				inputSchema:  mcpTool.InputSchema,
				client:       c,
			}
			registry.Register(adapter)
			count++
		}
	}
	return count
}

// CallTool dispatches a tool call to the appropriate MCP server session.
// It uses the session pool for concurrent access.
func (c *Client) CallTool(ctx context.Context, serverName, toolName string, args map[string]any) (*ToolCallResult, error) {
	// Try to acquire a session from the pool.
	sess := c.acquireSession(serverName)
	if sess == nil {
		// Fallback to primary session map.
		c.mu.RLock()
		sess, ok := c.sessions[serverName]
		c.mu.RUnlock()
		if !ok {
			return nil, fmt.Errorf("mcp server %q not connected", serverName)
		}
		return sess.CallTool(ctx, toolName, args)
	}

	result, err := sess.CallTool(ctx, toolName, args)

	// Return session to pool.
	c.releaseSession(serverName, sess)

	return result, err
}

// Close shuts down all MCP server sessions (primary + pool).
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Close pool sessions.
	for name, ch := range c.pool {
		// Drain the pool channel and close each session.
		close(ch)
		for sess := range ch {
			sess.Close()
		}
		delete(c.pool, name)
	}

	// Close primary sessions.
	for name, sess := range c.sessions {
		sess.Close()
		delete(c.sessions, name)
	}

	// Clear caches.
	c.toolCache = make(map[string][]ToolCacheEntry)
}

// SessionNames returns the names of connected sessions.
func (c *Client) SessionNames() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	names := make([]string, 0, len(c.sessions))
	for name := range c.sessions {
		names = append(names, name)
	}
	return names
}

// PoolStats returns the number of available sessions in the pool for each server.
func (c *Client) PoolStats() map[string]int {
	c.mu.RLock()
	defer c.mu.RUnlock()

	stats := make(map[string]int, len(c.pool))
	for name, ch := range c.pool {
		stats[name] = len(ch)
	}
	return stats
}

// CacheStats returns the number of cached tool entries per server.
func (c *Client) CacheStats() map[string]int {
	c.mu.RLock()
	defer c.mu.RUnlock()

	stats := make(map[string]int, len(c.toolCache))
	for name, entries := range c.toolCache {
		stats[name] = len(entries)
	}
	return stats
}

// ---------------------------------------------------------------------------
// MCPToolAdapter bridges MCP tools into Gaia's tool.Tool interface
// ---------------------------------------------------------------------------

// MCPToolAdapter adapts an MCP tool to implement the tool.Tool interface.
type MCPToolAdapter struct {
	serverName   string
	toolName     string
	prefixedName string
	description  string
	inputSchema  map[string]any
	client       *Client
}

// Name implements tool.Tool.
func (a *MCPToolAdapter) Name() string { return a.prefixedName }

// Description implements tool.Tool.
func (a *MCPToolAdapter) Description() string {
	if a.description != "" {
		return a.description
	}
	return fmt.Sprintf("MCP tool: %s/%s", a.serverName, a.toolName)
}

// Definition implements tool.Tool.
func (a *MCPToolAdapter) Definition() model.ToolDef {
	return model.ToolDef{
		Name:        a.prefixedName,
		Description: a.Description(),
		Parameters:  a.inputSchema,
	}
}

// Execute implements tool.Tool.
func (a *MCPToolAdapter) Execute(ctx context.Context, _ state.State, input any) (message.Message, error) {
	// Convert input to map[string]any for MCP.
	args, err := toMap(input)
	if err != nil {
		return message.NewToolMessage("", fmt.Sprintf("error parsing tool arguments: %v", err), true), nil
	}

	result, err := a.client.CallTool(ctx, a.serverName, a.toolName, args)
	if err != nil {
		return message.NewToolMessage("", fmt.Sprintf("MCP tool error: %v", err), true), nil
	}

	// Concatenate content blocks.
	var sb strings.Builder
	for _, c := range result.Content {
		if c.Type == "text" {
			sb.WriteString(c.Text)
		}
	}

	isError := result.IsError
	return message.NewToolMessage("", sb.String(), isError), nil
}

// toMap converts an arbitrary input value to map[string]any.
func toMap(input any) (map[string]any, error) {
	if input == nil {
		return map[string]any{}, nil
	}

	// Fast path: already a map.
	if m, ok := input.(map[string]any); ok {
		return m, nil
	}

	// Slow path: round-trip through JSON.
	data, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("marshal input: %w", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		// Maybe it's a non-object value; wrap it.
		return map[string]any{"input": input}, nil
	}
	return m, nil
}
