// Maia is an open-source agent system built in Go.
//
// Usage:
//
//	maia [--config config.yaml]
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/alaninnovates/maia/internal/agent"
	"github.com/alaninnovates/maia/internal/auth"
	"github.com/alaninnovates/maia/internal/channel"
	"github.com/alaninnovates/maia/internal/channel/dingtalk"
	"github.com/alaninnovates/maia/internal/channel/discord"
	"github.com/alaninnovates/maia/internal/channel/feishu"
	"github.com/alaninnovates/maia/internal/channel/slack"
	"github.com/alaninnovates/maia/internal/channel/telegram"
	"github.com/alaninnovates/maia/internal/channel/wechat"
	"github.com/alaninnovates/maia/internal/channel/whatsapp"
	"github.com/alaninnovates/maia/internal/config"
	"github.com/alaninnovates/maia/internal/gateway"
	"github.com/alaninnovates/maia/internal/hook"
	"github.com/alaninnovates/maia/internal/mcp"
	"github.com/alaninnovates/maia/internal/memory"
	mwclarify "github.com/alaninnovates/maia/internal/middleware/clarification"
	mwdangle "github.com/alaninnovates/maia/internal/middleware/danglingtoolcall"
	mwdefer "github.com/alaninnovates/maia/internal/middleware/deferredtoolfilter"
	"github.com/alaninnovates/maia/internal/middleware/dynamiccontext"
	mwguardrails "github.com/alaninnovates/maia/internal/middleware/guardrails"
	mwinput "github.com/alaninnovates/maia/internal/middleware/inputsanitization"
	mwllm "github.com/alaninnovates/maia/internal/middleware/llmerror"
	mwloop "github.com/alaninnovates/maia/internal/middleware/loopdetection"
	mwsafety "github.com/alaninnovates/maia/internal/middleware/safetyfinish"
	mwsandboxaudit "github.com/alaninnovates/maia/internal/middleware/sandboxaudit"
	"github.com/alaninnovates/maia/internal/middleware/skillactivation"
	mwsublimit "github.com/alaninnovates/maia/internal/middleware/subagentlimit"
	mwsyscoal "github.com/alaninnovates/maia/internal/middleware/syscoal"
	mwthreaddata "github.com/alaninnovates/maia/internal/middleware/threaddata"
	mwtitle "github.com/alaninnovates/maia/internal/middleware/title"
	mwtodo "github.com/alaninnovates/maia/internal/middleware/todo"
	mwtokenbudget "github.com/alaninnovates/maia/internal/middleware/tokenbudget"
	mwtokenusage "github.com/alaninnovates/maia/internal/middleware/tokenusage"
	mwbudget "github.com/alaninnovates/maia/internal/middleware/toolbudget"
	mwtoolerr "github.com/alaninnovates/maia/internal/middleware/toolerror"
	mwtoolmeta "github.com/alaninnovates/maia/internal/middleware/toolmetadata"
	mwuploads "github.com/alaninnovates/maia/internal/middleware/uploads"
	mwviewimage "github.com/alaninnovates/maia/internal/middleware/viewimage"
	"github.com/alaninnovates/maia/internal/model"
	"github.com/alaninnovates/maia/internal/model/anthropic"
	"github.com/alaninnovates/maia/internal/model/openai"
	"github.com/alaninnovates/maia/internal/skill"
	"github.com/alaninnovates/maia/internal/store/sqlite"
	"github.com/alaninnovates/maia/internal/subagent"
	"github.com/alaninnovates/maia/internal/tool"
	"github.com/alaninnovates/maia/internal/tool/builtin"
)

// newAgentForSubagent creates an agent for sub-agent execution.
// This function breaks the import cycle: the subagent package defines the
// interface, and this closure provides the concrete implementation.
func newAgentForSubagent(provider model.Provider, tools *tool.Registry, hooks hook.List, cfg subagent.AgentConfig) subagent.AgentRunner {
	a := agent.New(provider, tools, hooks, agent.Config{
		MaxIterations: cfg.MaxIterations,
		SystemPrompt:  cfg.SystemPrompt,
		ModelName:     cfg.ModelName,
	})
	return a
}

func main() {
	configPath := flag.String("config", "config.yaml", "path to configuration file")
	flag.Parse()

	// Load .env file if present (sets env vars for os.ExpandEnv in config).
	loadDotEnv(".env")

	// Load configuration.
	cfg, err := config.Load(*configPath)
	if err != nil {
		slog.Error("load config", "error", err, "path", *configPath)
		os.Exit(1)
	}

	// Set up structured logging.
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})))

	slog.Info("maia starting",
		"model_provider", cfg.Model.Provider,
		"model_name", cfg.Model.Name,
		"db_driver", cfg.Database.Driver,
	)

	// Create model provider based on configuration.
	var provider model.Provider
	switch cfg.Model.Provider {
	case "anthropic":
		provider = anthropic.NewProvider(cfg.Model.BaseURL, cfg.Model.APIKey, cfg.Model.Name,
			anthropic.WithDefaultHeaders(cfg.Model.DefaultHeaders),
		)
	default:
		// All OpenAI-compatible providers share the same protocol.
		// Select quirks based on the provider name.
		quirks := openai.QuirkOpenAI
		switch cfg.Model.Provider {
		case "vllm":
			quirks = openai.QuirkVLLM
		case "deepseek":
			quirks = openai.QuirkDeepSeek
		case "ollama":
			quirks = openai.QuirkOllama
		case "minimax":
			quirks = openai.QuirkMiniMax
		case "stepfun":
			quirks = openai.QuirkStepFun
		case "mimo":
			quirks = openai.QuirkMimo
		case "codex":
			quirks = openai.QuirkCodex
			// Auto-load Codex CLI credentials if no API key is configured.
			if cfg.Model.APIKey == "" {
				token, accountID := openai.LoadCodexCredentials()
				if token != "" {
					cfg.Model.APIKey = token
					quirks.AccountID = accountID
					slog.Info("loaded codex cli credentials", "account_id", accountID[:8]+"...")
				} else {
					slog.Warn("codex provider selected but no credentials found (set API key or run codex login)")
				}
			}
		}
		provider = openai.NewProvider(cfg.Model.BaseURL, cfg.Model.APIKey, cfg.Model.Name,
			openai.WithDefaultHeaders(cfg.Model.DefaultHeaders),
			openai.WithQuirks(quirks),
		)
		slog.Info("provider quirks", "provider", quirks.Name)
	}

	// Create tool registry and sandbox.
	tools := tool.NewRegistry()

	// Create sandbox for file/command operations.
	sandbox, err := builtin.NewSandbox(cfg.Sandbox.Dir)
	if err != nil {
		slog.Error("create sandbox", "error", err, "dir", cfg.Sandbox.Dir)
		os.Exit(1)
	}

	// Register built-in tools.
	shellTool := builtin.NewShellTool(sandbox, builtin.DefaultShellConfig())
	if cfg.Sandbox.AllowHostBash && cfg.Sandbox.HostShellCommand != "" {
		shellTool = shellTool.WithHostShell(cfg.Sandbox.HostShellCommand)
		slog.Info("host bash enabled via Docker", "command", cfg.Sandbox.HostShellCommand)
	} else if cfg.Sandbox.AllowHostBash {
		// No host_shell_command — commands run directly on the host via exec.Command.
		// This is the correct mode when running locally (not in Docker).
		slog.Info("host bash enabled (direct host execution)")
	}
	tools.Register(shellTool)
	tools.Register(builtin.NewReadFileTool(sandbox))
	tools.Register(builtin.NewWriteFileTool(sandbox))
	tools.Register(builtin.NewListFilesTool(sandbox))
	tools.Register(builtin.NewPresentFilesTool(sandbox))
	tools.Register(builtin.NewToolSearchTool(tools))

	// Set up skill storage if enabled.
	var skillStorage *skill.Storage
	if cfg.Skills.Enabled && cfg.Skills.Dir != "" {
		skillStorage = skill.NewStorage(cfg.Skills.Dir)
		enabledNames := make(map[string]bool)
		extCfg, _ := mcp.LoadExtensionsConfig(cfg.ExtensionsConfigPath)
		for _, name := range extCfg.EnabledSkillNames() {
			enabledNames[name] = true
		}
		skillStorage.LoadSkills(enabledNames)
		tools.Register(builtin.NewSkillManageTool(builtin.SkillManageConfig{
			Enabled:      true,
			SkillsDir:    cfg.Skills.Dir,
			EnabledNames: extCfg.EnabledSkillNames(),
		}))
		slog.Info("skills system enabled", "dir", cfg.Skills.Dir)
	}

	// Register web tools if enabled.
	if cfg.WebSearch.Enabled {
		webSearchCfg := builtin.WebSearchConfig{
			Enabled:    true,
			Backend:    cfg.WebSearch.Backend,
			APIKey:     cfg.WebSearch.APIKey,
			MaxResults: cfg.WebSearch.MaxResults,
		}
		if webSearchCfg.Backend == "" {
			webSearchCfg.Backend = "duckduckgo"
		}
		if webSearchCfg.MaxResults <= 0 {
			webSearchCfg.MaxResults = 5
		}
		tools.Register(builtin.NewWebSearchTool(webSearchCfg))
		slog.Info("web_search tool enabled", "backend", webSearchCfg.Backend)
	}
	if cfg.WebFetch.Enabled {
		webFetchCfg := builtin.WebFetchConfig{
			Enabled:          true,
			Backend:          cfg.WebFetch.Backend,
			MaxContentLength: cfg.WebFetch.MaxContentLength,
			APIKey:           cfg.WebFetch.APIKey,
		}
		if webFetchCfg.MaxContentLength <= 0 {
			webFetchCfg.MaxContentLength = 4096
		}
		tools.Register(builtin.NewWebFetchTool(webFetchCfg))
		slog.Info("web_fetch tool enabled")
	}

	// Register ACP agent tool if enabled.
	if cfg.ACP.Enabled && len(cfg.ACP.Agents) > 0 {
		tools.Register(builtin.NewACPTool(cfg.ACP))
		slog.Info("acp agent tool enabled", "agents", len(cfg.ACP.Agents))
	}

	// Register Claude Code tool if enabled.
	if cfg.Claude.Enabled {
		claudeCfg := builtin.ClaudeConfig{
			Enabled:            true,
			Model:              cfg.Claude.Model,
			SystemPrompt:       cfg.Claude.SystemPrompt,
			Timeout:            cfg.Claude.Timeout,
			MaxBudgetUSD:       cfg.Claude.MaxBudgetUSD,
			SkipPermissions:    cfg.Claude.SkipPermissions,
			WorkingDir:         cfg.Claude.WorkingDir,
			AllowedTools:       cfg.Claude.AllowedTools,
			AddDirs:            cfg.Claude.AddDirs,
			Env:                cfg.Claude.Env,
			SessionPersistence: cfg.Claude.SessionPersistence,
		}
		if claudeCfg.Timeout == 0 {
			claudeCfg.Timeout = 300 * time.Second
		}
		tools.Register(builtin.NewClaudeTool(claudeCfg, sandbox))
		slog.Info("claude code tool enabled", "model", claudeCfg.Model)
	}

	slog.Info("registered tools", "count", len(tools.List()))

	// Create middleware hooks.
	var hooks hook.List

	// Set up memory system if enabled.
	var memoryProvider dynamiccontext.MemoryProvider
	var memStorage *memory.Storage
	if cfg.Memory.Enabled {
		// Create memory storage.
		memStorage = memory.NewStorage(cfg.Memory.StoragePath)

		// Create memory updater (async LLM-based updates).
		memUpdater := memory.NewUpdater(memStorage, provider, memory.UpdaterConfig{
			Debounce:            cfg.Memory.Debounce,
			MaxFacts:            cfg.Memory.MaxFacts,
			ConfidenceThreshold: cfg.Memory.ConfidenceThreshold,
			ModelName:           cfg.Memory.ModelName,
		})

		// Create memory provider for dynamic context injection.
		memoryProvider = memory.NewProvider(memStorage, cfg.Memory.MaxInjectionTokens)

		// Create memory middleware (AfterAgent hook).
		memMiddleware := memory.NewMiddleware(memUpdater, cfg.Memory.Enabled)
		hooks = append(hooks, memMiddleware)

		slog.Info("memory system enabled",
			"storage_path", cfg.Memory.StoragePath,
			"debounce", cfg.Memory.Debounce,
			"max_facts", cfg.Memory.MaxFacts,
		)
	}

	dynCtxConfig := dynamiccontext.DefaultConfig()
	dynCtxConfig.Enabled = cfg.DynamicCtx.Enabled
	dynCtxConfig.MemoryEnabled = cfg.DynamicCtx.MemoryEnabled && cfg.Memory.Enabled

	// Middleware chain (order matters — outermost WrapModelCall first):
	//   1. input_sanitization   (WrapModelCall: sanitize user input)
	//   2. syscoal              (WrapModelCall: coalesce system messages)
	//   3. dangling_tool_call   (WrapModelCall: repair incomplete tool pairs)
	//   4. llm_error            (WrapModelCall: retry transient errors)
	//   5. loop_detection       (AfterModel + WrapModelCall: detect loops)
	//   6. token_budget         (AfterModel + WrapModelCall: warn/stop on budget)
	//   7. safety_finish        (AfterModel: strip tool calls on safety termination)
	//   8. tool_output_budget   (WrapToolCall: truncate large tool results)
	//   9. tool_error           (WrapToolCall: catch panics/errors)
	//  10. clarification        (WrapToolCall: intercept ask_clarification)
	//  11. dynamic_context      (BeforeAgent: inject context)
	//  12. token_usage          (AfterModel: track token consumption)
	//  13. todo                 (AfterModel: force-model for incomplete items)
	//  14. title                (AfterAgent: generate thread title)
	hooks = append(hooks,
		mwinput.New(mwinput.DefaultConfig()),
		mwsyscoal.New(mwsyscoal.DefaultConfig()),
		mwdangle.New(mwdangle.DefaultConfig()),
		mwllm.New(mwllm.DefaultConfig()),
		mwloop.New(mwloop.DefaultConfig()),
		mwtokenbudget.New(mwtokenbudget.DefaultConfig()),
		mwsafety.New(mwsafety.DefaultConfig()),
		mwbudget.New(mwbudget.DefaultConfig()),
		mwtoolerr.New(mwtoolerr.DefaultConfig()),
		mwclarify.New(mwclarify.DefaultConfig()),
		dynamiccontext.New(dynCtxConfig, memoryProvider),
		mwtokenusage.New(mwtokenusage.DefaultConfig()),
		mwtodo.New(mwtodo.DefaultConfig()),
		mwtitle.New(mwtitle.DefaultConfig(), provider),
		mwsublimit.New(mwsublimit.Config{
			Enabled:        cfg.SubagentLimit.Enabled,
			MaxInvocations: cfg.SubagentLimit.MaxInvocations,
		}),
		mwguardrails.New(mwguardrails.Config{
			Enabled:      cfg.Guardrails.Enabled,
			BlockedWords: cfg.Guardrails.BlockedWords,
			WarningOnly:  cfg.Guardrails.WarningOnly,
		}),
		mwthreaddata.New(mwthreaddata.DefaultConfig()),
		mwtoolmeta.New(mwtoolmeta.DefaultConfig()),
		mwuploads.New(mwuploads.DefaultConfig(), sandbox),
		mwviewimage.New(mwviewimage.DefaultConfig(), sandbox),
		mwdefer.New(mwdefer.DefaultConfig()),
		skillactivation.New(skillactivation.Config{
			Enabled:           cfg.Skills.Enabled,
			SkillsDir:         cfg.Skills.Dir,
			ContainerBasePath: cfg.Skills.ContainerBasePath,
		}),
		mwsandboxaudit.New(mwsandboxaudit.DefaultConfig()),
	)

	// Log registered hooks.
	for _, name := range hooks.Names() {
		slog.Info("registered hook", "name", name)
	}

	// Create SQLite store.
	store, err := sqlite.New(cfg.Database.DSN)
	if err != nil {
		slog.Error("open database", "error", err, "dsn", cfg.Database.DSN)
		os.Exit(1)
	}
	defer store.Close()

	// Create subagent executor.
	subExecutor := subagent.NewExecutor(provider, tools, hooks, newAgentForSubagent)
	slog.Info("subagent executor created", "types", subExecutor.AvailableNames())

	// Set up IM channel registry.
	channels := channel.NewRegistry()

	// Set up MCP client (load tools from external MCP servers).
	mcpClient := mcp.NewClient()
	extCfg, err := mcp.LoadExtensionsConfig(cfg.ExtensionsConfigPath)
	if err != nil {
		slog.Warn("load extensions config", "error", err, "path", cfg.ExtensionsConfigPath)
	} else if len(extCfg.EnabledMCPServers()) > 0 {
		mcpCount, mcpErr := mcpClient.ConnectAll(context.Background(), extCfg)
		if mcpErr != nil {
			slog.Warn("mcp connection partial failure", "error", mcpErr)
		}
		if mcpCount > 0 {
			toolCount := mcpClient.RegisterTools(tools)
			slog.Info("mcp tools registered", "servers", mcpCount, "tools", toolCount)
		}
	}
	defer mcpClient.Close()

	// Set up IM channels.
	if cfg.Channels.Feishu.Enabled {
		feishuCh := feishu.New(feishu.Config{
			AppID:             cfg.Channels.Feishu.AppID,
			AppSecret:         cfg.Channels.Feishu.AppSecret,
			VerificationToken: cfg.Channels.Feishu.Verification,
		})
		channels.Register(feishuCh)
		slog.Info("feishu channel enabled")
	}
	if cfg.Channels.Slack.Enabled {
		slackCh := slack.New(slack.Config{
			BotToken:        cfg.Channels.Slack.BotToken,
			SigningSecret:   cfg.Channels.Slack.SigningSecret,
			AllowedChannels: cfg.Channels.Slack.AllowedChannels,
		})
		channels.Register(slackCh)
		slog.Info("slack channel enabled")
	}
	if cfg.Channels.Telegram.Enabled {
		telegramCh := telegram.New(telegram.Config{
			BotToken:     cfg.Channels.Telegram.BotToken,
			AllowedUsers: cfg.Channels.Telegram.AllowedUsers,
		})
		channels.Register(telegramCh)
		slog.Info("telegram channel enabled")
	}
	if cfg.Channels.WhatsApp.Enabled {
		whatsappCh := whatsapp.New(whatsapp.Config{
			Enabled:        true,
			SessionDir:     cfg.Channels.WhatsApp.SessionDir,
			AllowFrom:      cfg.Channels.WhatsApp.AllowFrom,
			DMPolicy:       cfg.Channels.WhatsApp.DMPolicy,
			GroupEnabled:   cfg.Channels.WhatsApp.GroupEnabled,
			GroupAllowFrom: cfg.Channels.WhatsApp.GroupAllowFrom,
		})
		channels.Register(whatsappCh)
		slog.Info("whatsapp channel enabled",
			"session_dir", cfg.Channels.WhatsApp.SessionDir,
			"dm_policy", cfg.Channels.WhatsApp.DMPolicy,
		)
	}
	if cfg.Channels.WeChat.Enabled {
		wechatCh := wechat.New(wechat.Config{
			WebhookURL:     cfg.Channels.WeChat.WebhookURL,
			CorpID:         cfg.Channels.WeChat.CorpID,
			Token:          cfg.Channels.WeChat.Token,
			EncodingAESKey: cfg.Channels.WeChat.EncodingAESKey,
		})
		channels.Register(wechatCh)
		slog.Info("wechat channel enabled")
	}
	if cfg.Channels.Discord.Enabled {
		discordCh := discord.New(discord.Config{
			BotToken:      cfg.Channels.Discord.BotToken,
			ApplicationID: cfg.Channels.Discord.ApplicationID,
			AllowedGuilds: cfg.Channels.Discord.AllowedGuilds,
		})
		channels.Register(discordCh)
		slog.Info("discord channel enabled")
	}
	if cfg.Channels.DingTalk.Enabled {
		dingtalkCh := dingtalk.New(dingtalk.Config{
			WebhookURL: cfg.Channels.DingTalk.WebhookURL,
			Secret:     cfg.Channels.DingTalk.Secret,
			Keyword:    cfg.Channels.DingTalk.Keyword,
		})
		channels.Register(dingtalkCh)
		slog.Info("dingtalk channel enabled")
	}

	// Set up authentication.
	var tokenSigner *auth.TokenSigner
	var userStore auth.UserStoreInterface
	if cfg.Auth.Enabled {
		secret := auth.GenerateSecret()
		tokenSigner = auth.NewTokenSigner(secret, 24*time.Hour)
		// Use SQLite-backed user store so accounts survive restarts.
		userStore = sqlite.NewSQLiteUserStore(store)
		slog.Info("authentication enabled", "jwt_duration", "24h", "user_store", "sqlite")
	}

	// Set up OIDC if configured.
	var oidcManager *auth.OIDCManager
	if cfg.Auth.Enabled && cfg.Auth.OIDC.Enabled {
		oidcProvs := make(map[string]auth.OIDCProviderConfig)
		for id, p := range cfg.Auth.OIDC.Providers {
			oidcProvs[id] = auth.OIDCProviderConfig{
				DisplayName:           p.DisplayName,
				Issuer:                p.Issuer,
				ClientID:              p.ClientID,
				ClientSecret:          p.ClientSecret,
				RedirectURI:           p.RedirectURI,
				Scopes:                p.Scopes,
				AutoCreateUsers:       p.AutoCreateUsers,
				AllowedEmailDomains:   p.AllowedEmailDomains,
				AdminEmails:           p.AdminEmails,
				PKCEEnabled:           p.PKCEEnabled,
				AuthorizationEndpoint: p.AuthorizationEndpoint,
				TokenEndpoint:         p.TokenEndpoint,
				UserInfoEndpoint:      p.UserInfoEndpoint,
			}
		}
		oidcManager = auth.NewOIDCManagerWithStore(auth.OIDCConfig{
			Enabled:         true,
			FrontendBaseURL: cfg.Auth.OIDC.FrontendBaseURL,
			Providers:       oidcProvs,
		}, userStore, tokenSigner, store)
		slog.Info("oidc authentication enabled", "providers", len(oidcProvs))
	}

	// Start gateway with graceful shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := gateway.Serve(ctx, cfg, provider, tools, hooks, store, memStorage, subExecutor, mcpClient, sandbox, tokenSigner, userStore, skillStorage, oidcManager, channels); err != nil {
		slog.Error("gateway exited", "error", err)
		os.Exit(1)
	}

	fmt.Println("maia stopped")
}

// loadDotEnv reads a .env file and sets unset environment variables.
// Lines starting with # are comments. Blank lines are skipped.
// Existing env vars are NOT overridden.
func loadDotEnv(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		// File doesn't exist — that's fine.
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		// Don't override existing env vars.
		if os.Getenv(key) != "" {
			continue
		}
		os.Setenv(key, value)
	}
}
