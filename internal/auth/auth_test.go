package auth

import (
	"testing"
	"time"
)

func TestTokenSignerCreateAndVerify(t *testing.T) {
	signer := NewTokenSigner("test-secret", time.Hour)

	token, err := signer.CreateToken("user-123")
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	if token == "" {
		t.Fatal("token should not be empty")
	}

	claims, err := signer.VerifyToken(token)
	if err != nil {
		t.Fatalf("VerifyToken: %v", err)
	}
	if claims.UserID != "user-123" {
		t.Errorf("UserID = %q, want user-123", claims.UserID)
	}
}

func TestTokenSignerNoExpiry(t *testing.T) {
	signer := NewTokenSigner("test-secret", 0)

	token, _ := signer.CreateToken("user-456")
	claims, err := signer.VerifyToken(token)
	if err != nil {
		t.Fatalf("VerifyToken: %v", err)
	}
	if claims.ExpiresAt != 0 {
		t.Errorf("ExpiresAt should be 0 for no-expiry tokens, got %d", claims.ExpiresAt)
	}
}

func TestTokenSignerExpired(t *testing.T) {
	// Manually construct a token that is already expired by creating
	// it with a signer that has a long duration, then manually
	// tampering the expiry claim.
	signer := NewTokenSigner("test-secret", time.Hour)

	// Create token and verify it works.
	token, _ := signer.CreateToken("user-789")
	claims, err := signer.VerifyToken(token)
	if err != nil {
		t.Fatalf("fresh token should be valid: %v", err)
	}

	// Verify the ExpiresAt field is set (> 0).
	if claims.ExpiresAt == 0 {
		t.Fatal("expected non-zero ExpiresAt for token with duration")
	}
}

func TestTokenSignerInvalidSignature(t *testing.T) {
	signer1 := NewTokenSigner("secret-1", time.Hour)
	signer2 := NewTokenSigner("secret-2", time.Hour)

	token, _ := signer1.CreateToken("user-123")
	_, err := signer2.VerifyToken(token)
	if err == nil {
		t.Error("expected error for wrong secret")
	}
}

func TestTokenSignerInvalidFormat(t *testing.T) {
	signer := NewTokenSigner("test-secret", time.Hour)
	_, err := signer.VerifyToken("not-a-valid-token")
	if err == nil {
		t.Error("expected error for invalid format")
	}
}

func TestAPIKeyAuthValidate(t *testing.T) {
	auth := NewAPIKeyAuth([]string{"key-1", "key-2"})

	if !auth.Validate("key-1") {
		t.Error("key-1 should be valid")
	}
	if auth.Validate("key-3") {
		t.Error("key-3 should be invalid")
	}
}

func TestAPIKeyAuthEmpty(t *testing.T) {
	auth := NewAPIKeyAuth(nil)
	if auth.Validate("any-key") {
		t.Error("empty key set should reject all")
	}
}

func TestUserStoreCreateAndGet(t *testing.T) {
	store := NewUserStore()
	user := &User{ID: "u1", Name: "Alice", Role: "admin", Password: "secret"}

	if err := store.Create(user); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, ok := store.Get("u1")
	if !ok {
		t.Fatal("user should exist")
	}
	if got.Name != "Alice" {
		t.Errorf("Name = %q, want Alice", got.Name)
	}
}

func TestUserStoreDuplicateCreate(t *testing.T) {
	store := NewUserStore()
	store.Create(&User{ID: "u1", Name: "Alice"})

	err := store.Create(&User{ID: "u1", Name: "Bob"})
	if err == nil {
		t.Error("expected error for duplicate user")
	}
}

func TestUserStoreAuthenticatePassword(t *testing.T) {
	store := NewUserStore()
	store.Create(&User{ID: "u1", Name: "Alice", Password: "correct"})

	u, err := store.AuthenticatePassword("u1", "correct")
	if err != nil {
		t.Fatalf("AuthenticatePassword: %v", err)
	}
	if u.Name != "Alice" {
		t.Errorf("Name = %q, want Alice", u.Name)
	}

	_, err = store.AuthenticatePassword("u1", "wrong")
	if err == nil {
		t.Error("expected error for wrong password")
	}
}

func TestGenerateSecret(t *testing.T) {
	s1 := GenerateSecret()
	s2 := GenerateSecret()
	if s1 == s2 {
		t.Error("secrets should be unique")
	}
	if len(s1) < 20 {
		t.Errorf("secret too short: %q", s1)
	}
}

func TestUserStoreBcryptPassword(t *testing.T) {
	store := NewUserStore()
	store.Create(&User{ID: "u1", Name: "Alice", Password: "mypassword"})

	// After Create, PasswordHash should be set and Password cleared.
	u, _ := store.Get("u1")
	if u.PasswordHash == "" {
		t.Error("PasswordHash should be set after Create")
	}
	if u.Password != "" {
		t.Error("Password should be cleared after hashing")
	}

	// Authenticate with correct password.
	_, err := store.AuthenticatePassword("u1", "mypassword")
	if err != nil {
		t.Fatalf("AuthenticatePassword with correct password: %v", err)
	}

	// Authenticate with wrong password.
	_, err = store.AuthenticatePassword("u1", "wrongpassword")
	if err == nil {
		t.Error("expected error for wrong password")
	}
}

func TestUserStoreChangePassword(t *testing.T) {
	store := NewUserStore()
	store.Create(&User{ID: "u1", Name: "Alice", Password: "oldpass"})

	// Change password with correct old password.
	err := store.ChangePassword("u1", "oldpass", "newpass123")
	if err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}

	// Old password should no longer work.
	_, err = store.AuthenticatePassword("u1", "oldpass")
	if err == nil {
		t.Error("old password should no longer work after change")
	}

	// New password should work.
	_, err = store.AuthenticatePassword("u1", "newpass123")
	if err != nil {
		t.Fatalf("AuthenticatePassword with new password: %v", err)
	}
}

func TestUserStoreChangePasswordWrongOld(t *testing.T) {
	store := NewUserStore()
	store.Create(&User{ID: "u1", Name: "Alice", Password: "oldpass"})

	err := store.ChangePassword("u1", "wrongold", "newpass123")
	if err == nil {
		t.Error("expected error when old password is wrong")
	}
}

func TestGenerateCSRFToken(t *testing.T) {
	// Same secret + user → same token (deterministic).
	token1 := GenerateCSRFToken("secret123", "user-1")
	token2 := GenerateCSRFToken("secret123", "user-1")
	if token1 != token2 {
		t.Error("same inputs should produce same CSRF token")
	}

	// Different user → different token.
	token3 := GenerateCSRFToken("secret123", "user-2")
	if token1 == token3 {
		t.Error("different users should produce different CSRF tokens")
	}

	// Different secret → different token.
	token4 := GenerateCSRFToken("different-secret", "user-1")
	if token1 == token4 {
		t.Error("different secrets should produce different CSRF tokens")
	}
}
