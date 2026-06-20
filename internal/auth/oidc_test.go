package auth

import (
	"testing"
	"time"
)

func TestGenerateCodeVerifier(t *testing.T) {
	verifier, err := GenerateCodeVerifier()
	if err != nil {
		t.Fatalf("GenerateCodeVerifier: %v", err)
	}
	if len(verifier) < 43 {
		t.Errorf("code verifier too short: %d chars", len(verifier))
	}
}

func TestDeriveCodeChallenge(t *testing.T) {
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	challenge := DeriveCodeChallenge(verifier)
	if challenge == "" {
		t.Error("code challenge should not be empty")
	}
	// Same verifier should produce same challenge.
	if DeriveCodeChallenge(verifier) != challenge {
		t.Error("code challenge should be deterministic")
	}
}

func TestStateManagerGenerateValidate(t *testing.T) {
	sm := NewStateManager(10 * time.Minute)

	state, err := sm.GenerateState("test-provider", "http://localhost:3000/callback", "test-verifier")
	if err != nil {
		t.Fatalf("GenerateState: %v", err)
	}
	if state == "" {
		t.Error("state should not be empty")
	}

	// Validate the state.
	entry, err := sm.ValidateState(state)
	if err != nil {
		t.Fatalf("ValidateState: %v", err)
	}
	if entry.ProviderID != "test-provider" {
		t.Errorf("ProviderID = %q, want test-provider", entry.ProviderID)
	}
	if entry.CodeVerifier != "test-verifier" {
		t.Errorf("CodeVerifier = %q, want test-verifier", entry.CodeVerifier)
	}
	if entry.RedirectURL != "http://localhost:3000/callback" {
		t.Errorf("RedirectURL = %q", entry.RedirectURL)
	}
}

func TestStateManagerReplay(t *testing.T) {
	sm := NewStateManager(10 * time.Minute)

	state, _ := sm.GenerateState("test", "", "")

	// First validation succeeds.
	_, err := sm.ValidateState(state)
	if err != nil {
		t.Fatalf("first ValidateState: %v", err)
	}

	// Second validation should fail (replay).
	_, err = sm.ValidateState(state)
	if err == nil {
		t.Error("expected error for replayed state")
	}
}

func TestStateManagerInvalid(t *testing.T) {
	sm := NewStateManager(10 * time.Minute)

	_, err := sm.ValidateState("nonexistent")
	if err == nil {
		t.Error("expected error for invalid state")
	}
}

func TestStateManagerExpired(t *testing.T) {
	sm := NewStateManager(1 * time.Millisecond)

	state, _ := sm.GenerateState("test", "", "")

	// Wait for state to expire.
	time.Sleep(10 * time.Millisecond)

	_, err := sm.ValidateState(state)
	if err == nil {
		t.Error("expected error for expired state")
	}
}

func TestOIDCClientAuthorizationURL(t *testing.T) {
	client := NewOIDCClient("test", OIDCProviderConfig{
		ClientID:     "my-client",
		RedirectURI:  "http://localhost:8002/api/auth/oidc/callback",
		AuthorizationEndpoint: "https://auth.example.com/authorize",
		Scopes:       []string{"openid", "email"},
		PKCEEnabled:  true,
	})

	url := client.AuthorizationURL("test-state", "test-challenge")
	if url == "" {
		t.Error("authorization URL should not be empty")
	}
	if !contains(url, "client_id=my-client") {
		t.Errorf("URL should contain client_id, got: %s", url)
	}
	if !contains(url, "state=test-state") {
		t.Errorf("URL should contain state, got: %s", url)
	}
	if !contains(url, "code_challenge=test-challenge") {
		t.Errorf("URL should contain code_challenge, got: %s", url)
	}
}

func TestOIDCClientScopes(t *testing.T) {
	// Default scopes.
	client := NewOIDCClient("test", OIDCProviderConfig{})
	scopes := client.scopes()
	if len(scopes) != 3 || scopes[0] != "openid" {
		t.Errorf("default scopes = %v, want [openid email profile]", scopes)
	}

	// Custom scopes.
	client2 := NewOIDCClient("test", OIDCProviderConfig{
		Scopes: []string{"openid", "custom"},
	})
	scopes2 := client2.scopes()
	if len(scopes2) != 2 || scopes2[1] != "custom" {
		t.Errorf("custom scopes = %v", scopes2)
	}
}

func TestOIDCClientDisplayName(t *testing.T) {
	client := NewOIDCClient("google", OIDCProviderConfig{DisplayName: "Google"})
	if client.DisplayName() != "Google" {
		t.Errorf("DisplayName = %q, want Google", client.DisplayName())
	}

	client2 := NewOIDCClient("google", OIDCProviderConfig{})
	if client2.DisplayName() != "google" {
		t.Errorf("DisplayName fallback = %q, want google", client2.DisplayName())
	}
}

func TestOIDCClientProvisionUser(t *testing.T) {
	store := NewUserStore()
	client := NewOIDCClient("test", OIDCProviderConfig{
		AutoCreateUsers:    true,
		AllowedEmailDomains: []string{"example.com"},
		AdminEmails:        []string{"admin@example.com"},
	})

	// User with allowed domain.
	user, err := client.ProvisionUser(&UserInfoClaims{
		Sub:   "123",
		Email: "user@example.com",
		Name:  "Test User",
	}, store)
	if err != nil {
		t.Fatalf("ProvisionUser: %v", err)
	}
	if user.Role != "user" {
		t.Errorf("Role = %q, want user", user.Role)
	}

	// Admin user.
	admin, err := client.ProvisionUser(&UserInfoClaims{
		Sub:   "456",
		Email: "admin@example.com",
		Name:  "Admin User",
	}, store)
	if err != nil {
		t.Fatalf("ProvisionUser admin: %v", err)
	}
	if admin.Role != "admin" {
		t.Errorf("Role = %q, want admin", admin.Role)
	}

	// Disallowed domain.
	_, err = client.ProvisionUser(&UserInfoClaims{
		Sub:   "789",
		Email: "user@evil.com",
		Name:  "Evil User",
	}, store)
	if err == nil {
		t.Error("expected error for disallowed domain")
	}
}

func TestOIDCClientProvisionUserNoAutoCreate(t *testing.T) {
	store := NewUserStore()
	client := NewOIDCClient("test", OIDCProviderConfig{
		AutoCreateUsers: false,
	})

	_, err := client.ProvisionUser(&UserInfoClaims{
		Sub:   "123",
		Email: "user@example.com",
		Name:  "Test",
	}, store)
	if err == nil {
		t.Error("expected error when auto_create_users is false")
	}
}

func TestOIDCClientProvisionUserMissingEmail(t *testing.T) {
	store := NewUserStore()
	client := NewOIDCClient("test", OIDCProviderConfig{
		AutoCreateUsers: true,
	})

	_, err := client.ProvisionUser(&UserInfoClaims{
		Sub:  "123",
		Name: "Test",
	}, store)
	if err == nil {
		t.Error("expected error for missing email")
	}
}

func TestOIDCManagerProviders(t *testing.T) {
	m := NewOIDCManager(OIDCConfig{
		Providers: map[string]OIDCProviderConfig{
			"google":  {Issuer: "https://accounts.google.com"},
			"keycloak": {Issuer: "https://auth.example.com"},
		},
	}, NewUserStore(), NewTokenSigner("secret", time.Hour))

	providers := m.Providers()
	if len(providers) != 2 {
		t.Errorf("expected 2 providers, got %d", len(providers))
	}
}

func TestOIDCManagerGetClient(t *testing.T) {
	m := NewOIDCManager(OIDCConfig{
		Providers: map[string]OIDCProviderConfig{
			"google": {Issuer: "https://accounts.google.com"},
		},
	}, NewUserStore(), NewTokenSigner("secret", time.Hour))

	client, ok := m.GetClient("google")
	if !ok {
		t.Error("expected to find google client")
	}
	if client.ProviderID() != "google" {
		t.Errorf("ProviderID = %q", client.ProviderID())
	}

	_, ok = m.GetClient("nonexistent")
	if ok {
		t.Error("should not find nonexistent provider")
	}
}

func TestOIDCManagerStartLogin(t *testing.T) {
	m := NewOIDCManager(OIDCConfig{
		Providers: map[string]OIDCProviderConfig{
			"test": {
				Issuer:                 "https://auth.example.com",
				ClientID:               "my-client",
				RedirectURI:            "http://localhost/callback",
				AuthorizationEndpoint:  "https://auth.example.com/authorize",
				PKCEEnabled:            true,
			},
		},
	}, NewUserStore(), NewTokenSigner("secret", time.Hour))

	url, err := m.StartLogin("test", "http://localhost:3000")
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	if url == "" {
		t.Error("expected non-empty authorization URL")
	}
	if !contains(url, "auth.example.com") {
		t.Errorf("URL should contain issuer domain: %s", url)
	}
}

func TestOIDCManagerStartLoginUnknownProvider(t *testing.T) {
	m := NewOIDCManager(OIDCConfig{}, NewUserStore(), NewTokenSigner("secret", time.Hour))

	_, err := m.StartLogin("unknown", "")
	if err == nil {
		t.Error("expected error for unknown provider")
	}
}

func TestDefaultOIDCConfig(t *testing.T) {
	cfg := DefaultOIDCConfig()
	if cfg.Enabled {
		t.Error("default should be disabled")
	}
	if cfg.Providers == nil {
		t.Error("providers map should be initialized")
	}
}

// helper
func contains(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
