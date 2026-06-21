// Package gateway implements the HTTP API server for the Maia agent system.
//
// The gateway exposes a REST API that the Maia frontend connects to via
// a custom MaiaClient (SSE + REST).  Key endpoints (all mounted under
// /api for nginx proxy):
//
//	POST   /api/threads                        — create a new thread
//	GET    /api/threads/search                  — search/list threads
//	GET    /api/threads/{id}                    — get thread
//	DELETE /api/threads/{id}                    — delete thread
//	PATCH  /api/threads/{id}                    — update thread metadata
//	GET    /api/threads/{id}/state              — get thread state
//	POST   /api/threads/{id}/state              — update thread state
//	GET    /api/threads/{id}/history            — get state history
//	POST   /api/threads/{id}/runs              — create run (background)
//	POST   /api/threads/{id}/runs/stream        — create run + SSE stream
//	POST   /api/threads/{id}/runs/wait          — create run + block
//	GET    /api/threads/{id}/runs               — list runs
//	GET    /api/threads/{id}/runs/{runId}       — get run
//	GET    /api/threads/{id}/runs/{runId}/stream — stream existing run
package gateway

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"sync"

	"github.com/alaninnovates/maia/internal/agent"
	"github.com/alaninnovates/maia/internal/agent/state"
	"github.com/alaninnovates/maia/internal/auth"
	"github.com/alaninnovates/maia/internal/channel"
	"github.com/alaninnovates/maia/internal/config"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/journal"
	"github.com/alaninnovates/maia/internal/memory"
	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/mcp"
	"github.com/alaninnovates/maia/internal/model"
	"github.com/alaninnovates/maia/internal/skill"
	"github.com/alaninnovates/maia/internal/subagent"
	"github.com/alaninnovates/maia/internal/tool"
	"github.com/alaninnovates/maia/internal/tool/builtin"
	"github.com/alaninnovates/maia/internal/tracing"
	"github.com/alaninnovates/maia/pkg/types"

	"github.com/skip2/go-qrcode"
)

// runRegistry tracks active runs and their cancel functions so that
// in-progress runs can be cancelled via the API.
type runRegistry struct {
	mu     sync.Mutex
	runs   map[string]context.CancelFunc // runID → cancel
}

// newRunRegistry creates an empty run registry.
func newRunRegistry() *runRegistry {
	return &runRegistry{runs: make(map[string]context.CancelFunc)}
}

// Register stores a cancel function for an active run.
func (r *runRegistry) Register(runID string, cancel context.CancelFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs[runID] = cancel
}

// Cancel cancels and removes a running run. Returns true if the run was found.
func (r *runRegistry) Cancel(runID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	cancel, ok := r.runs[runID]
	if ok {
		cancel()
		delete(r.runs, runID)
	}
	return ok
}

// Unregister removes a run from the registry (called when the run completes).
func (r *runRegistry) Unregister(runID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.runs, runID)
}

// Gateway is the HTTP API server.
type Gateway struct {
	config              config.Config
	provider            model.Provider
	tools               *tool.Registry
	hooks               hook.List
	store               Store
	memoryStore         *memory.Storage
	subExecutor         *subagent.Executor
	mcpClient           *mcp.Client
	sandbox             *builtin.Sandbox
	tokenSigner         *auth.TokenSigner
	userStore           auth.UserStoreInterface
	channels            *channel.Registry
	commandHandler      *channel.CommandHandler
	skillStorage        *skill.Storage
	oidcManager         *auth.OIDCManager
	channelMappingStore channel.MappingStore
	channelConnStore    channel.ConnectionStore
	channelOAuthStore   channel.OAuthStateStore
	tracer              *tracing.Tracer
	csrfSecret          string // 32-byte hex secret for CSRF token generation
	activeRuns          *runRegistry
	mux                 *http.ServeMux
}

// Store is the interface for thread persistence.  For the MVP, this is backed
// by SQLite.  The interface is small so that future backends (Postgres, etc.)
// can be swapped in without touching the gateway.
type Store interface {
	// CreateThread creates a new thread and returns its metadata.
	// If threadID is non-empty, it is used as the thread's ID; otherwise a
	// unique ID is generated automatically.
	CreateThread(ctx context.Context, userID string, metadata map[string]any, threadID ...string) (ThreadMeta, error)

	// GetThread returns the thread state and metadata.
	GetThread(ctx context.Context, threadID string) (ThreadMeta, state.State, error)

	// UpdateThread persists the thread state.
	UpdateThread(ctx context.Context, threadID string, s state.State) error

	// UpdateThreadMeta updates thread metadata (e.g. rename).
	UpdateThreadMeta(ctx context.Context, threadID string, metadata map[string]any) error

	// SearchThreads returns threads matching the query.
	SearchThreads(ctx context.Context, userID string, query ThreadSearchQuery) ([]ThreadMeta, error)

	// DeleteThread removes a thread.
	DeleteThread(ctx context.Context, threadID string) error

	// ListRuns returns runs for a thread.
	ListRuns(ctx context.Context, threadID string) ([]RunMeta, error)

	// CreateRun records a new run.
	CreateRun(ctx context.Context, threadID string, runID string, metadata map[string]any) error

	// UpdateRunStatus updates the status of a run.
	UpdateRunStatus(ctx context.Context, runID string, status string) error

	// SaveCheckpoint persists a state snapshot for the thread.
	// parentID is the checkpoint ID of the previous state (empty for the first).
	SaveCheckpoint(ctx context.Context, threadID string, s state.State, parentID string) (string, error)

	// ListCheckpoints returns checkpoints for a thread, newest first.
	ListCheckpoints(ctx context.Context, threadID string, limit int) ([]Checkpoint, error)

	// GetCheckpoint returns a specific checkpoint by ID.
	GetCheckpoint(ctx context.Context, checkpointID string) (*Checkpoint, error)

	// GetLatestCheckpointID returns the most recent checkpoint ID for a thread.
	GetLatestCheckpointID(ctx context.Context, threadID string) (string, error)

	// GetCheckpointBeforeMessage finds the checkpoint before a given message.
	GetCheckpointBeforeMessage(ctx context.Context, threadID string, messageID string) (*Checkpoint, error)

	// DeleteCheckpointsAfter removes checkpoints created at or after a time.
	DeleteCheckpointsAfter(ctx context.Context, threadID string, after time.Time) error

	// DB returns the underlying *sql.DB for direct access (e.g. journal flushing).
	DB() *sql.DB

	// SaveFeedback upserts feedback for a run. Returns the feedback ID.
	SaveFeedback(ctx context.Context, threadID, runID, userID string, rating int, comment string) (string, error)

	// GetFeedback returns feedback for a run.
	GetFeedback(ctx context.Context, threadID, runID string) (*FeedbackRecord, error)

	// DeleteFeedback removes feedback for a run.
	DeleteFeedback(ctx context.Context, threadID, runID, userID string) error
}

// ThreadMeta is the metadata for a thread listing.
type ThreadMeta struct {
	ID        string         `json:"thread_id"`
	Title     string         `json:"title"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	Metadata  map[string]any `json:"metadata"`
	Status    string         `json:"status"`
}

// Checkpoint is a snapshot of thread state at a point in time.
type Checkpoint struct {
	ID         string         `json:"checkpoint_id"`
	ThreadID   string         `json:"thread_id"`
	ParentID   string         `json:"parent_checkpoint_id,omitempty"`
	State      state.State    `json:"state"`
	CreatedAt  time.Time      `json:"created_at"`
}

// ThreadSearchQuery represents query parameters for thread search.
type ThreadSearchQuery struct {
	Limit     int            `json:"limit"`
	Offset    int            `json:"offset"`
	SortBy    string         `json:"sort_by"`
	SortOrder string         `json:"sort_order"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

// RunMeta is the metadata for a run.
type RunMeta struct {
	RunID       string         `json:"run_id"`
	ThreadID    string         `json:"thread_id"`
	AssistantID string         `json:"assistant_id"`
	Status      string         `json:"status"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
	Metadata    map[string]any `json:"metadata"`
}

// FeedbackRecord is a user feedback entry for a run.
type FeedbackRecord struct {
	FeedbackID string    `json:"feedback_id"`
	RunID      string    `json:"run_id"`
	ThreadID   string    `json:"thread_id"`
	UserID     string    `json:"user_id"`
	Rating     int       `json:"rating"`
	Comment    string    `json:"comment,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// New creates a new Gateway.
func New(cfg config.Config, provider model.Provider, tools *tool.Registry, hooks hook.List, store Store, memStore *memory.Storage, subExec *subagent.Executor, mcpClient *mcp.Client, sandbox *builtin.Sandbox, tokenSigner *auth.TokenSigner, userStore auth.UserStoreInterface, skillStor *skill.Storage, oidcMgr *auth.OIDCManager) *Gateway {
	gw := &Gateway{
		config:      cfg,
		provider:    provider,
		tools:       tools,
		hooks:       hooks,
		store:       store,
		memoryStore: memStore,
		subExecutor: subExec,
		mcpClient:   mcpClient,
		sandbox:     sandbox,
		tokenSigner: tokenSigner,
		userStore:   userStore,
		channels:       channel.NewRegistry(),
		commandHandler:  nil, // set below after channels is populated
		skillStorage:   skillStor,
		oidcManager:  oidcMgr,
		csrfSecret:   auth.GenerateSecret(),
		activeRuns:   newRunRegistry(),
		mux:          http.NewServeMux(),
	}
	gw.commandHandler = channel.NewCommandHandler(gw.channels)
	gw.registerRoutes()
	return gw
}

// SetChannels replaces the internal channel registry with the given one.
// This should be called after New() and before Serve() when channels are
// registered in main.go.  If not called, the gateway uses an empty registry.
func (gw *Gateway) SetChannels(registry *channel.Registry) {
	gw.channels = registry
	gw.commandHandler = channel.NewCommandHandler(gw.channels)
}

// SetChannelStores configures the channel persistence stores.  This should
// be called after New() if channel persistence is desired.  If not called,
// channel endpoints return 503.
func (gw *Gateway) SetChannelStores(mapping channel.MappingStore, conn channel.ConnectionStore, oauth channel.OAuthStateStore) {
	gw.channelMappingStore = mapping
	gw.channelConnStore = conn
	gw.channelOAuthStore = oauth
}

// Handler returns the HTTP handler for the gateway with CORS and CSRF support.
func (gw *Gateway) Handler() http.Handler {
	var h http.Handler = gw.mux
	h = gw.traceMiddleware(h)
	h = gw.csrfMiddleware(h)
	h = gw.corsMiddleware(h)
	return h
}

// traceMiddleware creates a span for each HTTP request when tracing is enabled.
func (gw *Gateway) traceMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gw.tracer == nil || !gw.tracer.Enabled() {
			next.ServeHTTP(w, r)
			return
		}

		ctx, span := gw.tracer.Start(r.Context(), "http "+r.Method+" "+r.URL.Path,
			tracing.WithKind(tracing.KindServer),
			tracing.WithAttributes(
				tracing.String("http.method", r.Method),
				tracing.String("http.url", r.URL.String()),
				tracing.String("http.host", r.Host),
			),
		)
		defer span.End()

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// ---------------------------------------------------------------------------
// CORS
// ---------------------------------------------------------------------------

// corsMiddleware adds CORS headers for browser requests from the Next.js
// frontend (typically served on a different port during development).
func (gw *Gateway) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "" {
			origin = "*"
		}

		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-CSRF-Token, Accept, Last-Event-ID")
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Set("Access-Control-Max-Age", "86400")

		// Preflight request.
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------------------
// CSRF Protection (Double-Submit Cookie Pattern)
// ---------------------------------------------------------------------------

// csrfMiddleware implements the double-submit cookie pattern for CSRF
// protection.  On any request, it sets a csrf_token cookie.  On
// state-changing requests (POST, PUT, PATCH, DELETE), it validates that the
// X-CSRF-Token header matches the cookie value.
//
// Exempt paths:
//   - GET/HEAD/OPTIONS (safe methods)
//   - /api/auth/login, /api/auth/register, /api/auth/logout (no session yet or
//     session-ending)
//   - /api/auth/oidc/callback (redirect from IdP, no custom headers)
//   - /api/channels/*/webhook (server-to-server, no browser session)
func (gw *Gateway) csrfMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Always set the CSRF cookie so the frontend has a token to send back.
		csrfToken := gw.generateCSRFToken(r)
		http.SetCookie(w, &http.Cookie{
			Name:     "csrf_token",
			Value:    csrfToken,
			Path:     "/",
			HttpOnly: false, // Frontend JS must read this
			Secure:   true,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   86400,
		})

		// Only validate on state-changing methods.
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}

		// Exempt auth endpoints (login/register/initialize have no session yet;
		// logout clears the session).
		if strings.HasPrefix(r.URL.Path, "/api/auth/login") ||
			strings.HasPrefix(r.URL.Path, "/api/auth/register") ||
			strings.HasPrefix(r.URL.Path, "/api/auth/logout") ||
			strings.HasPrefix(r.URL.Path, "/api/auth/initialize") {
			next.ServeHTTP(w, r)
			return
		}

		// Exempt OIDC callback (browser redirect, cannot send custom headers).
		if strings.HasPrefix(r.URL.Path, "/api/auth/oidc/callback") {
			next.ServeHTTP(w, r)
			return
		}

		// Exempt channel webhooks (server-to-server, no browser session).
		if strings.Contains(r.URL.Path, "/webhook") {
			next.ServeHTTP(w, r)
			return
		}

		// Exempt when auth is disabled (local dev mode).
		if !gw.config.Auth.Enabled {
			next.ServeHTTP(w, r)
			return
		}

		// If the request is not authenticated, let it through — the handler
		// will return 401.  There's no point validating CSRF for anonymous
		// requests (they can't do anything meaningful).
		if gw.authenticate(r) == "" {
			next.ServeHTTP(w, r)
			return
		}

		// Validate: X-CSRF-Token header must match the cookie.
		cookieToken, err := r.Cookie("csrf_token")
		if err != nil {
			http.Error(w, "CSRF token missing from cookie", http.StatusForbidden)
			return
		}

		headerToken := r.Header.Get("X-CSRF-Token")
		if headerToken == "" {
			http.Error(w, "CSRF token missing from header", http.StatusForbidden)
			return
		}

		if !csrfTokenEqual(cookieToken.Value, headerToken) {
			http.Error(w, "CSRF token mismatch", http.StatusForbidden)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// generateCSRFToken creates a deterministic CSRF token derived from the
// gateway's secret and the user's session (if authenticated).  This ensures
// each user gets a unique token that cannot be guessed by an attacker.
func (gw *Gateway) generateCSRFToken(r *http.Request) string {
	// Include the user's identity if authenticated so tokens are per-user.
	userID := gw.authenticate(r)
	if userID == "" {
		userID = "anonymous"
	}
	return auth.GenerateCSRFToken(gw.csrfSecret, userID)
}

// csrfTokenEqual does a constant-time comparison of two CSRF tokens.
func csrfTokenEqual(a, b string) bool {
	return hmac.Equal([]byte(a), []byte(b))
}

// ---------------------------------------------------------------------------
// Routes
// ---------------------------------------------------------------------------

func (gw *Gateway) registerRoutes() {
	// Health endpoint.
	gw.mux.HandleFunc("GET /api/health", gw.handleHealth)

	// Thread endpoints — REST API.
	gw.mux.HandleFunc("POST /api/threads", gw.handleCreateThread)
	gw.mux.HandleFunc("POST /api/threads/search", gw.handleSearchThreads)
	gw.mux.HandleFunc("GET /api/threads/search", gw.handleSearchThreads)
	gw.mux.HandleFunc("GET /api/threads/{threadID}", gw.handleGetThread)
	gw.mux.HandleFunc("DELETE /api/threads/{threadID}", gw.handleDeleteThread)
	gw.mux.HandleFunc("PATCH /api/threads/{threadID}", gw.handleUpdateThread)

	// Thread state endpoints.
	gw.mux.HandleFunc("GET /api/threads/{threadID}/state", gw.handleGetThreadState)
	gw.mux.HandleFunc("POST /api/threads/{threadID}/state", gw.handleUpdateThreadState)
	gw.mux.HandleFunc("GET /api/threads/{threadID}/history", gw.handleGetThreadHistory)
	gw.mux.HandleFunc("POST /api/threads/{threadID}/history", gw.handleGetThreadHistory)

	// Run endpoints.
	gw.mux.HandleFunc("POST /api/threads/{threadID}/runs/stream", gw.handleStreamRun)
	gw.mux.HandleFunc("POST /api/threads/{threadID}/runs/wait", gw.handleWaitRun)
	gw.mux.HandleFunc("POST /api/threads/{threadID}/runs", gw.handleCreateRun)
	gw.mux.HandleFunc("GET /api/threads/{threadID}/runs", gw.handleListRuns)
	gw.mux.HandleFunc("GET /api/threads/{threadID}/runs/{runID}", gw.handleGetRun)
	gw.mux.HandleFunc("GET /api/threads/{threadID}/runs/{runID}/stream", gw.handleStreamExistingRun)
	gw.mux.HandleFunc("POST /api/threads/{threadID}/runs/{runID}/stream", gw.handleStreamExistingRun)
	gw.mux.HandleFunc("POST /api/threads/{threadID}/runs/{runID}/cancel", gw.handleCancelRun)

	// Direct REST endpoints used by the frontend.
	gw.mux.HandleFunc("GET /api/threads/{threadID}/runs/{runID}/messages", gw.handleRunMessages)
	gw.mux.HandleFunc("GET /api/threads/{threadID}/token-usage", gw.handleTokenUsage)
	gw.mux.HandleFunc("POST /api/threads/{threadID}/runs/regenerate/prepare", gw.handleRegeneratePrepare)
	gw.mux.HandleFunc("POST /api/threads/{threadID}/suggestions", gw.handleSuggestions)

	// Frontend-specific stubs.
	gw.mux.HandleFunc("GET /api/v1/auth/me", gw.handleAuthMe)
	gw.mux.HandleFunc("GET /api/channels/providers", gw.handleChannelProviders)
	gw.mux.HandleFunc("GET /api/suggestions/config", gw.handleSuggestionsConfig)

	// Skill CRUD endpoints.
	gw.mux.HandleFunc("GET /api/skills", gw.handleListSkills)
	gw.mux.HandleFunc("GET /api/skills/{name}", gw.handleGetSkill)
	gw.mux.HandleFunc("POST /api/skills", gw.handleCreateSkill)
	gw.mux.HandleFunc("PUT /api/skills/{name}", gw.handleUpdateSkill)
	gw.mux.HandleFunc("DELETE /api/skills/{name}", gw.handleDeleteSkill)
	gw.mux.HandleFunc("GET /api/skills/{name}/history", gw.handleSkillHistory)
	gw.mux.HandleFunc("POST /api/skills/{name}/rollback", gw.handleSkillRollback)

	// Memory CRUD endpoints.
	gw.mux.HandleFunc("GET /api/memory", gw.handleGetMemory)
	gw.mux.HandleFunc("DELETE /api/memory", gw.handleClearMemory)
	gw.mux.HandleFunc("POST /api/memory/facts", gw.handleCreateFact)
	gw.mux.HandleFunc("DELETE /api/memory/facts/{factID}", gw.handleDeleteFact)
	gw.mux.HandleFunc("PATCH /api/memory/facts/{factID}", gw.handleUpdateFact)

	// Artifact endpoints — serve files presented by the agent.
	gw.mux.HandleFunc("GET /api/threads/{threadID}/artifacts/{path...}", gw.handleGetArtifact)

	// Model listing endpoint.
	gw.mux.HandleFunc("GET /api/models", gw.handleListModels)

	// MCP configuration endpoint.
	gw.mux.HandleFunc("GET /api/mcp/config", gw.handleGetMCPConfig)

	// Feedback endpoints.
	gw.mux.HandleFunc("PUT /api/threads/{threadID}/runs/{runID}/feedback", gw.handleUpsertFeedback)
	gw.mux.HandleFunc("DELETE /api/threads/{threadID}/runs/{runID}/feedback", gw.handleDeleteFeedback)

	// Auth endpoints.
	gw.mux.HandleFunc("POST /api/auth/login", gw.handleLogin)
	gw.mux.HandleFunc("POST /api/auth/register", gw.handleRegister)
	gw.mux.HandleFunc("POST /api/auth/logout", gw.handleLogout)
	gw.mux.HandleFunc("POST /api/auth/change-password", gw.handleChangePassword)
	gw.mux.HandleFunc("GET /api/auth/setup-status", gw.handleSetupStatus)
	gw.mux.HandleFunc("POST /api/auth/initialize", gw.handleInitialize)

	// OIDC endpoints.
	gw.mux.HandleFunc("GET /api/auth/oidc/providers", gw.handleOIDCProviders)
	gw.mux.HandleFunc("GET /api/auth/oidc/{providerID}/login", gw.handleOIDCLogin)
	gw.mux.HandleFunc("GET /api/auth/oidc/callback", gw.handleOIDCCallback)

	// Channel endpoints.
	gw.mux.HandleFunc("POST /api/channels/{channelName}/webhook", gw.handleChannelWebhook)
	gw.mux.HandleFunc("GET /api/channels/{channelName}/webhook", gw.handleChannelWebhook)
	gw.mux.HandleFunc("GET /api/channels/{channelName}/qr", gw.handleChannelQRCode)
	gw.mux.HandleFunc("GET /api/channels", gw.handleListChannels)
	gw.mux.HandleFunc("GET /api/channels/connections", gw.handleListChannelConnections)
	gw.mux.HandleFunc("DELETE /api/channels/connections/{connectionID}", gw.handleDisconnectChannelConnection)
	gw.mux.HandleFunc("POST /api/channels/{provider}/connect", gw.handleConnectChannel)
	gw.mux.HandleFunc("GET /api/channels/mappings", gw.handleListChannelMappings)

	// Legacy endpoints (kept for backward compatibility during transition).
	gw.mux.HandleFunc("GET /api/threads", gw.handleSearchThreads)
}

// ---------------------------------------------------------------------------
// Handlers: Health
// ---------------------------------------------------------------------------

// handleHealth returns the gateway health status.
func (gw *Gateway) handleHealth(w http.ResponseWriter, r *http.Request) {
	// Check database connectivity.
	dbStatus := "ok"
	if db := gw.store.DB(); db != nil {
		if err := db.PingContext(r.Context()); err != nil {
			dbStatus = "error"
		}
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"database": dbStatus,
	})
}

// ---------------------------------------------------------------------------
// Handlers: Threads
// ---------------------------------------------------------------------------

func (gw *Gateway) handleCreateThread(w http.ResponseWriter, r *http.Request) {
	userID := gw.authenticate(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	// Parse optional request body for metadata.
	var req struct {
		Metadata map[string]any `json:"metadata"`
		ThreadID string         `json:"thread_id"`
	}
	if r.Body != nil && r.ContentLength > 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			// Body is optional; ignore decode errors.
			req.Metadata = nil
		}
	}

	var createOpts []string
	if req.ThreadID != "" {
		createOpts = append(createOpts, req.ThreadID)
	}
	meta, err := gw.store.CreateThread(r.Context(), userID, req.Metadata, createOpts...)
	if err != nil {
		slog.Error("create thread", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	// Return thread in the API response format.
	thread := APIThread{
		ThreadID:   meta.ID,
		CreatedAt:  meta.CreatedAt.UTC().Format("2006-01-02T15:04:05.000Z"),
		UpdatedAt:  meta.UpdatedAt.UTC().Format("2006-01-02T15:04:05.000Z"),
		Metadata:   meta.Metadata,
		Status:     "idle",
		Values:     APIThreadValues{Messages: []APIMessage{}, Todos: []any{}},
		Interrupts: map[string]any{},
	}

	gw.writeJSON(w, http.StatusCreated, thread)
}

func (gw *Gateway) handleSearchThreads(w http.ResponseWriter, r *http.Request) {
	userID := gw.authenticate(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	query := ThreadSearchQuery{
		Limit:     10,
		Offset:    0,
		SortBy:    "updated_at",
		SortOrder: "desc",
	}

	// Parse query parameters.
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			query.Limit = n
		}
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			query.Offset = n
		}
	}
	if v := r.URL.Query().Get("sort_by"); v != "" {
		query.SortBy = v
	}
	if v := r.URL.Query().Get("sort_order"); v != "" {
		query.SortOrder = v
	}

	// For POST /threads/search, parse body.
	if r.Method == http.MethodPost {
		var body struct {
			Limit     int            `json:"limit"`
			Offset    int            `json:"offset"`
			SortBy    string         `json:"sortBy"`
			SortOrder string         `json:"sortOrder"`
			Metadata  map[string]any `json:"metadata"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
			if body.Limit > 0 {
				query.Limit = body.Limit
			}
			if body.Offset >= 0 {
				query.Offset = body.Offset
			}
			if body.SortBy != "" {
				query.SortBy = body.SortBy
			}
			if body.SortOrder != "" {
				query.SortOrder = body.SortOrder
			}
			query.Metadata = body.Metadata
		}
	}

	threads, err := gw.store.SearchThreads(r.Context(), userID, query)
	if err != nil {
		slog.Error("search threads", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	// Convert to API Thread format.
	var result []APIThread
	for _, meta := range threads {
		// Load state for each thread to populate values.
		_, s, err := gw.store.GetThread(r.Context(), meta.ID)
		if err != nil {
			slog.Error("get thread for search", "error", err, "thread_id", meta.ID)
			continue
		}
		result = append(result, stateToAPIThread(meta, s))
	}
	if result == nil {
		result = []APIThread{}
	}

	gw.writeJSON(w, http.StatusOK, result)
}

func (gw *Gateway) handleGetThread(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")
	meta, s, err := gw.store.GetThread(r.Context(), threadID)
	if err != nil {
		slog.Error("get thread", "error", err)
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	gw.writeJSON(w, http.StatusOK, stateToAPIThread(meta, s))
}

func (gw *Gateway) handleDeleteThread(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")
	if err := gw.store.DeleteThread(r.Context(), threadID); err != nil {
		slog.Error("delete thread", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (gw *Gateway) handleUpdateThread(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")

	var req struct {
		Metadata map[string]any `json:"metadata"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if err := gw.store.UpdateThreadMeta(r.Context(), threadID, req.Metadata); err != nil {
		slog.Error("update thread meta", "error", err, "thread_id", threadID)
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	// Return updated thread.
	meta, s, err := gw.store.GetThread(r.Context(), threadID)
	if err != nil {
		slog.Error("get thread after update", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	gw.writeJSON(w, http.StatusOK, stateToAPIThread(meta, s))
}

// ---------------------------------------------------------------------------
// Handlers: Thread State
// ---------------------------------------------------------------------------

func (gw *Gateway) handleGetThreadState(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")
	meta, s, err := gw.store.GetThread(r.Context(), threadID)
	if err != nil {
		slog.Error("get thread state", "error", err)
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	gw.writeJSON(w, http.StatusOK, stateToAPIThreadState(meta, s))
}

func (gw *Gateway) handleUpdateThreadState(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")

	var req struct {
		Values      map[string]any `json:"values"`
		CheckpointID string        `json:"checkpoint_id,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	// If checkpoint_id is provided, restore state from that checkpoint.
	if req.CheckpointID != "" {
		cp, err := gw.store.GetCheckpoint(r.Context(), req.CheckpointID)
		if err != nil {
			slog.Error("get checkpoint for restore", "error", err, "checkpoint_id", req.CheckpointID)
			http.Error(w, "checkpoint not found", http.StatusNotFound)
			return
		}
		if cp == nil {
			http.Error(w, "checkpoint not found", http.StatusNotFound)
			return
		}
		// Restore the thread to the checkpoint state.
		if err := gw.store.UpdateThread(r.Context(), threadID, cp.State); err != nil {
			slog.Error("restore thread from checkpoint", "error", err, "thread_id", threadID)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		meta, s, _ := gw.store.GetThread(r.Context(), threadID)
		gw.writeJSON(w, http.StatusOK, stateToAPIThread(meta, s))
		return
	}

	// Load current state and apply updates.
	meta, s, err := gw.store.GetThread(r.Context(), threadID)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	_ = meta

	// Handle title update.
	if title, ok := req.Values["title"].(string); ok && title != "" {
		s = s.Apply(state.StateUpdate{Title: title})
	}

	// Handle message updates.
	if msgs, ok := req.Values["messages"].([]any); ok {
		var updateMsgs []message.Message
		for _, raw := range msgs {
			msgBytes, err := json.Marshal(raw)
			if err != nil {
				continue
			}
			var apiMsg APIMessage
			if err := json.Unmarshal(msgBytes, &apiMsg); err != nil {
				continue
			}
			updateMsgs = append(updateMsgs, apiMessageToState(apiMsg))
		}
		if len(updateMsgs) > 0 {
			s = s.Apply(state.StateUpdate{Messages: updateMsgs})
		}
	}

	// Handle todo updates.
	if todosRaw, ok := req.Values["todos"].([]any); ok {
		var todos []state.TodoItem
		for _, raw := range todosRaw {
			b, err := json.Marshal(raw)
			if err != nil {
				continue
			}
			var t state.TodoItem
			if err := json.Unmarshal(b, &t); err != nil {
				continue
			}
			todos = append(todos, t)
		}
		if todos != nil {
			s = s.Apply(state.StateUpdate{Todos: todos})
		}
	}

	if err := gw.store.UpdateThread(r.Context(), threadID, s); err != nil {
		slog.Error("update thread state", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"configurable": map[string]any{
			"thread_id": threadID,
		},
	})
}

func (gw *Gateway) handleGetThreadHistory(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")

	limit := 10
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}

	// Fetch checkpoints from the database.
	checkpoints, err := gw.store.ListCheckpoints(r.Context(), threadID, limit)
	if err != nil {
		slog.Error("list checkpoints", "error", err, "thread_id", threadID)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	// If no checkpoints exist yet, return the current state as a single snapshot.
	if len(checkpoints) == 0 {
		meta, s, err := gw.store.GetThread(r.Context(), threadID)
		if err != nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		gw.writeJSON(w, http.StatusOK, []APIThreadState{stateToAPIThreadState(meta, s)})
		return
	}

	// Convert checkpoints to APIThreadState.
	history := make([]APIThreadState, 0, len(checkpoints))
	for _, cp := range checkpoints {
		parentCheckpoint := &APICheckpoint{}
		if cp.ParentID != "" {
			parentCheckpoint = &APICheckpoint{
				ThreadID:     cp.ThreadID,
				CheckpointNS: "",
				CheckpointID: cp.ParentID,
			}
		}
		history = append(history, APIThreadState{
			Values: APIThreadValues{
				Messages:  messagesToAPI(cp.State.Messages),
				Title:     cp.State.Title,
				Artifacts: cp.State.Artifacts,
				Todos:     todosToAPI(cp.State.Todos),
			},
			Checkpoint: APICheckpoint{
				ThreadID:     cp.ThreadID,
				CheckpointNS: "",
				CheckpointID: cp.ID,
			},
			CreatedAt:       cp.CreatedAt.Format(time.RFC3339),
			ParentCheckpoint: parentCheckpoint,
		})
	}

	gw.writeJSON(w, http.StatusOK, history)
}

// ---------------------------------------------------------------------------
// Handlers: Runs
// ---------------------------------------------------------------------------

// runCreateRequest is the RunsCreatePayload for the stream endpoint.
type runCreateRequest struct {
	Input             map[string]any  `json:"input"`
	Command           any             `json:"command,omitempty"`
	Config            map[string]any  `json:"config,omitempty"`
	Context           map[string]any  `json:"context,omitempty"`
	Metadata          map[string]any  `json:"metadata,omitempty"`
	AssistantID       string          `json:"assistant_id"`
	StreamMode        any             `json:"stream_mode,omitempty"`
	StreamSubgraphs   bool            `json:"stream_subgraphs,omitempty"`
	StreamResumable   bool            `json:"stream_resumable,omitempty"`
	Checkpoint        *apiCheckpointReq `json:"checkpoint,omitempty"`
	CheckpointID      string          `json:"checkpoint_id,omitempty"`
	MultitaskStrategy string          `json:"multitask_strategy,omitempty"`
	OnDisconnect      string          `json:"on_disconnect,omitempty"`
	OnCompletion      string          `json:"on_completion,omitempty"`
	Durability        string          `json:"durability,omitempty"`
	InterruptBefore   any             `json:"interrupt_before,omitempty"`
	InterruptAfter    any             `json:"interrupt_after,omitempty"`
	Webhook           string          `json:"webhook,omitempty"`
	IfNotExists       string          `json:"if_not_exists,omitempty"`
}

type apiCheckpointReq struct {
	CheckpointNS string         `json:"checkpoint_ns"`
	CheckpointID string         `json:"checkpoint_id"`
	CheckpointMap map[string]any `json:"checkpoint_map,omitempty"`
}

func (gw *Gateway) handleCreateRun(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")
	userID := gw.authenticate(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var req runCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	// Execute synchronously and return the result.
	result, runID, err := gw.executeRun(r, threadID, &req)
	if err != nil {
		slog.Error("agent run", "error", err, "thread_id", threadID)
		http.Error(w, "agent error", http.StatusInternalServerError)
		return
	}

	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	run := APIRun{
		RunID:       runID,
		ThreadID:    threadID,
		AssistantID: req.AssistantID,
		CreatedAt:   now,
		UpdatedAt:   now,
		Status:      "success",
		Metadata:    req.Metadata,
	}

	// Also return the final state values.
	meta, finalState, _ := gw.store.GetThread(r.Context(), threadID)
	_ = meta
	_ = result
	_ = finalState

	gw.writeJSON(w, http.StatusOK, run)
}

func (gw *Gateway) handleWaitRun(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")
	userID := gw.authenticate(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var req runCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	result, _, err := gw.executeRun(r, threadID, &req)
	if err != nil {
		slog.Error("agent wait run", "error", err, "thread_id", threadID)
		http.Error(w, "agent error", http.StatusInternalServerError)
		return
	}

	// Return the final state values.
	gw.writeJSON(w, http.StatusOK, map[string]any{
		"messages":  messagesToAPI(result.Messages),
		"title":     result.Title,
		"artifacts": result.Artifacts,
		"todos":     todosToAPI(result.Todos),
	})
}

func (gw *Gateway) handleStreamRun(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")
	userID := gw.authenticate(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var req runCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	// Load existing thread state.
	_, s, err := gw.store.GetThread(r.Context(), threadID)
	if err != nil {
		slog.Error("get thread for run", "error", err, "thread_id", threadID)
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	// Parse incoming messages from the input.
	s = gw.applyInput(s, &req)

	// Create agent.
	agentCfg := agent.Config{
		MaxIterations: gw.config.Agent.MaxIterations,
		SystemPrompt:  gw.config.Agent.SystemPrompt,
	}
	a := agent.New(gw.provider, gw.tools, gw.hooks, agentCfg)
	a.SetSubagentExecutor(gw.subExecutor)

	// Generate run ID and create journal.
	runID := fmt.Sprintf("run-%d", time.Now().UnixNano())
	j := journal.New(threadID, runID)
	j.Record(journal.EventTypeRunStart, journal.CategoryTrace,
		map[string]any{"chain": "agent"}, nil)
	streamCtx := journal.WithJournal(r.Context(), j)

	// Create a cancellable context so the run can be cancelled via API.
	runCtx, runCancel := context.WithCancel(streamCtx)
	gw.activeRuns.Register(runID, runCancel)
	defer func() {
		gw.activeRuns.Unregister(runID)
		runCancel()
	}()

	// Record the run.
	if err := gw.store.CreateRun(r.Context(), threadID, runID, req.Metadata); err != nil {
		slog.Error("create run record", "error", err)
	}

	// Set up SSE streaming.
	flusher, canFlush := w.(http.Flusher)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	// The Maia API includes Content-Location with the run URL.
	w.Header().Set("Content-Location", fmt.Sprintf("/api/threads/%s/runs/%s", threadID, runID))

	ch, err := a.Stream(runCtx, s)
	if err != nil {
		slog.Error("agent stream start", "error", err, "thread_id", threadID)
		http.Error(w, "stream error", http.StatusInternalServerError)
		return
	}

	// Emit the initial "metadata" event.  The MaiaClient's useMaiaStream hook
	// uses this to extract run_id and thread_id.  Without it, the frontend
	// cannot correlate the stream with its thread.
	flusher, _ = w.(http.Flusher)
	gw.writeSSE(w, "metadata", map[string]any{
		"run_id":    runID,
		"thread_id": threadID,
	}, 0)
	if canFlush {
		flusher.Flush()
	}

	// Track streaming AI message content so we can emit partial messages.
	var streamContent string
	var streamToolCalls []APIToolCall
	streamMsgID := message.GenerateID("asst")

	eventID := 0
	for evt := range ch {
		eventID++

		switch evt.Type {
		case agent.StreamEventContent:
			// Accumulate content for the partial AI message.
			streamContent += evt.Delta

			// Emit "messages/partial" event with the partial AI message.
			// The useStream hook accumulates these to build the live message.
			partialMsg := APIMessage{
				Type: "ai",
				ID:   streamMsgID,
				Content: []any{
					map[string]any{
						"type": "text",
						"text": streamContent,
					},
				},
			}
			if len(streamToolCalls) > 0 {
				partialMsg.ToolCalls = streamToolCalls
			}
			gw.writeSSE(w, "messages/partial", partialMsg, eventID)

		case agent.StreamEventDone:
			// The model response is complete. Emit a "messages/complete" event.
			completeMsg := APIMessage{
				Type: "ai",
				ID:   streamMsgID,
			}
			if streamContent != "" {
				completeMsg.Content = streamContent
			} else {
				completeMsg.Content = ""
			}
			if len(streamToolCalls) > 0 {
				completeMsg.ToolCalls = streamToolCalls
			}
			gw.writeSSE(w, "messages/complete", completeMsg, eventID)

			// Reset for next iteration.
			streamContent = ""
			streamToolCalls = nil
			streamMsgID = message.GenerateID("asst")

		case agent.StreamEventFinal:
			// Persist the final state.
			if err := gw.store.UpdateThread(r.Context(), threadID, evt.State); err != nil {
				slog.Error("update thread after stream", "error", err, "thread_id", threadID)
			}
			// Save a checkpoint so we can rewind to this state.
			parentID, _ := gw.store.GetLatestCheckpointID(r.Context(), threadID)
			if ckptID, err := gw.store.SaveCheckpoint(r.Context(), threadID, evt.State, parentID); err != nil {
				slog.Warn("save checkpoint", "error", err, "thread_id", threadID)
			} else {
				slog.Debug("checkpoint saved", "thread_id", threadID, "checkpoint_id", ckptID)
			}
			// Update run status.
			if err := gw.store.UpdateRunStatus(r.Context(), runID, "success"); err != nil {
				slog.Error("update run status", "error", err, "run_id", runID)
			}

			// Emit "values" event with complete state.
			gw.writeSSE(w, "values", map[string]any{
				"messages":  messagesToAPI(evt.State.Messages),
				"title":     evt.State.Title,
				"artifacts": evt.State.Artifacts,
				"todos":     todosToAPI(evt.State.Todos),
			}, eventID)

			// Also emit "updates" event for title/artifact changes.
			if evt.State.Title != "" {
				gw.writeSSE(w, "updates", map[string]any{
					"lead_agent": map[string]any{
						"title": evt.State.Title,
					},
				}, eventID+1)
				eventID++
			}

		case agent.StreamEventError:
			errMsg := "unknown error"
			if evt.Err != nil {
				errMsg = evt.Err.Error()
			}
			gw.writeSSE(w, "error", map[string]any{
				"message": errMsg,
			}, eventID)
			if err := gw.store.UpdateRunStatus(r.Context(), runID, "error"); err != nil {
				slog.Error("update run status", "error", err, "run_id", runID)
			}
		}

		if canFlush {
			flusher.Flush()
		}
	}

	// Send "end" event to signal stream completion.
	eventID++
	gw.writeSSE(w, "end", nil, eventID)
	if canFlush {
		flusher.Flush()
	}
}

func (gw *Gateway) handleListRuns(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")
	runs, err := gw.store.ListRuns(r.Context(), threadID)
	if err != nil {
		slog.Error("list runs", "error", err, "thread_id", threadID)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	var result []APIRun
	for _, rm := range runs {
		result = append(result, APIRun{
			RunID:       rm.RunID,
			ThreadID:    rm.ThreadID,
			AssistantID: rm.AssistantID,
			CreatedAt:   rm.CreatedAt.UTC().Format("2006-01-02T15:04:05.000Z"),
			UpdatedAt:   rm.UpdatedAt.UTC().Format("2006-01-02T15:04:05.000Z"),
			Status:      rm.Status,
			Metadata:    rm.Metadata,
		})
	}
	if result == nil {
		result = []APIRun{}
	}

	gw.writeJSON(w, http.StatusOK, result)
}

func (gw *Gateway) handleGetRun(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")
	runID := r.PathValue("runID")

	runs, err := gw.store.ListRuns(r.Context(), threadID)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	for _, rm := range runs {
		if rm.RunID == runID {
			gw.writeJSON(w, http.StatusOK, APIRun{
				RunID:       rm.RunID,
				ThreadID:    rm.ThreadID,
				AssistantID: rm.AssistantID,
				CreatedAt:   rm.CreatedAt.UTC().Format("2006-01-02T15:04:05.000Z"),
				UpdatedAt:   rm.UpdatedAt.UTC().Format("2006-01-02T15:04:05.000Z"),
				Status:      rm.Status,
				Metadata:    rm.Metadata,
			})
			return
		}
	}

	http.Error(w, "not found", http.StatusNotFound)
}

func (gw *Gateway) handleStreamExistingRun(w http.ResponseWriter, r *http.Request) {
	// For the MVP, existing runs can't be re-streamed because we don't
	// persist intermediate events. Return a 409 (matching the Python backend).
	threadID := r.PathValue("threadID")
	runID := r.PathValue("runID")
	http.Error(w, fmt.Sprintf("Run %s is not active on this worker and cannot be streamed", runID), http.StatusConflict)
	_ = threadID
}

// handleCancelRun cancels an in-progress run.
// POST /api/threads/{threadID}/runs/{runID}/cancel
func (gw *Gateway) handleCancelRun(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")
	runID := r.PathValue("runID")

	if gw.activeRuns.Cancel(runID) {
		// Update the run status in the store.
		if err := gw.store.UpdateRunStatus(r.Context(), runID, "cancelled"); err != nil {
			slog.Warn("update cancelled run status", "error", err, "run_id", runID)
		}
		slog.Info("run cancelled", "run_id", runID, "thread_id", threadID)

		gw.writeJSON(w, http.StatusOK, map[string]any{
			"run_id":    runID,
			"thread_id": threadID,
			"status":    "cancelled",
		})
		return
	}

	// Run not found in active registry — it may have already completed.
	http.Error(w, fmt.Sprintf("run %s not found or already completed", runID), http.StatusNotFound)
}

// ---------------------------------------------------------------------------
// Run execution helper
// ---------------------------------------------------------------------------

// applyInput parses the run request's input and appends user messages to state.
func (gw *Gateway) applyInput(s state.State, req *runCreateRequest) state.State {
	if req.Input == nil {
		return s
	}

	// Handle "messages" in input.
	msgsRaw, ok := req.Input["messages"]
	if !ok {
		return s
	}

	msgsList, ok := msgsRaw.([]any)
	if !ok {
		return s
	}

	var updateMsgs []message.Message
	for _, raw := range msgsList {
		msgBytes, err := json.Marshal(raw)
		if err != nil {
			continue
		}
		var apiMsg APIMessage
		if err := json.Unmarshal(msgBytes, &apiMsg); err != nil {
			// Try simple format: {"type": "human", "content": "text"}
			continue
		}
		updateMsgs = append(updateMsgs, apiMessageToState(apiMsg))
	}

	if len(updateMsgs) > 0 {
		s = s.Apply(state.StateUpdate{Messages: updateMsgs})
	}

	return s
}

// executeRun runs the agent synchronously and returns the final state.
func (gw *Gateway) executeRun(r *http.Request, threadID string, req *runCreateRequest) (state.State, string, error) {
	// Load existing thread state.
	_, s, err := gw.store.GetThread(r.Context(), threadID)
	if err != nil {
		return state.State{}, "", fmt.Errorf("get thread: %w", err)
	}

	// Parse incoming messages from the input.
	s = gw.applyInput(s, req)

	// Generate run ID and create journal.
	runID := fmt.Sprintf("run-%d", time.Now().UnixNano())
	j := journal.New(threadID, runID)
	j.Record(journal.EventTypeRunStart, journal.CategoryTrace,
		map[string]any{"chain": "agent"}, nil)

	// Create a context with the journal attached so middleware can record events.
	ctx := journal.WithJournal(r.Context(), j)

	// Create a cancellable context so the run can be cancelled via API.
	runCtx, runCancel := context.WithCancel(ctx)
	gw.activeRuns.Register(runID, runCancel)
	defer func() {
		gw.activeRuns.Unregister(runID)
		runCancel()
	}()

	// Create agent.
	agentCfg := agent.Config{
		MaxIterations: gw.config.Agent.MaxIterations,
		SystemPrompt:  gw.config.Agent.SystemPrompt,
	}
	a := agent.New(gw.provider, gw.tools, gw.hooks, agentCfg)
	a.SetSubagentExecutor(gw.subExecutor)

	// Run synchronously.
	result, err := a.Run(runCtx, s)
	if err != nil {
		j.Record(journal.EventTypeRunError, journal.CategoryTrace, err.Error(), nil)
		gw.flushJournal(r.Context(), j)
		return state.State{}, "", fmt.Errorf("agent run: %w", err)
	}

	// Persist the updated state.
	if err := gw.store.UpdateThread(r.Context(), threadID, result); err != nil {
		slog.Error("update thread", "error", err, "thread_id", threadID)
	}

	// Save a checkpoint so we can rewind to this state.
	parentID, _ := gw.store.GetLatestCheckpointID(r.Context(), threadID)
	if ckptID, err := gw.store.SaveCheckpoint(r.Context(), threadID, result, parentID); err != nil {
		slog.Warn("save checkpoint", "error", err, "thread_id", threadID)
	} else {
		slog.Debug("checkpoint saved", "thread_id", threadID, "checkpoint_id", ckptID)
	}

	// Record the run.
	if err := gw.store.CreateRun(r.Context(), threadID, runID, req.Metadata); err != nil {
		slog.Error("create run record", "error", err)
	}
	if err := gw.store.UpdateRunStatus(r.Context(), runID, "success"); err != nil {
		slog.Error("update run status", "error", err)
	}

	// Flush the event journal.
	j.Record(journal.EventTypeRunEnd, journal.CategoryTrace, nil, map[string]any{"status": "success"})
	gw.flushJournal(r.Context(), j)

	return result, runID, nil
}

// flushJournal flushes the event journal to the database (best-effort).
func (gw *Gateway) flushJournal(ctx context.Context, j *journal.Journal) {
	db := gw.store.DB()
	if db == nil || j == nil {
		return
	}
	if err := j.Flush(ctx, db); err != nil {
		slog.Warn("flush journal", "error", err, "run_id", j.RunID())
	}
}

// ---------------------------------------------------------------------------
// Handlers: Direct REST endpoints (frontend-specific)
// ---------------------------------------------------------------------------

// handleRunMessages returns messages for a specific run.  For the MVP, returns
// an empty list since we don't persist per-run message snapshots.
func (gw *Gateway) handleRunMessages(w http.ResponseWriter, r *http.Request) {
	gw.writeJSON(w, http.StatusOK, map[string]any{
		"data":     []any{},
		"has_more": false,
	})
}

// handleTokenUsage returns token usage statistics for a thread.
func (gw *Gateway) handleTokenUsage(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")

	// Query actual token usage from the event journal.
	db := gw.store.DB()
	if db != nil {
		summary, err := journal.QueryTokenUsageByThread(r.Context(), db, threadID)
		if err != nil {
			slog.Warn("query token usage", "error", err, "thread_id", threadID)
		} else if summary != nil && summary.TotalTokens > 0 {
			gw.writeJSON(w, http.StatusOK, map[string]any{
				"thread_id":           threadID,
				"total_tokens":        summary.TotalTokens,
				"total_input_tokens":  summary.TotalInputTokens,
				"total_output_tokens": summary.TotalOutputTokens,
				"total_runs":          summary.LLMCallCount,
				"by_model":            summary.TokensByModel,
				"by_caller": map[string]any{
					"lead_agent": summary.LeadAgentTokens,
					"subagent":   summary.SubagentTokens,
					"middleware":  summary.MiddlewareTokens,
				},
			})
			return
		}
	}

	// Fallback: return zeroes when no data available.
	gw.writeJSON(w, http.StatusOK, map[string]any{
		"thread_id":           threadID,
		"total_tokens":        0,
		"total_input_tokens":  0,
		"total_output_tokens": 0,
		"total_runs":          0,
		"by_model":            map[string]any{},
		"by_caller": map[string]any{
			"lead_agent": 0,
			"subagent":   0,
			"middleware":  0,
		},
	})
}

// handleRegeneratePrepare returns the input and checkpoint needed to
// regenerate a response from a given message.  It finds the checkpoint
// that predates the target assistant message, so the frontend can re-run
// the agent from that point.
func (gw *Gateway) handleRegeneratePrepare(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")

	var req struct {
		MessageID string `json:"message_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.MessageID == "" {
		http.Error(w, "message_id is required", http.StatusBadRequest)
		return
	}

	// Load current state to find the target message.
	_, currentState, err := gw.store.GetThread(r.Context(), threadID)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	// Find the target assistant message.
	var targetMsgIdx int = -1
	for i, msg := range currentState.Messages {
		if msg.ID == req.MessageID {
			targetMsgIdx = i
			break
		}
	}
	if targetMsgIdx < 0 {
		http.Error(w, "message not found", http.StatusNotFound)
		return
	}
	targetMsg := currentState.Messages[targetMsgIdx]
	if targetMsg.Role != "assistant" {
		http.Error(w, "only assistant messages can be regenerated", http.StatusConflict)
		return
	}

	// Find the previous human message (the one that triggered this response).
	var humanMsg *message.Message
	for i := targetMsgIdx - 1; i >= 0; i-- {
		if currentState.Messages[i].Role == "user" {
			humanMsg = &currentState.Messages[i]
			break
		}
	}
	if humanMsg == nil {
		http.Error(w, "could not find user message for this assistant response", http.StatusConflict)
		return
	}

	// Find the checkpoint before the assistant message.
	ckpt, err := gw.store.GetCheckpointBeforeMessage(r.Context(), threadID, req.MessageID)
	if err != nil {
		slog.Error("find checkpoint for regenerate", "error", err, "thread_id", threadID)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	var checkpointID string
	if ckpt != nil {
		checkpointID = ckpt.ID
	} else {
		// No checkpoint found — generate a synthetic one.
		checkpointID = fmt.Sprintf("ckpt-initial-%d", time.Now().UnixNano())
	}

	// Build the regeneration payload.
	// The input contains the original human message so the agent can re-process it.
	humanContent := humanMsg.Text()
	if humanContent == "" {
		// Try to extract from content blocks.
		for _, b := range humanMsg.Content {
			if b.Type == "text" {
				humanContent = b.Text
				break
			}
		}
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"input": map[string]any{
			"messages": []map[string]any{
				{
					"type":    "human",
					"content": humanContent,
					"id":      humanMsg.ID,
				},
			},
		},
		"checkpoint": map[string]any{
			"checkpoint_ns": "",
			"checkpoint_id": checkpointID,
			"checkpoint_map": nil,
		},
		"metadata": map[string]any{
			"regenerate_from_message_id": req.MessageID,
			"regenerate_checkpoint_id":   checkpointID,
		},
		"target_run_id": "",
	})
}

// handleSuggestions returns follow-up suggestion prompts for a thread.
// For the MVP, returns an empty list.
func (gw *Gateway) handleSuggestions(w http.ResponseWriter, r *http.Request) {
	gw.writeJSON(w, http.StatusOK, map[string]any{
		"suggestions": []any{},
	})
}

// handleSuggestionsConfig returns the suggestions feature configuration.
// Currently always enabled; the endpoint exists so the frontend doesn't
// log 404 errors on startup.
func (gw *Gateway) handleSuggestionsConfig(w http.ResponseWriter, _ *http.Request) {
	gw.writeJSON(w, http.StatusOK, map[string]any{
		"enabled": true,
	})
}

// handleAuthMe returns the current user's authentication status.
// It extracts the user from the JWT token when auth is enabled.
func (gw *Gateway) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	// If auth is not enabled, return the default user.
	if !gw.config.Auth.Enabled {
		gw.writeJSON(w, http.StatusOK, map[string]any{
			"id":       "default",
			"name":     "Default User",
			"email":    "",
			"avatar":   "",
			"is_admin": true,
		})
		return
	}

	// Extract user ID from the JWT/API key.
	userID := gw.authenticate(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	// Look up user details if available.
	name := userID
	email := ""
	isAdmin := false
	if gw.userStore != nil {
		if user, ok := gw.userStore.Get(userID); ok {
			name = user.Name
			email = user.Email
			isAdmin = user.Role == "admin"
		}
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"id":       userID,
		"name":     name,
		"email":    email,
		"avatar":   "",
		"is_admin": isAdmin,
	})
}

// handleChannelProviders returns the list of available IM channel providers.
// It enumerates all registered channels and reports their connection status.
func (gw *Gateway) handleChannelProviders(w http.ResponseWriter, r *http.Request) {
	channelNames := gw.channels.List()
	providers := make([]map[string]any, 0, len(channelNames))

	for _, name := range channelNames {
		ch, _ := gw.channels.Get(name)

		// Determine if the channel is a persistent channel (e.g. WhatsApp)
		// or a webhook-based channel (e.g. Telegram, Slack).
		_, isPersistent := ch.(channel.PersistentChannel)

		// Determine connection status.
		connectionStatus := "not_connected"
		if isPersistent {
			// Persistent channels report their connection state directly.
			type connectable interface {
				IsConnected() bool
			}
			if pc, ok := ch.(connectable); ok && pc.IsConnected() {
				connectionStatus = "connected"
			}
		}

		// Determine auth_mode: QR-based channels use "deep_link" so the
		// frontend opens the QR image in a new tab rather than navigating
		// away from the current page.
		authMode := "none"
		type qrProvider interface {
			QRCode() (string, time.Time)
		}
		if _, ok := ch.(qrProvider); ok {
			authMode = "deep_link"
		}

		provider := map[string]any{
			"provider":          name,
			"display_name":      channelDisplayName(name),
			"enabled":           true,
			"configured":        true,
			"connectable":       isPersistent,
			"auth_mode":         authMode,
			"connection_status": connectionStatus,
			"credential_fields": []any{},
		}
		providers = append(providers, provider)
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"enabled":   len(providers) > 0,
		"providers": providers,
	})
}

// channelDisplayName returns a human-readable name for a channel.
func channelDisplayName(name string) string {
	switch name {
	case "feishu":
		return "Feishu"
	case "slack":
		return "Slack"
	case "telegram":
		return "Telegram"
	case "discord":
		return "Discord"
	case "dingtalk":
		return "DingTalk"
	case "wechat":
		return "WeChat"
	case "whatsapp":
		return "WhatsApp"
	default:
		return name
	}
}

// ---------------------------------------------------------------------------
// Handlers: Skills
// ---------------------------------------------------------------------------

// handleListSkills returns the list of available agent skills.
func (gw *Gateway) handleListSkills(w http.ResponseWriter, r *http.Request) {
	if gw.skillStorage == nil {
		gw.writeJSON(w, http.StatusOK, map[string]any{
			"skills": []any{},
		})
		return
	}

	skills := gw.skillStorage.LoadSkills(nil)
	type skillEntry struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Category    string `json:"category"`
		Enabled     bool   `json:"enabled"`
	}

	entries := make([]skillEntry, len(skills))
	for i, s := range skills {
		entries[i] = skillEntry{
			Name:        s.Name,
			Description: s.Description,
			Category:    string(s.Category),
			Enabled:     s.Enabled,
		}
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"skills": entries,
		"total":  len(entries),
	})
}

// handleGetSkill returns a specific skill by name.
func (gw *Gateway) handleGetSkill(w http.ResponseWriter, r *http.Request) {
	if gw.skillStorage == nil {
		http.Error(w, "skills not configured", http.StatusNotFound)
		return
	}

	name := r.PathValue("name")

	// Search both categories.
	for _, cat := range []skill.SkillCategory{skill.CategoryPublic, skill.CategoryCustom} {
		s := gw.skillStorage.GetSkill(name, cat, nil)
		if s != nil {
			gw.writeJSON(w, http.StatusOK, map[string]any{
				"name":         s.Name,
				"description":  s.Description,
				"category":     string(s.Category),
				"enabled":      s.Enabled,
				"content":      s.Content,
				"allowed_tools": s.AllowedTools,
				"license":      s.License,
			})
			return
		}
	}

	http.Error(w, "skill not found", http.StatusNotFound)
}

// handleCreateSkill creates a new custom skill.
func (gw *Gateway) handleCreateSkill(w http.ResponseWriter, r *http.Request) {
	if gw.skillStorage == nil {
		http.Error(w, "skills not configured", http.StatusNotImplemented)
		return
	}

	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Content     string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if req.Name == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}
	if req.Description == "" {
		http.Error(w, "description is required", http.StatusBadRequest)
		return
	}
	if req.Content == "" {
		http.Error(w, "content is required", http.StatusBadRequest)
		return
	}

	if err := gw.skillStorage.InstallSkill(req.Name, req.Description, req.Content); err != nil {
		if strings.Contains(err.Error(), "invalid character") {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// Could be a filesystem error or validation error.
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Load the created skill to return it.
	s := gw.skillStorage.GetSkill(req.Name, skill.CategoryCustom, map[string]bool{req.Name: true})
	if s == nil {
		http.Error(w, "skill created but could not be loaded", http.StatusInternalServerError)
		return
	}

	gw.writeJSON(w, http.StatusCreated, map[string]any{
		"name":        s.Name,
		"description": s.Description,
		"category":    string(s.Category),
		"enabled":     s.Enabled,
		"content":     s.Content,
	})
}

// handleUpdateSkill updates a custom skill's description and/or content.
func (gw *Gateway) handleUpdateSkill(w http.ResponseWriter, r *http.Request) {
	if gw.skillStorage == nil {
		http.Error(w, "skills not configured", http.StatusNotImplemented)
		return
	}

	name := r.PathValue("name")

	// Check that the skill exists in custom category.
	existing := gw.skillStorage.GetSkill(name, skill.CategoryCustom, nil)
	if existing == nil {
		// Check if it's a public skill (cannot update).
		if s := gw.skillStorage.GetSkill(name, skill.CategoryPublic, nil); s != nil {
			http.Error(w, "cannot update a public skill", http.StatusForbidden)
			return
		}
		http.Error(w, "skill not found", http.StatusNotFound)
		return
	}

	var req struct {
		Description *string `json:"description"`
		Content     *string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	description := existing.Description
	if req.Description != nil {
		description = *req.Description
	}
	content := existing.Content
	if req.Content != nil {
		content = *req.Content
	}

	if err := gw.skillStorage.UpdateSkill(name, description, content); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Load updated skill.
	s := gw.skillStorage.GetSkill(name, skill.CategoryCustom, nil)
	if s == nil {
		http.Error(w, "skill updated but could not be loaded", http.StatusInternalServerError)
		return
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"name":        s.Name,
		"description": s.Description,
		"category":    string(s.Category),
		"enabled":     s.Enabled,
		"content":     s.Content,
	})
}

// handleDeleteSkill deletes a custom skill.
func (gw *Gateway) handleDeleteSkill(w http.ResponseWriter, r *http.Request) {
	if gw.skillStorage == nil {
		http.Error(w, "skills not configured", http.StatusNotImplemented)
		return
	}

	name := r.PathValue("name")

	// Check if it's a public skill (cannot delete).
	if s := gw.skillStorage.GetSkill(name, skill.CategoryPublic, nil); s != nil {
		http.Error(w, "cannot delete a public skill", http.StatusForbidden)
		return
	}

	if err := gw.skillStorage.DeleteSkill(name); err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "skill not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// handleSkillHistory returns the history entries for a custom skill.
func (gw *Gateway) handleSkillHistory(w http.ResponseWriter, r *http.Request) {
	if gw.skillStorage == nil {
		http.Error(w, "skills not configured", http.StatusNotImplemented)
		return
	}

	name := r.PathValue("name")

	entries, err := gw.skillStorage.ReadHistory(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"skill":  name,
		"history": entries,
	})
}

// handleSkillRollback restores a custom skill to a previous version.
func (gw *Gateway) handleSkillRollback(w http.ResponseWriter, r *http.Request) {
	if gw.skillStorage == nil {
		http.Error(w, "skills not configured", http.StatusNotImplemented)
		return
	}

	name := r.PathValue("name")

	var req struct {
		Version int `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if err := gw.skillStorage.RollbackSkill(name, req.Version); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"message": "skill rolled back",
		"skill":   name,
		"version": req.Version,
	})
}

// ---------------------------------------------------------------------------
// Handlers: Memory
// ---------------------------------------------------------------------------

func (gw *Gateway) handleGetMemory(w http.ResponseWriter, r *http.Request) {
	if gw.memoryStore == nil {
		gw.writeJSON(w, http.StatusOK, memory.Empty())
		return
	}

	userID := gw.authenticate(r)
	if userID == "" {
		userID = "default"
	}

	d := gw.memoryStore.Load(userID)
	gw.writeJSON(w, http.StatusOK, d)
}

func (gw *Gateway) handleClearMemory(w http.ResponseWriter, r *http.Request) {
	if gw.memoryStore == nil {
		http.Error(w, "memory not enabled", http.StatusNotFound)
		return
	}

	userID := gw.authenticate(r)
	if userID == "" {
		userID = "default"
	}

	d, err := gw.memoryStore.Clear(userID)
	if err != nil {
		slog.Error("clear memory", "error", err, "user_id", userID)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	gw.writeJSON(w, http.StatusOK, d)
}

func (gw *Gateway) handleCreateFact(w http.ResponseWriter, r *http.Request) {
	if gw.memoryStore == nil {
		http.Error(w, "memory not enabled", http.StatusNotFound)
		return
	}

	userID := gw.authenticate(r)
	if userID == "" {
		userID = "default"
	}

	var req struct {
		Content    string  `json:"content"`
		Category   string  `json:"category"`
		Confidence float64 `json:"confidence"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if req.Content == "" {
		http.Error(w, "content is required", http.StatusBadRequest)
		return
	}
	if req.Confidence == 0 {
		req.Confidence = 0.8
	}

	d, err := gw.memoryStore.CreateFact(userID, req.Content, req.Category, req.Confidence)
	if err != nil {
		slog.Error("create fact", "error", err, "user_id", userID)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	gw.writeJSON(w, http.StatusCreated, d)
}

func (gw *Gateway) handleDeleteFact(w http.ResponseWriter, r *http.Request) {
	if gw.memoryStore == nil {
		http.Error(w, "memory not enabled", http.StatusNotFound)
		return
	}

	userID := gw.authenticate(r)
	if userID == "" {
		userID = "default"
	}

	factID := r.PathValue("factID")

	d, err := gw.memoryStore.DeleteFact(userID, factID)
	if err != nil {
		slog.Error("delete fact", "error", err, "user_id", userID, "fact_id", factID)
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	gw.writeJSON(w, http.StatusOK, d)
}

func (gw *Gateway) handleUpdateFact(w http.ResponseWriter, r *http.Request) {
	if gw.memoryStore == nil {
		http.Error(w, "memory not enabled", http.StatusNotFound)
		return
	}

	userID := gw.authenticate(r)
	if userID == "" {
		userID = "default"
	}

	factID := r.PathValue("factID")

	var req struct {
		Content    *string  `json:"content"`
		Category   *string  `json:"category"`
		Confidence *float64 `json:"confidence"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	d, err := gw.memoryStore.UpdateFact(userID, factID, req.Content, req.Category, req.Confidence)
	if err != nil {
		slog.Error("update fact", "error", err, "user_id", userID, "fact_id", factID)
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	gw.writeJSON(w, http.StatusOK, d)
}

// ---------------------------------------------------------------------------
// Handlers: Artifacts
// ---------------------------------------------------------------------------

// handleGetArtifact serves an artifact file from the sandbox directory.
// The artifact path comes from thread state and is resolved relative to
// the sandbox root. Active content (HTML/XHTML/SVG) is always served as
// an attachment to prevent script execution in the browser.
func (gw *Gateway) handleGetArtifact(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")
	artifactPath := r.PathValue("path")

	if gw.sandbox == nil {
		http.Error(w, "sandbox not configured", http.StatusServiceUnavailable)
		return
	}

	// Verify the artifact exists in the thread state.
	_, threadState, err := gw.store.GetThread(r.Context(), threadID)
	if err != nil {
		http.Error(w, "thread not found", http.StatusNotFound)
		return
	}

	found := false
	for _, a := range threadState.Artifacts {
		if strings.TrimLeft(a, "/") == strings.TrimLeft(artifactPath, "/") {
			found = true
			break
		}
	}
	if !found {
		// Also try matching with a leading / if the artifact path doesn't have one.
		normalizedArtifact := "/" + strings.TrimLeft(artifactPath, "/")
		for _, a := range threadState.Artifacts {
			if a == normalizedArtifact || strings.TrimLeft(a, "/") == strings.TrimLeft(artifactPath, "/") {
				found = true
				break
			}
		}
	}
	if !found {
		http.Error(w, "artifact not found in thread", http.StatusNotFound)
		return
	}

	// Resolve the virtual path to a real filesystem path.
	absPath, err := gw.sandbox.ResolvePath(artifactPath)
	if err != nil {
		http.Error(w, "invalid artifact path", http.StatusBadRequest)
		return
	}

	info, err := os.Stat(absPath)
	if err != nil {
		http.Error(w, "artifact file not found", http.StatusNotFound)
		return
	}
	if info.IsDir() {
		http.Error(w, "path is a directory", http.StatusBadRequest)
		return
	}

	download := r.URL.Query().Get("download") == "true"
	mimeType := mime.TypeByExtension(filepath.Ext(absPath))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	// Active content types must always be downloaded.
	activeContent := map[string]bool{
		"text/html":         true,
		"application/xhtml+xml": true,
		"image/svg+xml":     true,
	}

	if download || activeContent[mimeType] {
		w.Header().Set("Content-Type", mimeType)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, info.Name()))
		http.ServeFile(w, r, absPath)
		return
	}

	// For text files, serve inline.
	if strings.HasPrefix(mimeType, "text/") {
		w.Header().Set("Content-Type", mimeType)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, info.Name()))
		http.ServeFile(w, r, absPath)
		return
	}

	// Binary files: serve inline with download option.
	w.Header().Set("Content-Type", mimeType)
	http.ServeFile(w, r, absPath)
}

// ---------------------------------------------------------------------------
// Handlers: Models
// ---------------------------------------------------------------------------

// handleListModels returns the list of available model providers and names.
// This endpoint is used by the frontend to display model selection UI.
func (gw *Gateway) handleListModels(w http.ResponseWriter, r *http.Request) {
	type modelEntry struct {
		ID                  string  `json:"id"`
		Name                string  `json:"name"`
		Model               string  `json:"model"`
		DisplayName         string  `json:"display_name"`
		Description         string  `json:"description,omitempty"`
		SupportsThinking    bool    `json:"supports_thinking"`
		SupportsReasoningEffort bool `json:"supports_reasoning_effort"`
	}

	type tokenUsageSettings struct {
		Enabled bool `json:"enabled"`
	}

	type modelsResponse struct {
		Models     []modelEntry      `json:"models"`
		TokenUsage tokenUsageSettings `json:"token_usage"`
	}

	modelName := gw.config.Model.Name
	displayName := modelName
	description := ""
	switch gw.config.Model.Provider {
	case "anthropic":
		description = "Anthropic Claude model"
	case "openai":
		description = "OpenAI-compatible model"
	}

	resp := modelsResponse{
		Models: []modelEntry{
			{
				ID:                  modelName,
				Name:                modelName,
				Model:               modelName,
				DisplayName:         displayName,
				Description:         description,
				SupportsThinking:    gw.config.Model.Provider == "anthropic",
				SupportsReasoningEffort: false,
			},
		},
		TokenUsage: tokenUsageSettings{Enabled: true},
	}

	gw.writeJSON(w, http.StatusOK, resp)
}

// ---------------------------------------------------------------------------
// Handlers: MCP
// ---------------------------------------------------------------------------

// handleGetMCPConfig returns the current MCP server configuration.
// Sensitive fields (env values, header values) are masked.
func (gw *Gateway) handleGetMCPConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := mcp.LoadExtensionsConfig(gw.config.ExtensionsConfigPath)
	if err != nil {
		slog.Warn("load extensions config for mcp", "error", err)
		gw.writeJSON(w, http.StatusOK, map[string]any{
			"mcp_servers": map[string]any{},
		})
		return
	}

	type serverResponse struct {
		Enabled     bool              `json:"enabled"`
		Type        string            `json:"type"`
		Command     string            `json:"command,omitempty"`
		Args        []string          `json:"args,omitempty"`
		Env         map[string]string `json:"env,omitempty"`
		URL         string            `json:"url,omitempty"`
		Headers     map[string]string `json:"headers,omitempty"`
		Description string            `json:"description"`
	}

	servers := make(map[string]serverResponse, len(cfg.MCPServers))
	for name, srv := range cfg.MCPServers {
		// Mask env values.
		maskedEnv := make(map[string]string, len(srv.Env))
		for k := range srv.Env {
			maskedEnv[k] = "***"
		}
		// Mask header values.
		maskedHeaders := make(map[string]string, len(srv.Headers))
		for k := range srv.Headers {
			maskedHeaders[k] = "***"
		}

		servers[name] = serverResponse{
			Enabled:     srv.Enabled,
			Type:        srv.TransportType(),
			Command:     srv.Command,
			Args:        srv.Args,
			Env:         maskedEnv,
			URL:         srv.URL,
			Headers:     maskedHeaders,
			Description: srv.Description,
		}
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"mcp_servers": servers,
	})
}

// ---------------------------------------------------------------------------
// Handlers: Feedback
// ---------------------------------------------------------------------------

// handleUpsertFeedback creates or updates feedback for a run.
func (gw *Gateway) handleUpsertFeedback(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")
	runID := r.PathValue("runID")
	userID := gw.authenticate(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var req struct {
		Rating  int     `json:"rating"`
		Comment *string `json:"comment"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.Rating != 1 && req.Rating != -1 {
		http.Error(w, "rating must be +1 or -1", http.StatusBadRequest)
		return
	}

	comment := ""
	if req.Comment != nil {
		comment = *req.Comment
	}

	feedbackID, err := gw.store.SaveFeedback(r.Context(), threadID, runID, userID, req.Rating, comment)
	if err != nil {
		slog.Error("save feedback", "error", err, "thread_id", threadID, "run_id", runID)
		http.Error(w, "failed to save feedback", http.StatusInternalServerError)
		return
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"feedback_id": feedbackID,
		"run_id":      runID,
		"thread_id":   threadID,
		"user_id":     userID,
		"rating":      req.Rating,
		"comment":     comment,
	})
}

// handleDeleteFeedback removes feedback for a run.
func (gw *Gateway) handleDeleteFeedback(w http.ResponseWriter, r *http.Request) {
	threadID := r.PathValue("threadID")
	runID := r.PathValue("runID")
	userID := gw.authenticate(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	err := gw.store.DeleteFeedback(r.Context(), threadID, runID, userID)
	if err != nil {
		http.Error(w, "feedback not found", http.StatusNotFound)
		return
	}

	gw.writeJSON(w, http.StatusOK, map[string]bool{"success": true})
}

// ---------------------------------------------------------------------------
// Auth
// ---------------------------------------------------------------------------

// authenticate extracts and validates the API key from the request.
// Returns the user_id associated with the key, or empty string on failure.
func (gw *Gateway) authenticate(r *http.Request) string {
	if !gw.config.Auth.Enabled {
		return "default"
	}

	// Try Authorization header first (API key or Bearer token).
	authHeader := r.Header.Get("Authorization")
	if authHeader != "" {
		// Try JWT session token first.
		if strings.HasPrefix(authHeader, "Bearer ") && gw.tokenSigner != nil {
			token := strings.TrimPrefix(authHeader, "Bearer ")
			claims, err := gw.tokenSigner.VerifyToken(token)
			if err == nil && claims != nil {
				return claims.UserID
			}
			// Fall through to API key check if JWT verification fails.
		}

		// API key check.
		if strings.HasPrefix(authHeader, "Bearer ") {
			key := strings.TrimPrefix(authHeader, "Bearer ")
			for _, valid := range gw.config.Auth.Keys {
				if key == valid {
					return "user:" + key[:8]
				}
			}
		}
	}

	// Fall back to session cookie (set by login/register/initialize/OIDC).
	if gw.tokenSigner != nil {
		for _, name := range []string{"access_token", "maia_token"} {
			if c, err := r.Cookie(name); err == nil && c.Value != "" {
				claims, err := gw.tokenSigner.VerifyToken(c.Value)
				if err == nil && claims != nil {
					return claims.UserID
				}
			}
		}
	}

	return ""
}

// ---------------------------------------------------------------------------
// Handlers: Auth
// ---------------------------------------------------------------------------

// setAuthTokenCookie sets the access_token as an HttpOnly session cookie.
// This is the primary auth mechanism for browser-based SPA sessions.
func (gw *Gateway) setAuthTokenCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     "access_token",
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   86400, // 24 hours
	})
}

// handleLogin authenticates a user with user_id + password and returns a JWT.
// It accepts both JSON ({"user_id":"...","password":"..."}) and
// application/x-www-form-urlencoded (username=...&password=...) to support
// both API callers and browser form submissions.
func (gw *Gateway) handleLogin(w http.ResponseWriter, r *http.Request) {
	var userID, password string

	contentType := r.Header.Get("Content-Type")
	if strings.HasPrefix(contentType, "application/x-www-form-urlencoded") {
		// Form-encoded (browser login page).
		userID = r.FormValue("username")
		password = r.FormValue("password")
	} else {
		// JSON body.
		var req struct {
			UserID   string `json:"user_id"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		userID = req.UserID
		password = req.Password
	}

	if userID == "" || password == "" {
		http.Error(w, "user_id and password are required", http.StatusBadRequest)
		return
	}

	if gw.userStore == nil || gw.tokenSigner == nil {
		http.Error(w, "authentication not configured", http.StatusNotImplemented)
		return
	}

	user, err := gw.userStore.AuthenticatePassword(userID, password)
	if err != nil {
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
		return
	}

	token, err := gw.tokenSigner.CreateToken(user.ID)
	if err != nil {
		slog.Error("create token", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	gw.setAuthTokenCookie(w, token)

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"access_token": token,
		"token_type":   "Bearer",
		"user_id":      user.ID,
	})
}

// handleRegister creates a new user account.
func (gw *Gateway) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID   string `json:"user_id"`
		Name     string `json:"name"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if gw.userStore == nil {
		http.Error(w, "authentication not configured", http.StatusNotImplemented)
		return
	}

	// Use email as user_id if user_id is not provided (frontend sends {email, password}).
	if req.UserID == "" {
		req.UserID = req.Email
	}

	if req.UserID == "" || req.Password == "" {
		http.Error(w, "user_id and password are required", http.StatusBadRequest)
		return
	}

	user := &auth.User{
		ID:       req.UserID,
		Name:     req.Name,
		Email:    req.Email,
		Role:     "user",
		Password: req.Password,
	}

	if err := gw.userStore.Create(user); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}

	// Auto-issue a token.
	var token string
	if gw.tokenSigner != nil {
		token, _ = gw.tokenSigner.CreateToken(user.ID)
	}

	gw.setAuthTokenCookie(w, token)

	gw.writeJSON(w, http.StatusCreated, map[string]any{
		"user_id":      user.ID,
		"access_token": token,
	})
}

// handleLogout clears the session token.  Since JWTs are stateless, logout
// is client-side: the client discards the token and the server clears the
// access_token and maia_token cookies.  This endpoint also clears the CSRF cookie.
func (gw *Gateway) handleLogout(w http.ResponseWriter, r *http.Request) {
	// Clear the primary session cookie (set by login/register/initialize).
	http.SetCookie(w, &http.Cookie{
		Name:     "access_token",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1, // Delete immediately.
	})

	// Clear the legacy session cookie (set by OIDC callback).
	http.SetCookie(w, &http.Cookie{
		Name:     "maia_token",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1, // Delete immediately.
	})

	// Clear the CSRF cookie.
	http.SetCookie(w, &http.Cookie{
		Name:     "csrf_token",
		Value:    "",
		Path:     "/",
		HttpOnly: false,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"message": "logged out",
	})
}

// handleChangePassword updates a user's password after verifying the old one.
func (gw *Gateway) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	userID := gw.authenticate(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	if gw.userStore == nil {
		http.Error(w, "authentication not configured", http.StatusNotImplemented)
		return
	}

	var req struct {
		OldPassword     string `json:"old_password"`
		CurrentPassword string `json:"current_password"` // alias used by frontend
		NewPassword     string `json:"new_password"`
		NewEmail        string `json:"new_email"` // optional email update
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	// Accept both old_password and current_password (frontend uses current_password).
	oldPwd := req.OldPassword
	if oldPwd == "" {
		oldPwd = req.CurrentPassword
	}

	if oldPwd == "" || req.NewPassword == "" {
		http.Error(w, "old_password and new_password are required", http.StatusBadRequest)
		return
	}

	if len(req.NewPassword) < 8 {
		http.Error(w, "new_password must be at least 8 characters", http.StatusBadRequest)
		return
	}

	if err := gw.userStore.ChangePassword(userID, oldPwd, req.NewPassword); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Update email if provided.
	if req.NewEmail != "" {
		if _, ok := gw.userStore.Get(userID); ok {
			_ = gw.userStore.Update(userID, auth.User{Email: req.NewEmail})
		}
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"message": "password changed",
	})
}

// ---------------------------------------------------------------------------
// Handlers: Auth Setup
// ---------------------------------------------------------------------------

// handleSetupStatus checks if an admin account exists.
func (gw *Gateway) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	needsSetup := false
	if gw.userStore != nil && !gw.userStore.HasAdmin() {
		needsSetup = true
	}
	gw.writeJSON(w, http.StatusOK, map[string]any{
		"needs_setup":  needsSetup,
		"auth_enabled": gw.config.Auth.Enabled,
	})
}

// handleInitialize creates the first admin account.
func (gw *Gateway) handleInitialize(w http.ResponseWriter, r *http.Request) {
	if gw.userStore == nil {
		http.Error(w, "authentication not configured", http.StatusNotImplemented)
		return
	}

	if gw.userStore.HasAdmin() {
		gw.writeJSON(w, http.StatusConflict, map[string]any{
			"error":  "system_already_initialized",
			"message": "System already initialized",
		})
		return
	}

	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if req.Email == "" || req.Password == "" {
		http.Error(w, "email and password are required", http.StatusBadRequest)
		return
	}

	if len(req.Password) < 8 {
		http.Error(w, "password must be at least 8 characters", http.StatusBadRequest)
		return
	}

	user := &auth.User{
		ID:       req.Email,
		Name:     req.Name,
		Email:    req.Email,
		Role:     "admin",
		Password: req.Password,
	}
	if err := gw.userStore.Create(user); err != nil {
		if strings.Contains(err.Error(), "already exists") {
			gw.writeJSON(w, http.StatusConflict, map[string]any{
				"error":  "system_already_initialized",
				"message": "System already initialized",
			})
			return
		}
		slog.Error("initialize admin", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	var token string
	if gw.tokenSigner != nil {
		token, _ = gw.tokenSigner.CreateToken(user.ID)
	}

	gw.setAuthTokenCookie(w, token)

	slog.Info("initial admin created", "email", req.Email)
	gw.writeJSON(w, http.StatusCreated, map[string]any{
		"user_id":      user.ID,
		"email":        user.Email,
		"role":         "admin",
		"access_token": token,
	})
}

// ---------------------------------------------------------------------------
// Handlers: OIDC Authentication
// ---------------------------------------------------------------------------

// handleOIDCProviders returns the list of available OIDC providers.
func (gw *Gateway) handleOIDCProviders(w http.ResponseWriter, r *http.Request) {
	if gw.oidcManager == nil {
		gw.writeJSON(w, http.StatusOK, map[string]any{"providers": []any{}})
		return
	}

	type providerInfo struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	}

	providers := gw.oidcManager.Providers()
	infos := make([]providerInfo, len(providers))
	for i, id := range providers {
		client, _ := gw.oidcManager.GetClient(id)
		infos[i] = providerInfo{
			ID:          id,
			DisplayName: client.DisplayName(),
		}
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{"providers": infos})
}

// handleOIDCLogin initiates the OIDC login flow for a provider.
func (gw *Gateway) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	if gw.oidcManager == nil {
		http.Error(w, "OIDC not configured", http.StatusNotImplemented)
		return
	}

	providerID := r.PathValue("providerID")
	redirectURL := r.URL.Query().Get("redirect")
	if redirectURL == "" {
		redirectURL = "/"
	}

	authURL, err := gw.oidcManager.StartLogin(providerID, redirectURL)
	if err != nil {
		slog.Warn("oidc login failed", "provider", providerID, "error", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	http.Redirect(w, r, authURL, http.StatusFound)
}

// handleOIDCCallback processes the OIDC callback after the user authenticates.
func (gw *Gateway) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if gw.oidcManager == nil {
		http.Error(w, "OIDC not configured", http.StatusNotImplemented)
		return
	}

	state := r.URL.Query().Get("state")
	code := r.URL.Query().Get("code")
	if state == "" || code == "" {
		http.Error(w, "missing state or code parameter", http.StatusBadRequest)
		return
	}

	token, redirectURL, err := gw.oidcManager.HandleCallback(r.Context(), state, code)
	if err != nil {
		slog.Warn("oidc callback failed", "error", err)
		http.Error(w, "authentication failed: "+err.Error(), http.StatusUnauthorized)
		return
	}

	// Set token as a cookie and redirect to the frontend.
	// Set both cookies for compatibility: access_token (primary, used by
	// frontend SSR) and maia_token (legacy, cleared on logout).
	gw.setAuthTokenCookie(w, token)
	http.SetCookie(w, &http.Cookie{
		Name:     "maia_token",
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   86400, // 24 hours
	})

	// Redirect to the frontend.
	if redirectURL == "" {
		redirectURL = "/"
	}
	http.Redirect(w, r, redirectURL, http.StatusFound)
}

// ---------------------------------------------------------------------------
// Handlers: Channels
// ---------------------------------------------------------------------------

// handleChannelWebhook receives webhook events from IM channels.
func (gw *Gateway) handleChannelWebhook(w http.ResponseWriter, r *http.Request) {
	channelName := r.PathValue("channelName")

	ch, ok := gw.channels.Get(channelName)
	if !ok {
		http.Error(w, "channel not found", http.StatusNotFound)
		return
	}

	// Handle GET requests for callback URL verification (e.g. WeCom).
	if r.Method == http.MethodGet {
		gw.handleChannelWebhookVerification(w, r, ch, channelName)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}

	msg, err := ch.HandleWebhook(r.Context(), body)
	if err != nil {
		slog.Error("channel webhook error", "channel", channelName, "error", err)
		http.Error(w, "webhook error", http.StatusBadRequest)
		return
	}

	if msg == nil {
		w.WriteHeader(http.StatusOK)
		return
	}

	// Handle platform verification challenges and pings.
	// These are not real user messages — the platform expects a specific
	// response format to complete the webhook setup.
	switch {
	case msg.ChannelType == "feishu" && msg.Text != "" && msg.ChannelID == "":
		// Feishu URL verification: return the challenge as JSON.
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"challenge": msg.Text})
		return
	case msg.ChannelType == "slack" && msg.ThreadID == "__url_verification__":
		// Slack Events API URL verification: return the challenge as JSON.
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"challenge": msg.Text})
		return
	case msg.ChannelType == "discord" && msg.Text == "__ping__":
		// Discord interaction ping: respond with PONG.
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]int{"type": 1}) // INTERACTION_PONG
		return
	}

	// Forward the message to the agent by creating a thread run.
	slog.Info("channel message received",
		"channel", channelName,
		"chat_id", msg.ChannelID,
		"user", msg.UserName,
		"text_len", len(msg.Text),
	)

	// Look up the existing thread for this channel/chat combination.
	if gw.channelMappingStore != nil {
		threadID, _ := gw.channelMappingStore.GetThreadID(r.Context(), channelName, msg.ChannelID, "")
		msg.ThreadID = threadID
	}

	// Check for slash commands (/help, /new, /status).
	if response, handled := gw.commandHandler.HandleCommand(msg); handled {
		// For /new, clear the mapping so next message creates a new thread.
		if strings.HasPrefix(strings.TrimSpace(msg.Text), "/new") && gw.channelMappingStore != nil {
			gw.channelMappingStore.Remove(r.Context(), channelName, msg.ChannelID, "")
		}
		// Send the command response back to the channel.
		if sendErr := ch.SendMessage(r.Context(), msg.ChannelID, response); sendErr != nil {
			slog.Error("send command response", "channel", channelName, "error", sendErr)
		}
		w.WriteHeader(http.StatusOK)
		return
	}

	// Regular message — run the agent and send the response back.
	// Acknowledge the webhook immediately; IM platforms require fast responses.
	w.WriteHeader(http.StatusOK)

	// Run the agent asynchronously so we don't block the webhook response.
	go gw.handleChannelMessage(r.Context(), ch, channelName, msg)
}

// handleChannelWebhookVerification handles GET requests for callback URL
// verification.  Platforms like WeCom send a GET request with an echostr
// parameter during setup; the server must echo it back to prove ownership.
func (gw *Gateway) handleChannelWebhookVerification(w http.ResponseWriter, r *http.Request, ch channel.Channel, channelName string) {
	// WeCom verification: GET with msg_signature, timestamp, nonce, echostr.
	echostr := r.URL.Query().Get("echostr")
	if echostr != "" {
		// Verify the signature if the channel supports it.
		type verifier interface {
			VerifySignature(timestamp, nonce, encryptedMsg, signature string) bool
		}
		if v, ok := ch.(verifier); ok {
			timestamp := r.URL.Query().Get("timestamp")
			nonce := r.URL.Query().Get("nonce")
			signature := r.URL.Query().Get("msg_signature")
			if signature != "" && !v.VerifySignature(timestamp, nonce, echostr, signature) {
				slog.Warn("channel webhook verification: signature mismatch", "channel", channelName)
				http.Error(w, "signature mismatch", http.StatusForbidden)
				return
			}
		}

		// Echo back the echostr to complete verification.
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte(echostr))
		return
	}

	// Unknown GET request — return 200 OK.
	w.WriteHeader(http.StatusOK)
}

// startPersistentChannels starts any channels that implement PersistentChannel
// (e.g. WhatsApp via whatsmeow).  These channels maintain their own persistent
// connections instead of receiving messages via HTTP webhooks.
func (gw *Gateway) startPersistentChannels(ctx context.Context) {
	for _, name := range gw.channels.List() {
		ch, _ := gw.channels.Get(name)
		pc, ok := ch.(channel.PersistentChannel)
		if !ok {
			continue
		}
		slog.Info("starting persistent channel", "channel", name)
		if err := pc.Start(ctx, func(msg *channel.Message) {
			// Route inbound messages through the same handler as webhooks.
			go gw.handleChannelMessage(ctx, ch, name, msg)
		}); err != nil {
			slog.Error("start persistent channel", "channel", name, "error", err)
		}
	}
}

// handleChannelQRCode returns the current QR code for a persistent channel
// that requires pairing (e.g. WhatsApp).
//
// By default returns JSON with qr_data.  Use ?format=image to get a PNG
// image that you can scan directly with your phone.
func (gw *Gateway) handleChannelQRCode(w http.ResponseWriter, r *http.Request) {
	channelName := r.PathValue("channelName")
	ch, ok := gw.channels.Get(channelName)
	if !ok {
		http.Error(w, "channel not found", http.StatusNotFound)
		return
	}

	type qrProvider interface {
		QRCode() (string, time.Time)
	}
	qp, ok := ch.(qrProvider)
	if !ok {
		http.Error(w, "channel does not support QR code pairing", http.StatusBadRequest)
		return
	}

	code, generated := qp.QRCode()
	if code == "" {
		gw.writeJSON(w, http.StatusOK, map[string]any{
			"status":   "no_qr_code",
			"message": "No QR code available. The channel may already be connected or not yet started.",
		})
		return
	}

	// Return PNG image if requested.
	if r.URL.Query().Get("format") == "image" {
		png, err := qrcode.Encode(code, qrcode.Medium, 512)
		if err != nil {
			http.Error(w, "failed to generate QR code image", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(png)
		return
	}

	// Default: return JSON with the raw data.
	gw.writeJSON(w, http.StatusOK, map[string]any{
		"status":    "qr_code_available",
		"qr_data":  code,
		"generated": generated.UTC().Format(time.RFC3339),
		"message":  "Scan this QR code with your WhatsApp app (Settings > Linked Devices > Link a device)",
	})
}

// handleChannelMessage runs the agent for a channel message and sends the
// response back.  This runs in a background goroutine so the webhook handler
// can return 200 OK immediately.
func (gw *Gateway) handleChannelMessage(parentCtx context.Context, ch channel.Channel, channelName string, msg *channel.Message) {
	ctx, cancel := context.WithTimeout(parentCtx, 5*time.Minute)
	defer cancel()

	var threadID string
	var s state.State
	var err error

	// Look up or create the thread for this conversation.
	if msg.ThreadID != "" {
		threadID = msg.ThreadID
		_, s, err = gw.store.GetThread(ctx, threadID)
		if err != nil {
			slog.Error("channel: load thread", "error", err, "thread_id", threadID)
			ch.SendMessage(ctx, msg.ChannelID, "Sorry, I couldn't load our conversation. Please try /new to start fresh.")
			return
		}
	} else {
		userID := msg.UserID
		if userID == "" {
			userID = "channel:" + channelName + ":" + msg.ChannelID
		}
		meta, err := gw.store.CreateThread(ctx, userID, map[string]any{
			"source":     "channel",
			"channel":    channelName,
			"channel_id": msg.ChannelID,
			"user_name":  msg.UserName,
			"channel_source": map[string]any{
				"type":     "im_channel",
				"provider": channelName,
			},
		})
		if err != nil {
			slog.Error("channel: create thread", "error", err)
			return
		}
		threadID = meta.ID
		s = state.State{}

		if gw.channelMappingStore != nil {
			if err := gw.channelMappingStore.SetThreadID(ctx, channelName, msg.ChannelID, threadID, "", userID); err != nil {
				slog.Warn("channel: save mapping", "error", err)
			}
		}
	}

	userMsg := message.NewUserMessage(msg.Text)
	userMsg = userMsg.SetAdditional("channel_type", msg.ChannelType)
	userMsg = userMsg.SetAdditional("channel_id", msg.ChannelID)
	userMsg = userMsg.SetAdditional("user_name", msg.UserName)
	s = s.Apply(state.StateUpdate{Messages: []message.Message{userMsg}})

	agentCfg := agent.Config{
		MaxIterations: gw.config.Agent.MaxIterations,
		SystemPrompt:  gw.config.Agent.SystemPrompt,
	}
	a := agent.New(gw.provider, gw.tools, gw.hooks, agentCfg)
	a.SetSubagentExecutor(gw.subExecutor)

	runID := fmt.Sprintf("run-%d", time.Now().UnixNano())
	j := journal.New(threadID, runID)
	j.Record(journal.EventTypeRunStart, journal.CategoryTrace,
		map[string]any{"chain": "channel_agent", "channel": channelName}, nil)
	runCtx := journal.WithJournal(ctx, j)

	runCtx, runCancel := context.WithCancel(runCtx)
	gw.activeRuns.Register(runID, runCancel)
	defer func() {
		gw.activeRuns.Unregister(runID)
		runCancel()
	}()

	if err := gw.store.CreateRun(ctx, threadID, runID, map[string]any{
		"source":  "channel",
		"channel": channelName,
	}); err != nil {
		slog.Error("channel: create run", "error", err)
	}

	result, err := a.Run(runCtx, s)
	if err != nil {
		slog.Error("channel: agent run", "error", err, "thread_id", threadID)
		gw.store.UpdateRunStatus(ctx, runID, "error")
		ch.SendMessage(ctx, msg.ChannelID, "Sorry, something went wrong processing your message.")
		j.Record(journal.EventTypeRunError, journal.CategoryTrace, err.Error(), nil)
		gw.flushJournal(ctx, j)
		return
	}

	if err := gw.store.UpdateThread(ctx, threadID, result); err != nil {
		slog.Error("channel: update thread", "error", err, "thread_id", threadID)
	}

	parentID, _ := gw.store.GetLatestCheckpointID(ctx, threadID)
	if _, err := gw.store.SaveCheckpoint(ctx, threadID, result, parentID); err != nil {
		slog.Warn("channel: save checkpoint", "error", err, "thread_id", threadID)
	}

	gw.store.UpdateRunStatus(ctx, runID, "success")

	j.Record(journal.EventTypeRunEnd, journal.CategoryTrace, nil, map[string]any{"status": "success"})
	gw.flushJournal(ctx, j)

	responseText := gw.lastAssistantText(result)
	if responseText == "" {
		responseText = "Done."
	}

	if msg.MessageID != "" {
		if editErr := ch.EditMessage(ctx, msg.ChannelID, msg.MessageID, responseText); editErr == nil {
			return
		}
	}

	if sendErr := ch.SendMessage(ctx, msg.ChannelID, responseText); sendErr != nil {
		slog.Error("channel: send response", "channel", channelName, "error", sendErr)
	}
}

// lastAssistantText returns the text of the last assistant message in the
// state, or empty string if none exists.
func (gw *Gateway) lastAssistantText(s state.State) string {
	for i := len(s.Messages) - 1; i >= 0; i-- {
		m := s.Messages[i]
		if m.Role == types.RoleAssistant {
			return m.Text()
		}
	}
	return ""
}

// handleListChannels returns the list of registered IM channels.
func (gw *Gateway) handleListChannels(w http.ResponseWriter, r *http.Request) {
	names := gw.channels.List()
	type channelInfo struct {
		Name        string `json:"name"`
		DisplayName string `json:"display_name"`
	}
	channels := make([]channelInfo, len(names))
	for i, name := range names {
		displayName := name
		switch name {
		case "feishu":
			displayName = "Feishu/Lark"
		case "slack":
			displayName = "Slack"
		case "telegram":
			displayName = "Telegram"
		case "discord":
			displayName = "Discord"
		case "dingtalk":
			displayName = "DingTalk"
		case "wechat":
			displayName = "WeChat Work"
		}
		channels[i] = channelInfo{Name: name, DisplayName: displayName}
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"channels": channels,
	})
}

// handleListChannelConnections returns all channel connections for the
// authenticated user.  When auth is disabled, returns an empty list
// (persistent channels like WhatsApp don't need stored connections).
func (gw *Gateway) handleListChannelConnections(w http.ResponseWriter, r *http.Request) {
	if gw.channelConnStore == nil {
		// No connection store — return empty list instead of 503.
		// This happens when auth is disabled (no per-user connections needed).
		gw.writeJSON(w, http.StatusOK, map[string]any{
			"connections": []any{},
		})
		return
	}

	userID := gw.authenticate(r)
	if userID == "" {
		// Auth disabled — return empty list.
		gw.writeJSON(w, http.StatusOK, map[string]any{
			"connections": []any{},
		})
		return
	}

	conns, err := gw.channelConnStore.ListConnections(r.Context(), userID)
	if err != nil {
		slog.Error("list channel connections", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"connections": conns,
	})
}

// handleDisconnectChannelConnection disconnects a channel connection.
func (gw *Gateway) handleDisconnectChannelConnection(w http.ResponseWriter, r *http.Request) {
	if gw.channelConnStore == nil {
		gw.writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "channel connections not available",
		})
		return
	}

	userID := gw.authenticate(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	connectionID := r.PathValue("connectionID")
	found, err := gw.channelConnStore.Disconnect(r.Context(), connectionID, userID)
	if err != nil {
		slog.Error("disconnect channel connection", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !found {
		http.Error(w, "connection not found", http.StatusNotFound)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// handleConnectChannel initiates a channel connection flow.
//
// For QR-based channels (e.g. WhatsApp), it returns a URL to the QR code PNG
// image that the frontend opens in a new tab so the user can scan it.
// For OAuth/binding-code channels, it returns a pairing code and instruction.
func (gw *Gateway) handleConnectChannel(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")

	// Validate provider is registered.
	ch, ok := gw.channels.Get(provider)
	if !ok {
		http.Error(w, "unknown channel provider", http.StatusNotFound)
		return
	}

	// Check if this channel supports QR code pairing.
	type qrProvider interface {
		QRCode() (string, time.Time)
	}
	if qp, ok := ch.(qrProvider); ok {
		code, _ := qp.QRCode()
		if code == "" {
			// QR code not yet available (channel may still be connecting).
			gw.writeJSON(w, http.StatusOK, map[string]any{
				"provider":    provider,
				"mode":        "qr_code",
				"url":         nil,
				"code":        "",
				"instruction": "QR code is being generated. Please try again in a few seconds.",
				"expires_in":  0,
			})
			return
		}

		// Build the QR code image URL relative to the current request.
		scheme := "http"
		if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
			scheme = "https"
		}
		qrImageURL := fmt.Sprintf("%s://%s/api/channels/%s/qr?format=image", scheme, r.Host, provider)

		gw.writeJSON(w, http.StatusOK, map[string]any{
			"provider":    provider,
			"mode":        "qr_code",
			"url":         qrImageURL,
			"code":        "",
			"instruction": "Scan the QR code with your WhatsApp app (Settings > Linked Devices > Link a device)",
			"expires_in":  60,
		})
		return
	}

	// OAuth / binding-code flow for webhook-based channels.
	if gw.channelOAuthStore == nil {
		gw.writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "channel connections not available",
		})
		return
	}

	userID := gw.authenticate(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	code := generateBindingCode()
	expiresAt := time.Now().Add(10 * time.Minute).UTC().Format("2006-01-02 15:04:05")

	state := &channel.OAuthState{
		State:       code,
		OwnerUserID: userID,
		Provider:    provider,
		ExpiresAt:   expiresAt,
	}

	inserted, err := gw.channelOAuthStore.Create(r.Context(), state, 5)
	if err != nil {
		slog.Error("create channel connect state", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !inserted {
		gw.writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error":   "too_many_pending",
			"message": "Too many pending connection codes. Wait for existing codes to expire.",
		})
		return
	}

	instruction := fmt.Sprintf("Send /connect %s to the Maia %s bot.", code, provider)

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"provider":    provider,
		"mode":        "binding_code",
		"code":        code,
		"instruction": instruction,
		"expires_in":  600,
	})
}

// handleListChannelMappings returns all channel-to-thread mappings.
// Requires admin access.
func (gw *Gateway) handleListChannelMappings(w http.ResponseWriter, r *http.Request) {
	if gw.channelMappingStore == nil {
		gw.writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "channel mappings not available",
		})
		return
	}

	userID := gw.authenticate(r)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	// Optional filter by channel.
	channelName := r.URL.Query().Get("channel")

	mappings, err := gw.channelMappingStore.List(r.Context(), channelName)
	if err != nil {
		slog.Error("list channel mappings", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	gw.writeJSON(w, http.StatusOK, map[string]any{
		"mappings": mappings,
	})
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// generateBindingCode creates a random binding code for channel connect flow.
func generateBindingCode() string {
	b := make([]byte, 12)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (gw *Gateway) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// writeSSE writes a single SSE frame in the Maia API format.
// Format: event: <event>\ndata: <json>\nid: <id>\n\n
func (gw *Gateway) writeSSE(w http.ResponseWriter, event string, data any, id int) {
	payload, err := json.Marshal(data)
	if err != nil {
		slog.Error("marshal SSE data", "error", err)
		return
	}
	fmt.Fprintf(w, "event: %s\ndata: %s\nid: %d\n\n", event, string(payload), id)
}

// Serve starts the HTTP server on the configured address.
func Serve(ctx context.Context, cfg config.Config, provider model.Provider, tools *tool.Registry, hooks hook.List, store Store, memStore *memory.Storage, subExec *subagent.Executor, mcpClient *mcp.Client, sandbox *builtin.Sandbox, tokenSigner *auth.TokenSigner, userStore auth.UserStoreInterface, skillStor *skill.Storage, oidcMgr *auth.OIDCManager, channels *channel.Registry) error {
	gw := New(cfg, provider, tools, hooks, store, memStore, subExec, mcpClient, sandbox, tokenSigner, userStore, skillStor, oidcMgr)

	// Use the channel registry from main.go (WhatsApp, Telegram, etc.).
	if channels != nil {
		gw.SetChannels(channels)
	}

	// Set up channel persistence stores if the database is available.
	if store != nil && store.DB() != nil {
		db := store.DB()
		gw.SetChannelStores(
			newDBMappingStore(db),
			newDBConnectionStore(db),
			newDBOAuthStateStore(db),
		)
	}

	// Set up tracing.
	gw.tracer = tracing.NewTracer(tracing.Config{
		Enabled:     cfg.Tracing.Enabled,
		ServiceName: cfg.Tracing.ServiceName,
		Endpoint:    cfg.Tracing.Endpoint,
		ExportLogs:  cfg.Tracing.ExportLogs,
	})
	if cfg.Tracing.Enabled {
		slog.Info("tracing enabled", "service", cfg.Tracing.ServiceName)
	}

	// Start persistent channels (e.g. WhatsApp via whatsmeow) that maintain
	// their own connections instead of using HTTP webhooks.
	gw.startPersistentChannels(ctx)

	addr := cfg.Server.Host + ":" + strconv.Itoa(cfg.Server.Port)
	slog.Info("gateway starting", "addr", addr)

	srv := &http.Server{
		Addr:         addr,
		Handler:      gw.Handler(),
		ReadTimeout:  cfg.Server.ReadTimeout,
		// WriteTimeout is intentionally set to 0 (no limit).  SSE streaming
		// connections can remain open for minutes while the agent processes
		// a request; a finite WriteTimeout would abort them mid-stream.
		WriteTimeout: 0,
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()

	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("gateway serve: %w", err)
	}
	return nil
}
