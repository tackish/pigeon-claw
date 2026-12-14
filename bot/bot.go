package bot

import (
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/config"
	"github.com/tackish/pigeon-claw/discord"
	"github.com/tackish/pigeon-claw/executor"
	"github.com/tackish/pigeon-claw/prompt"
	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/router"
	"github.com/tackish/pigeon-claw/session"
)

type Bot struct {
	cfg     *config.Config
	session *discordgo.Session
	router  *router.Router
	handler *discord.Handler
}

func New(cfg *config.Config) (*Bot, error) {
	dg, err := discordgo.New("Bot " + cfg.DiscordToken)
	if err != nil {
		return nil, fmt.Errorf("error creating Discord session: %w", err)
	}

	dg.Identify.Intents = discordgo.IntentsGuildMessages | discordgo.IntentsMessageContent

	providers, failover := buildProviders(cfg)
	if len(providers) == 0 {
		return nil, fmt.Errorf("no providers configured. Set at least one API key")
	}

	store := session.NewStore(cfg.MaxSessionMessages, cfg.SessionDir)
	promptBuilder := prompt.NewBuilder(cfg.SystemPrompt, cfg.ResponseLanguage)
	exec := executor.New(cfg.ExecTimeout, cfg.MaxToolOutput)
	rtr := router.New(providers, failover, store, promptBuilder, exec, cfg.MaxToolIterations, cfg.RequestTimeout)
	handler := discord.NewHandler(rtr, cfg.AllowedChannels, cfg.MentionChannels, cfg.ResponseLanguage)
	handler.SetUsageWarnings(cfg.UsageWarnings)

	dg.AddHandler(handler.OnMessageCreate)
	dg.AddHandler(handler.OnReactionAdd)
	dg.AddHandler(handler.OnInteraction)
	// The version stays in the bot's status; a reconnect clears it, so it
	// is set on every Ready.
	dg.AddHandler(func(s *discordgo.Session, _ *discordgo.Ready) {
		if err := s.UpdateCustomStatus(discord.StatusText()); err != nil {
			slog.Warn("could not set the bot status", "error", err)
		}
	})

	return &Bot{
		cfg:     cfg,
		session: dg,
		router:  rtr,
		handler: handler,
	}, nil
}

func (b *Bot) Run() error {
	if err := b.session.Open(); err != nil {
		return fmt.Errorf("error opening connection: %w", err)
	}
	defer b.session.Close()

	host, _ := os.Hostname()
	// Host and PID make a duplicate instance obvious in the log: two of
	// these lines means two bots are on the token, so every command runs
	// twice. A machine-local lock cannot catch a duplicate on another host.
	slog.Info("bot is running", "user", b.session.State.User.Username,
		"host", host, "pid", os.Getpid())

	// Say which version came up, in the bot's channels and in the one an
	// !update came from — otherwise nothing tells whether an update took.
	b.handler.AnnounceStart(b.session, os.Getenv("PIGEON_RESTART_CHANNEL"))
	os.Unsetenv("PIGEON_RESTART_CHANNEL")
	// Pick up what the last shutdown interrupted — before registering
	// slash commands, which is one rate-limited API call per command and
	// guild and can take minutes.
	b.handler.ResumeInterrupted(b.session)

	// Register slash commands
	go b.handler.RegisterSlashCommands(b.session)

	// Handle SIGINT/SIGTERM for shutdown
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	stop := make(chan struct{})
	go b.watchChannels(stop)
	go b.handler.WatchUsage(b.session, stop)

	<-quit
	close(stop)
	slog.Info("shutting down")
	// Stop running requests, tell their channels, and save them to
	// resume on the next start.
	b.handler.Shutdown()
	return nil
}

// watchChannels applies edits to the config file's channel lists without
// a restart. Other settings still take effect on the next start.
func (b *Bot) watchChannels(stop <-chan struct{}) {
	path := config.Path()
	modTime := func() time.Time {
		if st, err := os.Stat(path); err == nil {
			return st.ModTime()
		}
		return time.Time{}
	}
	last := modTime()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
		mt := modTime()
		if mt.Equal(last) {
			continue
		}
		last = mt
		allowed, mention, err := config.ReadChannels(path)
		if err != nil {
			slog.Warn("config changed but could not be read", "error", err)
			continue
		}
		if b.handler.SetChannels(allowed, mention) {
			slog.Info("channels reloaded from config", "allowed", allowed, "mention", mention)
		}
	}
}

// buildProviders returns every usable provider and the failover chain.
//
// The chain is PROVIDER_PRIORITY; it applies to channels that have not
// picked an agent. Agent CLIs named by AGENTS
// (by default every one installed) are added after it: a channel can
// switch to them from the model picker, but they are not tried
// automatically when the chain fails.
func buildProviders(cfg *config.Config) ([]provider.Provider, []string) {
	available := map[string]func() provider.Provider{
		"claude": func() provider.Provider {
			if cfg.AnthropicAPIKey == "" {
				return nil
			}
			return provider.NewClaude(cfg.AnthropicAPIKey, cfg.AnthropicModel)
		},
		"openai": func() provider.Provider {
			if cfg.OpenAIAPIKey == "" {
				return nil
			}
			return provider.NewOpenAI(cfg.OpenAIAPIKey, cfg.OpenAIModel)
		},
		"gemini": func() provider.Provider {
			if cfg.GeminiAPIKey == "" {
				return nil
			}
			return provider.NewGemini(cfg.GeminiAPIKey, cfg.GeminiModel)
		},
		"ollama": func() provider.Provider {
			return provider.NewOllama(cfg.OllamaHost, cfg.OllamaModel)
		},
		"claude-cli": func() provider.Provider {
			// Defaults to config.DefaultClaudeCLIModel; empty only if the
			// operator cleared it, which then passes no --model at all.
			return provider.NewClaudeCLI(cfg.ClaudeCLIModel, cfg.ClaudeCLIFallback)
		},
		"codex-cli": func() provider.Provider {
			return provider.NewCodexCLI(cfg.CodexCLIModel)
		},
		"antigravity-cli": func() provider.Provider {
			return provider.NewAntigravityCLI(cfg.AntigravityCLIModel)
		},
	}

	var providers []provider.Provider
	var failover []string
	built := map[string]bool{}
	for _, name := range cfg.ProviderPriority {
		factory, ok := available[name]
		if !ok {
			slog.Warn("unknown provider in priority list", "provider", name)
			continue
		}
		if built[name] {
			continue
		}
		p := factory()
		if p == nil {
			slog.Debug("skipping provider (no API key)", "provider", name)
			continue
		}
		providers = append(providers, p)
		failover = append(failover, name)
		built[name] = true
		slog.Info("provider enabled", "provider", name)
	}

	for _, name := range switchableAgents(cfg.Agents) {
		if built[name] {
			continue
		}
		providers = append(providers, available[name]())
		built[name] = true
		slog.Info("agent available for switching", "agent", name)
	}

	return providers, failover
}

// agentInstalled says whether each agent CLI can run on this machine.
var agentInstalled = map[string]func() bool{
	"claude-cli":      func() bool { return provider.ClaudeInstalled() },
	"codex-cli":       provider.CodexInstalled,
	"antigravity-cli": provider.AntigravityInstalled,
}

// switchableAgents resolves the AGENTS setting to agent names.
func switchableAgents(setting string) []string {
	order := []string{"claude-cli", "codex-cli", "antigravity-cli"}
	switch setting {
	case "", "none", "off":
		return nil
	case "auto":
		var out []string
		for _, name := range order {
			if agentInstalled[name]() {
				out = append(out, name)
			}
		}
		return out
	}
	var out []string
	for _, name := range strings.Split(setting, ",") {
		name = strings.TrimSpace(name)
		if _, ok := agentInstalled[name]; !ok {
			slog.Warn("unknown agent in AGENTS", "agent", name)
			continue
		}
		out = append(out, name)
	}
	return out
}
