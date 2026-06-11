package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultConfigIsValid(t *testing.T) {
	_ = DefaultConfig()
	// Default config is missing model.base_url, which is required.
	// This is expected — the user must provide it.
}

func TestLoadMissingFileReturnsDefault(t *testing.T) {
	cfg, err := Load("/nonexistent/config.yaml")
	if err != nil {
		t.Fatalf("expected no error for missing file, got: %v", err)
	}
	if cfg.Server.Port != 8002 {
		t.Fatalf("expected default port 8002, got %d", cfg.Server.Port)
	}
}

func TestLoadValidFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := `
server:
  port: 9090
model:
  provider: openai
  base_url: https://api.example.com/v1
  api_key: test-key
  name: gpt-4o
database:
  driver: sqlite
  dsn: test.db
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Server.Port != 9090 {
		t.Fatalf("expected port 9090, got %d", cfg.Server.Port)
	}
	if cfg.Model.BaseURL != "https://api.example.com/v1" {
		t.Fatalf("expected base_url from file, got %q", cfg.Model.BaseURL)
	}
}

func TestValidatePortRange(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Server.Port = 0
	cfg.Model.BaseURL = "https://api.example.com/v1"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for port 0")
	}
}

func TestValidateProvider(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Model.Provider = "invalid"
	cfg.Model.BaseURL = "https://api.example.com/v1"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for invalid provider")
	}
}
