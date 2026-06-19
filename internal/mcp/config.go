// Package mcp implements a Model Context Protocol client for discovering and
// calling tools on external MCP servers.
//
// MCP servers are configured in extensions_config.json and communicate via
// JSON-RPC 2.0.  The Go implementation supports:
//
//   - stdio transport: spawn a subprocess and communicate over stdin/stdout
//   - Tool discovery at startup via the tools/list method
//   - Tool execution via the tools/call method
//   - Persistent sessions (one subprocess per server, reused across calls)
//
// This is a simplified  The Python
// version adds session pooling, OAuth interceptors, SSE/HTTP transport, and
// file-path rewriting; those features are deferred to a later phase.
package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// ---------------------------------------------------------------------------
// Configuration
// ---------------------------------------------------------------------------

// ExtensionsConfig is the top-level extensions configuration loaded from
// extensions_config.json.
type ExtensionsConfig struct {
	MCPServers map[string]MCPServerConfig `json:"mcpServers"`
	Skills     map[string]SkillConfig     `json:"skills"`
}

// MCPServerConfig configures a single MCP server.
type MCPServerConfig struct {
	Enabled     bool              `json:"enabled"`
	Type        string            `json:"type"`    // "stdio" (default), "sse", "http"
	Transport   string            `json:"transport"` // alias for Type
	Command     string            `json:"command"` // for stdio: the executable
	Args        []string          `json:"args"`    // for stdio: command arguments
	Env         map[string]string `json:"env"`     // environment variables
	URL         string            `json:"url"`     // for sse/http: server URL
	Headers     map[string]string `json:"headers"` // for sse/http: HTTP headers
	Description string            `json:"description"`
}

// SkillConfig configures a skill's enabled state.
type SkillConfig struct {
	Enabled bool `json:"enabled"`
}

// TransportType returns the effective transport type, resolving the
// "transport" alias for "type".
func (c MCPServerConfig) TransportType() string {
	if c.Type != "" {
		return c.Type
	}
	if c.Transport != "" {
		return c.Transport
	}
	return "stdio"
}

// LoadExtensionsConfig reads and parses the extensions config file.
// If the file does not exist, returns an empty config (no error).
func LoadExtensionsConfig(path string) (*ExtensionsConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &ExtensionsConfig{
				MCPServers: make(map[string]MCPServerConfig),
				Skills:     make(map[string]SkillConfig),
			}, nil
		}
		return nil, fmt.Errorf("read extensions config: %w", err)
	}

	var cfg ExtensionsConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse extensions config: %w", err)
	}

	if cfg.MCPServers == nil {
		cfg.MCPServers = make(map[string]MCPServerConfig)
	}
	if cfg.Skills == nil {
		cfg.Skills = make(map[string]SkillConfig)
	}

	return &cfg, nil
}

// EnabledMCPServers returns only the enabled MCP servers.
func (c *ExtensionsConfig) EnabledMCPServers() map[string]MCPServerConfig {
	result := make(map[string]MCPServerConfig)
	for name, srv := range c.MCPServers {
		if srv.Enabled {
			result[name] = srv
		}
	}
	return result
}

// EnabledSkillNames returns the names of enabled skills.
func (c *ExtensionsConfig) EnabledSkillNames() []string {
	var names []string
	for name, skill := range c.Skills {
		if skill.Enabled {
			names = append(names, name)
		}
	}
	return names
}

// ExpandEnv replaces $NAME or ${NAME} in environment variable values
// with the corresponding environment variable.
func ExpandEnv(env map[string]string) map[string]string {
	result := make(map[string]string, len(env))
	for k, v := range env {
		result[k] = os.ExpandEnv(v)
	}
	return result
}

// ValidateServer checks that a server config has the required fields
// for its transport type.
func ValidateServer(name string, cfg MCPServerConfig) error {
	transport := cfg.TransportType()
	switch transport {
	case "stdio":
		if strings.TrimSpace(cfg.Command) == "" {
			return fmt.Errorf("mcp server %q: stdio transport requires 'command' field", name)
		}
	case "sse", "http":
		if strings.TrimSpace(cfg.URL) == "" {
			return fmt.Errorf("mcp server %q: %s transport requires 'url' field", name, transport)
		}
	default:
		return fmt.Errorf("mcp server %q: unsupported transport type %q", name, transport)
	}
	return nil
}
