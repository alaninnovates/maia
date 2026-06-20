// Package auth implements authentication for the Maia gateway.
//
// The MVP supports:
//   - API key authentication (simple bearer token check)
//   - JWT session tokens (sign + verify with HMAC-SHA256)
//   - Local dev mode (auto-authenticate as "default-user")
//
// Future iterations will add OIDC/OAuth2, password auth, and CSRF protection.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// ---------------------------------------------------------------------------
// JWT-like token handling (HMAC-SHA256)
// ---------------------------------------------------------------------------

// TokenClaims holds the data embedded in a session token.
type TokenClaims struct {
	UserID    string `json:"sub"`
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp,omitempty"`
}

// TokenSigner creates and verifies session tokens using HMAC-SHA256.
type TokenSigner struct {
	secret   []byte
	duration time.Duration // 0 = no expiry
}

// NewTokenSigner creates a signer with the given secret key and token duration.
// If duration is 0, tokens never expire.
func NewTokenSigner(secret string, duration time.Duration) *TokenSigner {
	return &TokenSigner{
		secret:   []byte(secret),
		duration: duration,
	}
}

// CreateToken generates a signed token for the given user.
func (ts *TokenSigner) CreateToken(userID string) (string, error) {
	claims := TokenClaims{
		UserID:   userID,
		IssuedAt: time.Now().Unix(),
	}
	if ts.duration > 0 {
		claims.ExpiresAt = time.Now().Add(ts.duration).Unix()
	}

	payload, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("marshal claims: %w", err)
	}

	// Encode as base64url.
	payloadB64 := base64.RawURLEncoding.EncodeToString(payload)
	sig := ts.sign(payloadB64)

	return payloadB64 + "." + sig, nil
}

// VerifyToken checks a token and returns the embedded claims.
func (ts *TokenSigner) VerifyToken(token string) (*TokenClaims, error) {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid token format")
	}

	payloadB64, sig := parts[0], parts[1]

	// Verify signature.
	expectedSig := ts.sign(payloadB64)
	if !hmac.Equal([]byte(sig), []byte(expectedSig)) {
		return nil, fmt.Errorf("invalid token signature")
	}

	// Decode payload.
	payload, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return nil, fmt.Errorf("decode payload: %w", err)
	}

	var claims TokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, fmt.Errorf("unmarshal claims: %w", err)
	}

	// Check expiry.
	if claims.ExpiresAt > 0 && time.Now().Unix() > claims.ExpiresAt {
		return nil, fmt.Errorf("token expired")
	}

	return &claims, nil
}

func (ts *TokenSigner) sign(payload string) string {
	mac := hmac.New(sha256.New, ts.secret)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// ---------------------------------------------------------------------------
// API key authentication
// ---------------------------------------------------------------------------

// APIKeyAuth validates bearer tokens against a list of configured API keys.
type APIKeyAuth struct {
	keys map[string]bool
}

// NewAPIKeyAuth creates an API key validator from a list of keys.
func NewAPIKeyAuth(keys []string) *APIKeyAuth {
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		m[k] = true
	}
	return &APIKeyAuth{keys: m}
}

// Validate checks if a key is in the allowed set.
func (a *APIKeyAuth) Validate(key string) bool {
	return a.keys[key]
}

// ---------------------------------------------------------------------------
// User accounts (MVP: in-memory, future: database-backed)
// ---------------------------------------------------------------------------

// User represents an authenticated user.
type User struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Email        string `json:"email,omitempty"`
	Role         string `json:"role"` // "admin" or "user"
	PasswordHash string `json:"-"`    // bcrypt hash, never serialized
	Password     string `json:"-"`    // plaintext (legacy, for migration)
}

// UserStoreInterface is the interface for user account persistence.  Both the
// in-memory UserStore and the SQLite-backed store implement this interface.
type UserStoreInterface interface {
	// Create adds a new user.  Returns an error if the ID already exists.
	Create(user *User) error
	// Get returns a user by ID.
	Get(id string) (*User, bool)
	// Update updates a user's fields.
	Update(id string, updates User) error
	// AuthenticatePassword verifies a user's password.
	AuthenticatePassword(userID, password string) (*User, error)
	// ChangePassword updates a user's password after verifying the old one.
	ChangePassword(userID, oldPassword, newPassword string) error
	// HasAdmin returns true if at least one admin user exists.
	HasAdmin() bool
}

// UserStore manages user accounts in memory.
type UserStore struct {
	users map[string]*User
}

// NewUserStore creates an empty user store.
func NewUserStore() *UserStore {
	return &UserStore{
		users: make(map[string]*User),
	}
}

// Create adds a new user.  The Password field is hashed with bcrypt before
// storage.  Returns an error if the ID already exists.
func (s *UserStore) Create(user *User) error {
	if _, exists := s.users[user.ID]; exists {
		return fmt.Errorf("user %q already exists", user.ID)
	}

	// Hash the password if provided as plaintext.
	if user.Password != "" && user.PasswordHash == "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(user.Password), bcrypt.DefaultCost)
		if err != nil {
			return fmt.Errorf("hash password: %w", err)
		}
		user.PasswordHash = string(hash)
		user.Password = "" // Clear plaintext after hashing.
	}

	s.users[user.ID] = user
	return nil
}

// Get returns a user by ID.
func (s *UserStore) Get(id string) (*User, bool) {
	u, ok := s.users[id]
	return u, ok
}

// Update updates a user's fields.  Only non-empty fields are modified.
func (s *UserStore) Update(id string, updates User) error {
	u, ok := s.users[id]
	if !ok {
		return fmt.Errorf("user %q not found", id)
	}
	if updates.Name != "" {
		u.Name = updates.Name
	}
	if updates.Email != "" {
		u.Email = updates.Email
	}
	if updates.Role != "" {
		u.Role = updates.Role
	}
	return nil
}

// AuthenticatePassword checks a user's password (supports both bcrypt and
// legacy plaintext for backward compatibility).
func (s *UserStore) AuthenticatePassword(userID, password string) (*User, error) {
	u, ok := s.users[userID]
	if !ok {
		return nil, fmt.Errorf("user not found")
	}

	// If we have a bcrypt hash, use constant-time comparison.
	if u.PasswordHash != "" {
		if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)); err != nil {
			return nil, fmt.Errorf("invalid password")
		}
		return u, nil
	}

	// Legacy plaintext fallback (for users created before bcrypt).
	if u.Password != password {
		return nil, fmt.Errorf("invalid password")
	}

	// Upgrade the plaintext password to bcrypt on successful login.
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err == nil {
		u.PasswordHash = string(hash)
		u.Password = ""
	}

	return u, nil
}

// ChangePassword updates a user's password after verifying the old password.
func (s *UserStore) ChangePassword(userID, oldPassword, newPassword string) error {
	// Verify old password first.
	if _, err := s.AuthenticatePassword(userID, oldPassword); err != nil {
		return fmt.Errorf("current password incorrect")
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}

	u := s.users[userID]
	u.PasswordHash = string(hash)
	u.Password = ""
	return nil
}

// HasAdmin returns true if at least one admin user exists.
func (s *UserStore) HasAdmin() bool {
	for _, u := range s.users {
		if u.Role == "admin" {
			return true
		}
	}
	return false
}

// GenerateSecret creates a random secret key suitable for JWT signing.
func GenerateSecret() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// GenerateCSRFToken creates a deterministic CSRF token derived from a secret
// and a user identifier.  The same secret + user always produces the same
// token, so the double-submit cookie pattern works across requests.
func GenerateCSRFToken(secret, userID string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(userID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
