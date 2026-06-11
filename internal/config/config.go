// Package config loads and validates the Maia application configuration.
//
// Configuration is loaded from a YAML file (config.yaml by default) and can
// be overridden by environment variables with the MAIA_ prefix.  The config
// struct is immutable after loading — all fields are set once at startup.
package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the top-level application configuration.
type Config struct {
	Server               ServerConfig        `yaml:"server"`
	Agent                AgentConfig         `yaml:"agent"`
	Model                ModelConfig         `yaml:"model"`
	Database             DatabaseConfig      `yaml:"database"`
	Auth                 AuthConfig          `yaml:"auth"`
	Sandbox              SandboxConfig       `yaml:"sandbox"`
	Title                TitleConfig         `yaml:"title"`
	Summarize            SummarizeConfig     `yaml:"summarize"`
	DynamicCtx           DynamicCtxConfig    `yaml:"dynamic_context"`
	Memory               MemoryConfig        `yaml:"memory"`
	WebSearch            WebSearchConfig     `yaml:"web_search"`
	WebFetch             WebFetchConfig      `yaml:"web_fetch"`
	SubagentLimit        SubagentLimitConfig `yaml:"subagent_limit"`
	Guardrails           GuardrailsConfig    `yaml:"guardrails"`
	Skills               SkillsConfig        `yaml:"skills"`
	ACP                   ACPConfig           `yaml:"acp"`
	Claude                ClaudeConfigYAML    `yaml:"claude"`
	Channels             ChannelsConfig      `yaml:"channels"`
	Tracing              TracingConfig       `yaml:"tracing"`
	ExtensionsConfigPath string              `yaml:"extensions_config_path"`
}

// ServerConfig controls the HTTP server.
type ServerConfig struct {
	Host         string        `yaml:"host"`
	Port         int           `yaml:"port"`
	ReadTimeout  time.Duration `yaml:"read_timeout"`
	WriteTimeout time.Duration `yaml:"write_timeout"`
}

// AgentConfig controls the agent runtime.
type AgentConfig struct {
	MaxIterations int    `yaml:"max_iterations"`
	SystemPrompt  string `yaml:"system_prompt"`
}

// ModelConfig controls the LLM provider.
type ModelConfig struct {
	// Provider is the backend type: "openai" (default), "anthropic", "vllm",
	// "deepseek", "ollama", "minimax", "stepfun", "mimo".
	Provider string `yaml:"provider"`

	// BaseURL is the API endpoint (e.g. https://api.openai.com).
	BaseURL string `yaml:"base_url"`

	// APIKey is the authentication key for the provider.
	APIKey string `yaml:"api_key"`

	// Name is the model identifier (e.g. "gpt-4o", "claude-3-sonnet").
	Name string `yaml:"name"`

	// Temperature controls randomness (0.0–2.0).
	Temperature float64 `yaml:"temperature"`

	// MaxTokens limits the response length.
	MaxTokens int `yaml:"max_tokens"`

	// DefaultHeaders are extra HTTP headers sent with every model request.
	// Useful for API gateways that require identification headers (e.g. X-Source).
	DefaultHeaders map[string]string `yaml:"default_headers"`
}

// DatabaseConfig controls the persistence layer.
type DatabaseConfig struct {
	// Driver is "sqlite" (default for MVP) or "postgres".
	Driver string `yaml:"driver"`

	// DSN is the data source name (file path for SQLite, URL for Postgres).
	DSN string `yaml:"dsn"`
}

// AuthConfig controls authentication.
type AuthConfig struct {
	// Enabled turns on API-key authentication.
	Enabled bool `yaml:"enabled"`

	// Keys is the list of valid API keys.  For MVP, keys are stored directly
	// in the config.  A future iteration will move them to the database.
	Keys []string `yaml:"keys"`

	// OIDC configures OpenID Connect SSO authentication.
	OIDC OIDCAuthConfig `yaml:"oidc"`
}

// OIDCAuthConfig controls OIDC SSO authentication.
type OIDCAuthConfig struct {
	Enabled         bool                       `yaml:"enabled"`
	FrontendBaseURL string                     `yaml:"frontend_base_url"`
	Providers       map[string]OIDCProviderCfg `yaml:"providers"`
}

// OIDCProviderCfg configures a single OIDC identity provider.
type OIDCProviderCfg struct {
	DisplayName           string   `yaml:"display_name"`
	Issuer                string   `yaml:"issuer"`
	ClientID              string   `yaml:"client_id"`
	ClientSecret          string   `yaml:"client_secret"`
	RedirectURI           string   `yaml:"redirect_uri"`
	Scopes                []string `yaml:"scopes"`
	AutoCreateUsers       bool     `yaml:"auto_create_users"`
	AllowedEmailDomains   []string `yaml:"allowed_email_domains"`
	AdminEmails           []string `yaml:"admin_emails"`
	PKCEEnabled           bool     `yaml:"pkce_enabled"`
	AuthorizationEndpoint string   `yaml:"authorization_endpoint"`
	TokenEndpoint         string   `yaml:"token_endpoint"`
	UserInfoEndpoint      string   `yaml:"userinfo_endpoint"`
}

// SandboxConfig controls the sandbox environment for tool execution.
type SandboxConfig struct {
	// Dir is the root directory for the sandbox.  File and command operations
	// are scoped to this directory.
	Dir string `yaml:"dir"`

	// AllowHostBash enables host-side command execution.  When true, the
	// shell tool executes commands on the host machine instead of inside
	// the container.  This is needed for tools that require
	// host network access and SSO credentials.
	//
	// For Docker deployments, this requires the Docker socket to be mounted
	// into the container (/var/run/docker.sock) and HostShellCommand to be
	// configured.  When running locally (not in Docker), this simply runs
	// commands directly on the host.
	AllowHostBash bool `yaml:"allow_host_bash"`

	// HostShellCommand is the command template used to execute shell commands
	// on the host when AllowHostBash is true.  The placeholder {command} is
	// replaced with the actual command to run.
	//
	// Examples:
	//   - "docker exec maia-host-shell bash -c {command}"
	//   - "nsenter -t 1 -m -u -i -n bash -c {command}"
	// If empty and AllowHostBash is true, commands run directly via exec.Command.
	HostShellCommand string `yaml:"host_shell_command"`
}

// TitleConfig controls the title generation middleware.
type TitleConfig struct {
	Enabled   bool   `yaml:"enabled"`
	MaxWords  int    `yaml:"max_words"`
	MaxChars  int    `yaml:"max_chars"`
	ModelName string `yaml:"model_name"`
}

// SummarizeConfig controls the summarization middleware.
type SummarizeConfig struct {
	Enabled         bool `yaml:"enabled"`
	TriggerMessages int  `yaml:"trigger_messages"`
	TriggerTokens   int  `yaml:"trigger_tokens"`
	KeepMessages    int  `yaml:"keep_messages"`
}

// DynamicCtxConfig controls the dynamic context middleware.
type DynamicCtxConfig struct {
	Enabled       bool `yaml:"enabled"`
	MemoryEnabled bool `yaml:"memory_enabled"`
}

// MemoryConfig controls the memory system.
type MemoryConfig struct {
	// Enabled turns memory on or off.
	Enabled bool `yaml:"enabled"`

	// StoragePath is the directory where memory JSON files are stored.
	StoragePath string `yaml:"storage_path"`

	// Debounce is the time to wait before processing queued updates.
	Debounce time.Duration `yaml:"debounce"`

	// MaxFacts limits the number of facts stored per user.
	MaxFacts int `yaml:"max_facts"`

	// ConfidenceThreshold is the minimum confidence for a new fact to be stored.
	ConfidenceThreshold float64 `yaml:"confidence_threshold"`

	// ModelName is the LLM model used for memory updates. Empty = use a small default.
	ModelName string `yaml:"model_name"`

	// MaxInjectionTokens limits the token budget for memory injection into prompts.
	MaxInjectionTokens int `yaml:"max_injection_tokens"`
}

// WebSearchConfig controls the web_search tool.
type WebSearchConfig struct {
	// Enabled turns the web_search tool on or off.
	Enabled bool `yaml:"enabled"`

	// Backend is the search provider: "duckduckgo" (default), "serper",
	// "tavily", "brave", "exa", "searxng", or "google".
	Backend string `yaml:"backend"`

	// APIKey is the API key for the search provider (e.g. Serper, Tavily).
	APIKey string `yaml:"api_key"`

	// MaxResults is the maximum number of search results per query.
	MaxResults int `yaml:"max_results"`

	// BaseURL is the base URL for self-hosted backends (e.g. SearXNG).
	BaseURL string `yaml:"base_url"`

	// CX is the custom search engine ID for Google Custom Search.
	CX string `yaml:"cx"`
}

// WebFetchConfig controls the web_fetch tool.
type WebFetchConfig struct {
	// Enabled turns the web_fetch tool on or off.
	Enabled bool `yaml:"enabled"`

	// Backend is the fetch provider: "basic" (default, raw HTTP) or "jina" (Jina AI Reader).
	Backend string `yaml:"backend"`

	// MaxContentLength limits the number of bytes read from a fetched page.
	MaxContentLength int `yaml:"max_content_length"`

	// APIKey is the API key for Jina AI Reader (optional — free tier works without it).
	APIKey string `yaml:"api_key"`
}

// SubagentLimitConfig controls the subagent limit middleware.
type SubagentLimitConfig struct {
	Enabled        bool `yaml:"enabled"`
	MaxInvocations int  `yaml:"max_invocations"`
}

// GuardrailsConfig controls the content safety guardrails middleware.
type GuardrailsConfig struct {
	Enabled      bool     `yaml:"enabled"`
	BlockedWords []string `yaml:"blocked_words"`
	WarningOnly  bool     `yaml:"warning_only"`
}

// SkillsConfig controls the skills system.
type SkillsConfig struct {
	// Enabled turns the skills system on or off.
	Enabled bool `yaml:"enabled"`

	// Dir is the root directory containing public/ and custom/ skill subdirectories.
	Dir string `yaml:"dir"`

	// ContainerBasePath is the base path for skills in a container.
	ContainerBasePath string `yaml:"container_base_path"`
}

// ACPConfig controls the Agent Client Protocol integration.
// ACP allows Maia to spawn external AI agent processes and delegate tasks.
type ACPConfig struct {
	// Enabled turns the invoke_acp_agent tool on or off.
	Enabled bool `yaml:"enabled"`

	// WorkspaceDir is the root directory for ACP agent workspaces.
	// Each thread gets an isolated subdirectory.
	WorkspaceDir string `yaml:"workspace_dir"`

	// Agents maps agent name → configuration.
	Agents map[string]ACPAgentConfig `yaml:"agents"`
}

// ACPAgentConfig configures a single ACP-compatible agent.
type ACPAgentConfig struct {
	// Command is the executable to launch the ACP agent subprocess.
	Command string `yaml:"command"`

	// Args are additional command-line arguments.
	Args []string `yaml:"args"`

	// Env maps environment variables to inject into the agent subprocess.
	// Values starting with $ are resolved from the host environment.
	Env map[string]string `yaml:"env"`

	// Description describes the agent's capabilities (shown in tool description).
	Description string `yaml:"description"`

	// Model is an optional model hint passed to the agent.
	Model string `yaml:"model"`

	// AutoApprovePermissions, when true, automatically approves all permission
	// requests from this agent.  When false (default), permissions are denied.
	AutoApprovePermissions bool `yaml:"auto_approve_permissions"`
}

// ClaudeConfigYAML configures the Claude Code integration.
// When enabled, Maia can invoke Claude Code (claude CLI) for coding tasks.
type ClaudeConfigYAML struct {
	// Enabled turns the invoke_claude tool on or off.
	Enabled bool `yaml:"enabled"`

	// Model is the model to use (e.g. "gpt-5.2", "sonnet").
	// If empty, Claude Code uses its default model.
	Model string `yaml:"model"`

	// SystemPrompt is an optional system prompt appended via --append-system-prompt.
	SystemPrompt string `yaml:"system_prompt"`

	// Timeout is the maximum duration for a Claude Code invocation.
	Timeout time.Duration `yaml:"timeout"`

	// MaxBudgetUSD is the maximum dollar amount per invocation. 0 = no limit.
	MaxBudgetUSD float64 `yaml:"max_budget_usd"`

	// SkipPermissions bypasses all permission checks (for sandboxed environments).
	SkipPermissions bool `yaml:"skip_permissions"`

	// WorkingDir is the working directory for Claude Code invocations.
	WorkingDir string `yaml:"working_dir"`

	// AllowedTools restricts which tools Claude Code can use. Empty = defaults.
	AllowedTools []string `yaml:"allowed_tools"`

	// AddDirs are additional directories to allow tool access to.
	AddDirs []string `yaml:"add_dirs"`

	// Env maps environment variables to inject. Values starting with $ are
	// resolved from the host environment (e.g. ANTHROPIC_API_KEY: $ANTHROPIC_AUTH_TOKEN).
	Env map[string]string `yaml:"env"`

	// SessionPersistence enables multi-turn conversations with Claude Code.
	// When true (default), the session ID from each invocation is stored and
	// reused via --resume on subsequent calls within the same thread.
	// Set to false to make each invocation stateless (--no-session-persistence).
	SessionPersistence *bool `yaml:"session_persistence"`
}

// ChannelsConfig controls IM channel integrations.
type ChannelsConfig struct {
	Feishu   FeishuChannelConfig   `yaml:"feishu"`
	Slack    SlackChannelConfig    `yaml:"slack"`
	Telegram TelegramChannelConfig `yaml:"telegram"`
	Discord  DiscordChannelConfig  `yaml:"discord"`
	DingTalk DingTalkChannelConfig `yaml:"dingtalk"`
	WeChat   WeChatChannelConfig   `yaml:"wechat"`
	WhatsApp WhatsAppChannelConfig `yaml:"whatsapp"`
}

// FeishuChannelConfig controls the Feishu channel.
type FeishuChannelConfig struct {
	Enabled      bool   `yaml:"enabled"`
	AppID        string `yaml:"app_id"`
	AppSecret    string `yaml:"app_secret"`
	Verification string `yaml:"verification"`
}

// SlackChannelConfig controls the Slack channel.
type SlackChannelConfig struct {
	Enabled         bool     `yaml:"enabled"`
	BotToken        string   `yaml:"bot_token"`
	SigningSecret   string   `yaml:"signing_secret"`
	AllowedChannels []string `yaml:"allowed_channels"`
}

// TelegramChannelConfig controls the Telegram channel.
type TelegramChannelConfig struct {
	Enabled      bool     `yaml:"enabled"`
	BotToken     string   `yaml:"bot_token"`
	AllowedUsers []string `yaml:"allowed_users"`
}

// DiscordChannelConfig controls the Discord channel.
type DiscordChannelConfig struct {
	Enabled      bool     `yaml:"enabled"`
	BotToken     string   `yaml:"bot_token"`
	ApplicationID string  `yaml:"application_id"`
	AllowedGuilds []string `yaml:"allowed_guilds"`
}

// DingTalkChannelConfig controls the DingTalk channel.
type DingTalkChannelConfig struct {
	Enabled    bool   `yaml:"enabled"`
	WebhookURL string `yaml:"webhook_url"`
	Secret     string `yaml:"secret"`
	Keyword    string `yaml:"keyword"`
}

// WeChatChannelConfig controls the WeChat Work channel.
type WeChatChannelConfig struct {
	Enabled        bool   `yaml:"enabled"`
	WebhookURL     string `yaml:"webhook_url"`
	CorpID         string `yaml:"corp_id"`
	Token          string `yaml:"token"`
	EncodingAESKey string `yaml:"encoding_aes_key"`
}

// WhatsAppChannelConfig controls the WhatsApp channel.
// Uses whatsmeow (WhatsApp Web protocol) for persistent connection.
type WhatsAppChannelConfig struct {
	// Enabled turns the WhatsApp channel on or off.
	Enabled bool `yaml:"enabled"`

	// SessionDir is the directory for the WhatsApp session database.
	// Defaults to ".maia/whatsapp".
	SessionDir string `yaml:"session_dir"`

	// AllowFrom is a list of E.164 phone numbers (with + prefix) allowed to chat.
	AllowFrom []string `yaml:"allow_from"`

	// DMPolicy controls direct message access: "allowlist" (default), "open", "disabled".
	DMPolicy string `yaml:"dm_policy"`

	// GroupEnabled allows the bot to respond in group chats.
	GroupEnabled bool `yaml:"group_enabled"`

	// GroupAllowFrom is a list of group JIDs allowed for the bot.
	GroupAllowFrom []string `yaml:"group_allow_from"`
}

// TracingConfig controls distributed tracing.
type TracingConfig struct {
	Enabled     bool   `yaml:"enabled"`      // Enable tracing (default: false)
	ServiceName string `yaml:"service_name"` // Service name for spans (default: "maia")
	Endpoint    string `yaml:"endpoint"`     // OTLP endpoint (reserved for future use)
	ExportLogs  bool   `yaml:"export_logs"`  // Export spans as structured logs (default: true)
}

// DefaultConfig returns a configuration with sensible defaults.
func DefaultConfig() Config {
	return Config{
		Server: ServerConfig{
			Host:         "0.0.0.0",
			Port:         8002,
			ReadTimeout:  30 * time.Second,
			WriteTimeout: 120 * time.Second,
		},
		Agent: AgentConfig{
			MaxIterations: 25,
		},
		Model: ModelConfig{
			Provider:    "openai",
			Temperature: 0.7,
			MaxTokens:   4096,
		},
		Database: DatabaseConfig{
			Driver: "sqlite",
			DSN:    "maia.db",
		},
		Sandbox: SandboxConfig{
			Dir: ".",
		},
		Title: TitleConfig{
			Enabled:  true,
			MaxWords: 6,
			MaxChars: 60,
		},
		Summarize: SummarizeConfig{
			Enabled:         true,
			TriggerMessages: 100,
			KeepMessages:    20,
		},
		DynamicCtx: DynamicCtxConfig{
			Enabled:       true,
			MemoryEnabled: true,
		},
		Memory: MemoryConfig{
			Enabled:             true,
			StoragePath:         ".maia/memory",
			Debounce:            10 * time.Second,
			MaxFacts:            100,
			ConfidenceThreshold: 0.7,
			MaxInjectionTokens:  2000,
		},
		WebSearch: WebSearchConfig{
			Enabled:    true,
			Backend:    "duckduckgo",
			MaxResults: 5,
		},
		WebFetch: WebFetchConfig{
			Enabled:          true,
			MaxContentLength: 4096,
		},
		SubagentLimit: SubagentLimitConfig{
			Enabled:        true,
			MaxInvocations: 5,
		},
		Guardrails: GuardrailsConfig{
			Enabled:     true,
			WarningOnly: false,
		},
		Tracing: TracingConfig{
			Enabled:     false,
			ServiceName: "maia",
			ExportLogs:  true,
		},
		ExtensionsConfigPath: "extensions_config.json",
	}
}

// Load reads the configuration from the given file path.
// If the file does not exist, DefaultConfig is returned.
//
// Environment variable references in string values are expanded: any
// occurrence of $NAME or ${NAME} is replaced with the value of the
// corresponding environment variable.  Unknown variables are replaced
// with an empty string (matching shell behaviour).
func Load(path string) (Config, error) {
	cfg := DefaultConfig()

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, fmt.Errorf("read config: %w", err)
	}

	// Expand environment variables before YAML parsing.
	expanded := os.ExpandEnv(string(data))

	if err := yaml.Unmarshal([]byte(expanded), &cfg); err != nil {
		return cfg, fmt.Errorf("parse config: %w", err)
	}

	return cfg, cfg.Validate()
}

// Validate checks the configuration for errors.
func (c Config) Validate() error {
	if c.Server.Port < 1 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 1 and 65535, got %d", c.Server.Port)
	}
	if c.Agent.MaxIterations < 1 {
		return fmt.Errorf("agent.max_iterations must be >= 1, got %d", c.Agent.MaxIterations)
	}
	switch c.Model.Provider {
	case "openai", "anthropic", "vllm", "deepseek", "ollama", "minimax", "stepfun", "mimo", "codex":
		// Valid provider.
	default:
		return fmt.Errorf("model.provider must be one of openai, anthropic, vllm, deepseek, ollama, minimax, stepfun, mimo, codex; got %q", c.Model.Provider)
	}
	if c.Model.BaseURL == "" {
		return fmt.Errorf("model.base_url is required")
	}
	if c.Database.Driver != "sqlite" && c.Database.Driver != "postgres" {
		return fmt.Errorf("database.driver must be 'sqlite' or 'postgres', got %q", c.Database.Driver)
	}
	return nil
}
