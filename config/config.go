package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// DefaultClaudeCLIModel is the model Claude Code runs in a channel that
// has not picked one in !model.
//
// It is a full model ID on purpose: the model a channel runs should not
// change under it. To follow whatever Claude Code itself defaults to, pick
// "CLI 기본값" in !model.
const DefaultClaudeCLIModel = "claude-opus-5-5[1m]"

// Config is what the config file holds. Only DISCORD_TOKEN is required;
// everything else about how the bot works is set from Discord (!model,
// !channel, !usage) and kept by the bot itself.
type Config struct {
	DiscordToken string
	// SystemPrompt is ~/.pigeon-claw/prompt.md, if there is one.
	SystemPrompt string
	SessionDir   string
	LogLevel     string

	// Written by the bot from Discord: !channel and !usage warnings.

	// UsageWarnings: a reply warns, with handoff buttons, when an agent's
	// usage crosses 80/90/95%. USAGE_WARNINGS=off turns that off; usage
	// is still shown.
	UsageWarnings   bool
	AllowedChannels []string
	MentionChannels []string
	// Language is the language of the bot's own messages (!language):
	// "en" (default) or "ko".
	Language string
}

// UsageWarningsKey is the config key behind Config.UsageWarnings.
const UsageWarningsKey = "USAGE_WARNINGS"

// LanguageKey is the config key behind Config.Language.
const LanguageKey = "LANGUAGE"

var (
	current *Config
	mu      sync.RWMutex
)

func Load() (*Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	loadEnvFile(Path())

	cfg := &Config{
		DiscordToken:    os.Getenv("DISCORD_TOKEN"),
		SystemPrompt:    loadSystemPrompt(home),
		SessionDir:      filepath.Join(home, ".pigeon-claw", "sessions"),
		LogLevel:        envOrDefault("LOG_LEVEL", "info"),
		UsageWarnings:   !strings.EqualFold(strings.TrimSpace(os.Getenv(UsageWarningsKey)), "off"),
		AllowedChannels: splitList(os.Getenv(allowedKey)),
		MentionChannels: splitList(os.Getenv(mentionKey)),
		Language:        strings.TrimSpace(os.Getenv(LanguageKey)),
	}

	if cfg.DiscordToken == "" {
		return nil, fmt.Errorf("DISCORD_TOKEN is required")
	}

	mu.Lock()
	current = cfg
	mu.Unlock()

	return cfg, nil
}

func Current() *Config {
	mu.RLock()
	defer mu.RUnlock()
	return current
}

func loadEnvFile(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return // .env not found, skip silently
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		// Config file always wins over existing env vars
		os.Setenv(key, val)
	}
}

// loadSystemPrompt reads ~/.pigeon-claw/prompt.md, which replaces the
// built-in prompt.
func loadSystemPrompt(home string) string {
	data, err := os.ReadFile(filepath.Join(home, ".pigeon-claw", "prompt.md"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func envOrDefault(key, defaultVal string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultVal
}
