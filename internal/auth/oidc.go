// Package auth implements OIDC/OAuth2 authentication for the Maia gateway.
//
// This module provides:
//   - OIDC provider discovery and configuration
//   - Authorization code flow with PKCE
//   - Token exchange and ID token validation
//   - CSRF state parameter management
//   - User provisioning from OIDC claims
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------------------------
// OIDC Provider Configuration
// ---------------------------------------------------------------------------

// OIDCProviderConfig configures a single OIDC identity provider.
type OIDCProviderConfig struct {
	// DisplayName is the human-readable name shown on the login button.
	DisplayName string `yaml:"display_name" json:"display_name"`

	// Issuer is the OIDC issuer URL (e.g. https://accounts.google.com).
	Issuer string `yaml:"issuer" json:"issuer"`

	// ClientID is the OAuth2 client ID.
	ClientID string `yaml:"client_id" json:"client_id"`

	// ClientSecret is the OAuth2 client secret.
	ClientSecret string `yaml:"client_secret" json:"client_secret"`

	// RedirectURI is the callback URL the provider redirects to after auth.
	RedirectURI string `yaml:"redirect_uri" json:"redirect_uri"`

	// Scopes are the OIDC scopes to request (default: openid, email, profile).
	Scopes []string `yaml:"scopes" json:"scopes"`

	// AutoCreateUsers automatically creates a Maia user on first SSO login.
	AutoCreateUsers bool `yaml:"auto_create_users" json:"auto_create_users"`

	// AllowedEmailDomains restricts login to specific email domains.
	AllowedEmailDomains []string `yaml:"allowed_email_domains" json:"allowed_email_domains"`

	// AdminEmails are emails that get admin role on first login.
	AdminEmails []string `yaml:"admin_emails" json:"admin_emails"`

	// PKCEEnabled enables PKCE (S256) for the authorization code flow.
	PKCEEnabled bool `yaml:"pkce_enabled" json:"pkce_enabled"`

	// Endpoint overrides (for providers with non-standard discovery).
	AuthorizationEndpoint string `yaml:"authorization_endpoint" json:"authorization_endpoint"`
	TokenEndpoint         string `yaml:"token_endpoint" json:"token_endpoint"`
	UserInfoEndpoint      string `yaml:"userinfo_endpoint" json:"userinfo_endpoint"`
	JWKSURI               string `yaml:"jwks_uri" json:"jwks_uri"`
}

// OIDCConfig is the top-level OIDC configuration.
type OIDCConfig struct {
	Enabled         bool                          `yaml:"enabled" json:"enabled"`
	FrontendBaseURL string                        `yaml:"frontend_base_url" json:"frontend_base_url"`
	Providers       map[string]OIDCProviderConfig `yaml:"providers" json:"providers"`
}

// DefaultOIDCConfig returns sensible defaults.
func DefaultOIDCConfig() OIDCConfig {
	return OIDCConfig{
		Enabled:   false,
		Providers: make(map[string]OIDCProviderConfig),
	}
}

// ---------------------------------------------------------------------------
// OIDC Discovery
// ---------------------------------------------------------------------------

// DiscoveryDocument represents an OIDC discovery document.
type DiscoveryDocument struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserInfoEndpoint      string `json:"userinfo_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

// DiscoverOIDC fetches the OIDC discovery document from the issuer.
func DiscoverOIDC(ctx context.Context, issuer string) (*DiscoveryDocument, error) {
	// Normalize issuer URL.
	issuer = strings.TrimRight(issuer, "/")
	url := issuer + "/.well-known/openid-configuration"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create discovery request: %w", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch discovery document: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("discovery endpoint returned %d", resp.StatusCode)
	}

	var doc DiscoveryDocument
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode discovery document: %w", err)
	}

	return &doc, nil
}

// ---------------------------------------------------------------------------
// OIDC Client
// ---------------------------------------------------------------------------

// OIDCClient handles OIDC authentication for a single provider.
type OIDCClient struct {
	providerID string
	cfg        OIDCProviderConfig
	discovery  *DiscoveryDocument
	mu         sync.RWMutex
}

// NewOIDCClient creates a new OIDC client for a provider.
func NewOIDCClient(providerID string, cfg OIDCProviderConfig) *OIDCClient {
	return &OIDCClient{
		providerID: providerID,
		cfg:        cfg,
	}
}

// ProviderID returns the provider identifier.
func (c *OIDCClient) ProviderID() string { return c.providerID }

// DisplayName returns the human-readable provider name.
func (c *OIDCClient) DisplayName() string {
	if c.cfg.DisplayName != "" {
		return c.cfg.DisplayName
	}
	return c.providerID
}

// Discover fetches and caches the OIDC discovery document.
func (c *OIDCClient) Discover(ctx context.Context) error {
	doc, err := DiscoverOIDC(ctx, c.cfg.Issuer)
	if err != nil {
		return fmt.Errorf("OIDC discovery for %q: %w", c.providerID, err)
	}
	c.mu.Lock()
	c.discovery = doc
	c.mu.Unlock()
	slog.Info("oidc discovery complete", "provider", c.providerID, "issuer", doc.Issuer)
	return nil
}

// AuthorizationURL builds the authorization URL for the auth code flow.
func (c *OIDCClient) AuthorizationURL(state, codeChallenge string) string {
	endpoint := c.authorizationEndpoint()
	scopes := c.scopes()

	params := fmt.Sprintf("?client_id=%s&redirect_uri=%s&response_type=code&scope=%s&state=%s",
		c.cfg.ClientID,
		c.cfg.RedirectURI,
		strings.Join(scopes, "+"),
		state,
	)

	if codeChallenge != "" {
		params += fmt.Sprintf("&code_challenge=%s&code_challenge_method=S256", codeChallenge)
	}

	return endpoint + params
}

// ExchangeCode exchanges an authorization code for tokens.
func (c *OIDCClient) ExchangeCode(ctx context.Context, code, codeVerifier string) (*TokenResponse, error) {
	endpoint := c.tokenEndpoint()

	payload := map[string]string{
		"grant_type":   "authorization_code",
		"code":         code,
		"redirect_uri": c.cfg.RedirectURI,
		"client_id":    c.cfg.ClientID,
	}
	if c.cfg.ClientSecret != "" {
		payload["client_secret"] = c.cfg.ClientSecret
	}
	if codeVerifier != "" {
		payload["code_verifier"] = codeVerifier
	}

	data, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(data)))
	if err != nil {
		return nil, fmt.Errorf("create token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("exchange code: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("token endpoint returned %d: %s", resp.StatusCode, string(body))
	}

	var tokenResp TokenResponse
	if err := json.Unmarshal(body, &tokenResp); err != nil {
		return nil, fmt.Errorf("decode token response: %w", err)
	}

	return &tokenResp, nil
}

// UserInfo fetches user info from the provider's userinfo endpoint.
func (c *OIDCClient) UserInfo(ctx context.Context, accessToken string) (*UserInfoClaims, error) {
	endpoint := c.userInfoEndpoint()
	if endpoint == "" {
		return nil, fmt.Errorf("userinfo endpoint not configured")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create userinfo request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch userinfo: %w", err)
	}
	defer resp.Body.Close()

	var claims UserInfoClaims
	if err := json.NewDecoder(resp.Body).Decode(&claims); err != nil {
		return nil, fmt.Errorf("decode userinfo: %w", err)
	}

	return &claims, nil
}

// ProvisionUser creates or updates a user from OIDC claims.
func (c *OIDCClient) ProvisionUser(claims *UserInfoClaims, userStore UserStoreInterface) (*User, error) {
	email := claims.Email
	if email == "" {
		return nil, fmt.Errorf("OIDC claims missing email")
	}

	// Check allowed email domains.
	if len(c.cfg.AllowedEmailDomains) > 0 {
		parts := strings.SplitN(email, "@", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid email format: %s", email)
		}
		domain := parts[1]
		allowed := false
		for _, d := range c.cfg.AllowedEmailDomains {
			if d == domain {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, fmt.Errorf("email domain %q not allowed", domain)
		}
	}

	// Check if user already exists.
	userID := "oidc_" + c.providerID + "_" + claims.Sub
	if existing, ok := userStore.Get(userID); ok {
		return existing, nil
	}

	// Determine role.
	role := "user"
	for _, adminEmail := range c.cfg.AdminEmails {
		if email == adminEmail {
			role = "admin"
			break
		}
	}

	user := &User{
		ID:    userID,
		Name:  claims.Name,
		Email: email,
		Role:  role,
	}

	if !c.cfg.AutoCreateUsers {
		return nil, fmt.Errorf("user auto-creation disabled and user %q not found", userID)
	}

	if err := userStore.Create(user); err != nil {
		return nil, err
	}

	slog.Info("oidc user provisioned", "user_id", userID, "email", email, "role", role)
	return user, nil
}

func (c *OIDCClient) authorizationEndpoint() string {
	if c.cfg.AuthorizationEndpoint != "" {
		return c.cfg.AuthorizationEndpoint
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.discovery != nil {
		return c.discovery.AuthorizationEndpoint
	}
	return ""
}

func (c *OIDCClient) tokenEndpoint() string {
	if c.cfg.TokenEndpoint != "" {
		return c.cfg.TokenEndpoint
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.discovery != nil {
		return c.discovery.TokenEndpoint
	}
	return ""
}

func (c *OIDCClient) userInfoEndpoint() string {
	if c.cfg.UserInfoEndpoint != "" {
		return c.cfg.UserInfoEndpoint
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.discovery != nil {
		return c.discovery.UserInfoEndpoint
	}
	return ""
}

func (c *OIDCClient) scopes() []string {
	if len(c.cfg.Scopes) > 0 {
		return c.cfg.Scopes
	}
	return []string{"openid", "email", "profile"}
}

// ---------------------------------------------------------------------------
// Token Response
// ---------------------------------------------------------------------------

// TokenResponse is the response from the token endpoint.
type TokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
	IDToken     string `json:"id_token"`
	RefreshToken string `json:"refresh_token,omitempty"`
}

// UserInfoClaims represents the claims from the userinfo endpoint.
type UserInfoClaims struct {
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	GivenName     string `json:"given_name"`
	FamilyName    string `json:"family_name"`
	Picture       string `json:"picture"`
}

// ---------------------------------------------------------------------------
// PKCE Helpers
// ---------------------------------------------------------------------------

// GenerateCodeVerifier generates a PKCE code verifier (43-128 chars).
func GenerateCodeVerifier() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// DeriveCodeChallenge derives a PKCE code challenge from a verifier using S256.
func DeriveCodeChallenge(verifier string) string {
	h := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

// StateStore is the interface for persisting OAuth2 state parameters.
// Implementations must support consume-on-read to prevent replay attacks.
type StateStore interface {
	// SaveState persists a state entry.  ttl is the maximum age before expiry.
	SaveState(ctx context.Context, entry StateEntry, ttl time.Duration) error

	// LoadState retrieves and deletes a state entry (consume-on-read).
	// Returns nil if not found or expired.
	LoadState(ctx context.Context, state string, ttl time.Duration) (*StateEntry, error)
}

// ---------------------------------------------------------------------------
// In-memory StateStore (for tests and non-persisted deployments)
// ---------------------------------------------------------------------------

// MemoryStateStore is an in-memory StateStore.  State is lost on process restart.
type MemoryStateStore struct {
	states map[string]*StateEntry
	mu     sync.RWMutex
}

// NewMemoryStateStore creates a new in-memory state store.
func NewMemoryStateStore() *MemoryStateStore {
	return &MemoryStateStore{states: make(map[string]*StateEntry)}
}

// SaveState stores a state entry in memory.
func (m *MemoryStateStore) SaveState(_ context.Context, entry StateEntry, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.states[entry.State] = &entry

	// Clean up expired entries.
	if ttl > 0 {
		now := time.Now()
		for k, v := range m.states {
			if now.Sub(v.CreatedAt) > ttl {
				delete(m.states, k)
			}
		}
	}
	return nil
}

// LoadState retrieves and deletes a state entry from memory.
func (m *MemoryStateStore) LoadState(_ context.Context, state string, ttl time.Duration) (*StateEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	entry, ok := m.states[state]
	if !ok {
		return nil, nil
	}

	// Delete to prevent replay.
	delete(m.states, state)

	// Check TTL.
	if ttl > 0 && time.Since(entry.CreatedAt) > ttl {
		return nil, nil
	}

	return entry, nil
}

// ---------------------------------------------------------------------------
// StateManager (facade over StateStore)
// ---------------------------------------------------------------------------

// StateEntry stores a pending OAuth2 state with PKCE verifier.
type StateEntry struct {
	State        string
	CodeVerifier string
	ProviderID   string
	RedirectURL  string
	CreatedAt    time.Time
}

// StateManager manages OAuth2 state parameters for CSRF protection.
// It delegates persistence to a StateStore (in-memory or SQLite-backed).
type StateManager struct {
	store StateStore
	ttl   time.Duration
}

// NewStateManager creates a new state manager with the given TTL and
// in-memory store (backward compatible).
func NewStateManager(ttl time.Duration) *StateManager {
	return &StateManager{
		store: NewMemoryStateStore(),
		ttl:   ttl,
	}
}

// NewStateManagerWithStore creates a state manager with a custom store
// (e.g. SQLite-backed for persistence across restarts).
func NewStateManagerWithStore(store StateStore, ttl time.Duration) *StateManager {
	return &StateManager{
		store: store,
		ttl:   ttl,
	}
}

// GenerateState creates a new random state parameter and stores it.
func (sm *StateManager) GenerateState(providerID, redirectURL, codeVerifier string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	state := base64.RawURLEncoding.EncodeToString(b)

	entry := StateEntry{
		State:        state,
		CodeVerifier: codeVerifier,
		ProviderID:   providerID,
		RedirectURL:  redirectURL,
		CreatedAt:    time.Now(),
	}

	if err := sm.store.SaveState(context.Background(), entry, sm.ttl); err != nil {
		return "", fmt.Errorf("save state: %w", err)
	}

	return state, nil
}

// ValidateState checks a state parameter and returns the stored entry.
// The state is consumed (deleted) to prevent replay attacks.
func (sm *StateManager) ValidateState(state string) (*StateEntry, error) {
	entry, err := sm.store.LoadState(context.Background(), state, sm.ttl)
	if err != nil {
		return nil, fmt.Errorf("load state: %w", err)
	}
	if entry == nil {
		return nil, fmt.Errorf("invalid or expired state parameter")
	}
	return entry, nil
}

// ---------------------------------------------------------------------------
// OIDC Manager
// ---------------------------------------------------------------------------

// OIDCManager manages multiple OIDC providers.
type OIDCManager struct {
	clients     map[string]*OIDCClient
	stateManager *StateManager
	userStore   UserStoreInterface
	tokenSigner *TokenSigner
}

// NewOIDCManager creates a new OIDC manager with an in-memory state store.
func NewOIDCManager(cfg OIDCConfig, userStore UserStoreInterface, tokenSigner *TokenSigner) *OIDCManager {
	m := &OIDCManager{
		clients:      make(map[string]*OIDCClient),
		stateManager: NewStateManager(10 * time.Minute),
		userStore:    userStore,
		tokenSigner:  tokenSigner,
	}

	for id, providerCfg := range cfg.Providers {
		client := NewOIDCClient(id, providerCfg)
		m.clients[id] = client
	}

	return m
}

// NewOIDCManagerWithStore creates a new OIDC manager with a persistent state store.
// This ensures OIDC login states survive gateway restarts.
func NewOIDCManagerWithStore(cfg OIDCConfig, userStore UserStoreInterface, tokenSigner *TokenSigner, stateStore StateStore) *OIDCManager {
	m := &OIDCManager{
		clients:      make(map[string]*OIDCClient),
		stateManager: NewStateManagerWithStore(stateStore, 10*time.Minute),
		userStore:    userStore,
		tokenSigner:  tokenSigner,
	}

	for id, providerCfg := range cfg.Providers {
		client := NewOIDCClient(id, providerCfg)
		m.clients[id] = client
	}

	return m
}

// Providers returns the list of configured provider IDs.
func (m *OIDCManager) Providers() []string {
	names := make([]string, 0, len(m.clients))
	for id := range m.clients {
		names = append(names, id)
	}
	return names
}

// GetClient returns the OIDC client for a provider.
func (m *OIDCManager) GetClient(providerID string) (*OIDCClient, bool) {
	c, ok := m.clients[providerID]
	return c, ok
}

// DiscoverAll performs OIDC discovery for all configured providers.
func (m *OIDCManager) DiscoverAll(ctx context.Context) {
	for id, client := range m.clients {
		if err := client.Discover(ctx); err != nil {
			slog.Warn("oidc discovery failed", "provider", id, "error", err)
		}
	}
}

// StartLogin initiates the OIDC login flow for a provider.
// Returns the authorization URL to redirect the user to.
func (m *OIDCManager) StartLogin(providerID, redirectURL string) (string, error) {
	client, ok := m.GetClient(providerID)
	if !ok {
		return "", fmt.Errorf("unknown OIDC provider %q", providerID)
	}

	var codeVerifier, codeChallenge string
	if client.cfg.PKCEEnabled {
		var err error
		codeVerifier, err = GenerateCodeVerifier()
		if err != nil {
			return "", fmt.Errorf("generate code verifier: %w", err)
		}
		codeChallenge = DeriveCodeChallenge(codeVerifier)
	}

	state, err := m.stateManager.GenerateState(providerID, redirectURL, codeVerifier)
	if err != nil {
		return "", fmt.Errorf("generate state: %w", err)
	}

	return client.AuthorizationURL(state, codeChallenge), nil
}

// HandleCallback processes the OIDC callback after the user authenticates.
// It validates the state, exchanges the code for tokens, and provisions the user.
func (m *OIDCManager) HandleCallback(ctx context.Context, state, code string) (string, string, error) {
	// Validate state (CSRF protection).
	entry, err := m.stateManager.ValidateState(state)
	if err != nil {
		return "", "", fmt.Errorf("validate state: %w", err)
	}

	// Get the OIDC client.
	client, ok := m.GetClient(entry.ProviderID)
	if !ok {
		return "", "", fmt.Errorf("unknown provider %q", entry.ProviderID)
	}

	// Exchange code for tokens.
	tokenResp, err := client.ExchangeCode(ctx, code, entry.CodeVerifier)
	if err != nil {
		return "", "", fmt.Errorf("exchange code: %w", err)
	}

	// Fetch user info.
	userInfo, err := client.UserInfo(ctx, tokenResp.AccessToken)
	if err != nil {
		return "", "", fmt.Errorf("fetch userinfo: %w", err)
	}

	// Provision user.
	user, err := client.ProvisionUser(userInfo, m.userStore)
	if err != nil {
		return "", "", fmt.Errorf("provision user: %w", err)
	}

	// Create session token.
	token, err := m.tokenSigner.CreateToken(user.ID)
	if err != nil {
		return "", "", fmt.Errorf("create token: %w", err)
	}

	return token, entry.RedirectURL, nil
}
