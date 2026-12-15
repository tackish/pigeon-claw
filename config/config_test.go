package config

import (
	"os"
	"testing"
)

// clearConfigEnv removes all config-related env vars so tests are isolated
// from the user's ~/.pigeon-claw/config file.
func clearConfigEnv() {
	for _, key := range []string{
		"DISCORD_TOKEN", "LOG_LEVEL", "USAGE_WARNINGS",
		"ALLOWED_CHANNELS", "MENTION_CHANNELS",
	} {
		os.Unsetenv(key)
	}
}

func TestLoadRequiresDiscordToken(t *testing.T) {
	clearConfigEnv()
	origHome := os.Getenv("HOME")
	os.Setenv("HOME", t.TempDir())
	defer os.Setenv("HOME", origHome)

	_, err := Load()
	if err == nil {
		t.Fatal("expected error when DISCORD_TOKEN is missing")
	}
}

func TestLoadDefaults(t *testing.T) {
	clearConfigEnv()
	origHome := os.Getenv("HOME")
	os.Setenv("HOME", t.TempDir())
	defer os.Setenv("HOME", origHome)

	os.Setenv("DISCORD_TOKEN", "test-token")
	defer clearConfigEnv()

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.LogLevel != "info" || !cfg.UsageWarnings || cfg.AllowedChannels != nil || cfg.SystemPrompt != "" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if want := os.Getenv("HOME") + "/.pigeon-claw/sessions"; cfg.SessionDir != want {
		t.Fatalf("sessions should live in %s, got %s", want, cfg.SessionDir)
	}
}

func TestLoadCustomValues(t *testing.T) {
	clearConfigEnv()
	origHome := os.Getenv("HOME")
	tmpHome := t.TempDir()
	os.Setenv("HOME", tmpHome)
	defer os.Setenv("HOME", origHome)

	// Write a config file with custom values
	configDir := tmpHome + "/.pigeon-claw"
	os.MkdirAll(configDir, 0755)
	os.WriteFile(configDir+"/config", []byte(
		"DISCORD_TOKEN=test-token\nALLOWED_CHANNELS=ch1, ch2,,ch3\nUSAGE_WARNINGS=off\n",
	), 0644)
	os.WriteFile(configDir+"/prompt.md", []byte("  be brief\n"), 0644)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(cfg.AllowedChannels) != 3 || cfg.AllowedChannels[1] != "ch2" {
		t.Fatalf("expected 3 channels, got %q", cfg.AllowedChannels)
	}
	if cfg.UsageWarnings {
		t.Fatal("USAGE_WARNINGS=off should turn the warnings off")
	}
	if cfg.SystemPrompt != "be brief" {
		t.Fatalf("prompt.md should be the system prompt, got %q", cfg.SystemPrompt)
	}
}

func TestLoadEnvFile(t *testing.T) {
	// Create temp .env file
	dir := t.TempDir()
	envFile := dir + "/.env"
	os.WriteFile(envFile, []byte("TEST_LOAD_ENV=works\n# comment\nTEST_EMPTY=\n"), 0644)

	os.Unsetenv("TEST_LOAD_ENV")
	loadEnvFile(envFile)

	if v := os.Getenv("TEST_LOAD_ENV"); v != "works" {
		t.Fatalf("expected 'works', got '%s'", v)
	}

	// Config file should override existing env vars
	os.Setenv("TEST_LOAD_ENV", "original")
	loadEnvFile(envFile)
	if v := os.Getenv("TEST_LOAD_ENV"); v != "works" {
		t.Fatalf("expected config file to override, got '%s'", v)
	}

	os.Unsetenv("TEST_LOAD_ENV")
	os.Unsetenv("TEST_EMPTY")
}
