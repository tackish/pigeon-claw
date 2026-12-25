package bot

import (
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/config"
	"github.com/tackish/pigeon-claw/discord"
	"github.com/tackish/pigeon-claw/i18n"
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

	i18n.Set(cfg.Language)

	providers := installedAgents()
	if len(providers) == 0 {
		return nil, fmt.Errorf("no agent CLI found: install Claude Code, Codex or Antigravity and sign in")
	}

	store := session.NewStore(cfg.SessionDir)
	promptBuilder := prompt.NewBuilder(cfg.SystemPrompt)
	rtr := router.New(providers, store, promptBuilder)
	handler := discord.NewHandler(rtr, cfg.AllowedChannels, cfg.MentionChannels)
	handler.SetUsageWarnings(cfg.UsageWarnings)

	dg.AddHandler(handler.OnMessageCreate)
	dg.AddHandler(handler.OnReactionAdd)
	dg.AddHandler(handler.OnInteraction)
	// The bot's status is left empty, and cleared on every Ready in case
	// an older version set it: one bot can run on several machines with
	// one status between them, so each puts its usage in its own channels'
	// topics instead.
	dg.AddHandler(func(s *discordgo.Session, _ *discordgo.Ready) {
		if err := s.UpdateCustomStatus(""); err != nil {
			slog.Warn("could not clear the bot status", "error", err)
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
	go watchStopRequest(quit, stop)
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

// installedAgents builds every agent CLI installed on this machine, in the
// order the default is chosen: Claude Code, then Codex, then Antigravity.
// Which one a channel uses, and its model, is picked in Discord (!model).
func installedAgents() []provider.Provider {
	agents := []struct {
		installed func() bool
		build     func() provider.Provider
	}{
		{provider.ClaudeInstalled, func() provider.Provider {
			return provider.NewClaudeCLI(config.DefaultClaudeCLIModel)
		}},
		{provider.CodexInstalled, func() provider.Provider { return provider.NewCodexCLI("") }},
		{provider.AntigravityInstalled, func() provider.Provider { return provider.NewAntigravityCLI("") }},
	}
	var out []provider.Provider
	for _, a := range agents {
		if !a.installed() {
			continue
		}
		p := a.build()
		out = append(out, p)
		slog.Info("agent available", "agent", p.Name())
	}
	return out
}
