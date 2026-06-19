package mcp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTransportType(t *testing.T) {
	tests := []struct {
		name      string
		cfg       MCPServerConfig
		want      string
	}{
		{"default", MCPServerConfig{}, "stdio"},
		{"type_set", MCPServerConfig{Type: "sse"}, "sse"},
		{"transport_alias", MCPServerConfig{Transport: "http"}, "http"},
		{"type_priority", MCPServerConfig{Type: "stdio", Transport: "http"}, "stdio"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.TransportType(); got != tt.want {
				t.Errorf("TransportType() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoadExtensionsConfigMissing(t *testing.T) {
	cfg, err := LoadExtensionsConfig("/nonexistent/path.json")
	if err != nil {
		t.Fatalf("expected no error for missing file, got: %v", err)
	}
	if len(cfg.MCPServers) != 0 {
		t.Errorf("expected empty servers, got %d", len(cfg.MCPServers))
	}
	if len(cfg.Skills) != 0 {
		t.Errorf("expected empty skills, got %d", len(cfg.Skills))
	}
}

func TestLoadExtensionsConfigValid(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "extensions_config.json")
	content := `{
		"mcpServers": {
			"test-server": {
				"enabled": true,
				"command": "test-cmd",
				"args": ["--flag"],
				"env": {"API_KEY": "$TEST_API_KEY"}
			},
			"disabled-server": {
				"enabled": false,
				"command": "other"
			}
		},
		"skills": {
			"web-search": {"enabled": true},
			"code-gen": {"enabled": false}
		}
	}`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := LoadExtensionsConfig(path)
	if err != nil {
		t.Fatalf("LoadExtensionsConfig: %v", err)
	}

	if len(cfg.MCPServers) != 2 {
		t.Errorf("expected 2 servers, got %d", len(cfg.MCPServers))
	}
	if cfg.MCPServers["test-server"].Command != "test-cmd" {
		t.Errorf("command = %q", cfg.MCPServers["test-server"].Command)
	}
	if len(cfg.MCPServers["test-server"].Args) != 1 || cfg.MCPServers["test-server"].Args[0] != "--flag" {
		t.Errorf("args = %v", cfg.MCPServers["test-server"].Args)
	}

	enabled := cfg.EnabledMCPServers()
	if len(enabled) != 1 {
		t.Fatalf("expected 1 enabled server, got %d", len(enabled))
	}
	if _, ok := enabled["test-server"]; !ok {
		t.Error("test-server should be enabled")
	}

	skills := cfg.EnabledSkillNames()
	if len(skills) != 1 || skills[0] != "web-search" {
		t.Errorf("enabled skills = %v", skills)
	}
}

func TestLoadExtensionsConfigInvalidJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	os.WriteFile(path, []byte("{invalid}"), 0644)

	_, err := LoadExtensionsConfig(path)
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestExpandEnv(t *testing.T) {
	os.Setenv("TEST_MCP_KEY", "secret123")
	defer os.Unsetenv("TEST_MCP_KEY")

	env := map[string]string{
		"API_KEY": "$TEST_MCP_KEY",
		"OTHER":   "${TEST_MCP_KEY}",
		"STATIC":  "hello",
	}

	result := ExpandEnv(env)
	if result["API_KEY"] != "secret123" {
		t.Errorf("API_KEY = %q, want %q", result["API_KEY"], "secret123")
	}
	if result["OTHER"] != "secret123" {
		t.Errorf("OTHER = %q, want %q", result["OTHER"], "secret123")
	}
	if result["STATIC"] != "hello" {
		t.Errorf("STATIC = %q, want %q", result["STATIC"], "hello")
	}
}

func TestValidateServer(t *testing.T) {
	tests := []struct {
		name    string
		srvName string
		cfg     MCPServerConfig
		wantErr bool
	}{
		{
			"valid_stdio", "test", MCPServerConfig{Command: "cmd"},
			false,
		},
		{
			"missing_command", "test", MCPServerConfig{},
			true,
		},
		{
			"empty_command", "test", MCPServerConfig{Command: "  "},
			true,
		},
		{
			"valid_sse", "test", MCPServerConfig{Type: "sse", URL: "http://localhost:8080"},
			false,
		},
		{
			"missing_url", "test", MCPServerConfig{Type: "sse"},
			true,
		},
		{
			"invalid_transport", "test", MCPServerConfig{Type: "websocket"},
			true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateServer(tt.srvName, tt.cfg)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateServer() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
