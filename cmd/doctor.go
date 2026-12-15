package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/tackish/pigeon-claw/config"
	"github.com/tackish/pigeon-claw/provider"
)

func runDoctor() {
	fmt.Println("=== pigeon-claw doctor ===")
	fmt.Println()
	passed := 0
	failed := 0

	// 1. Config
	fmt.Println("[Config]")
	home, _ := os.UserHomeDir()
	configPath := filepath.Join(home, ".pigeon-claw", "config")
	if _, err := os.Stat(configPath); err == nil {
		fmt.Printf("  ✓ Config found: %s\n", configPath)
		passed++

		data, _ := os.ReadFile(configPath)
		lines := strings.Split(string(data), "\n")
		hasToken := false
		for _, l := range lines {
			if strings.HasPrefix(l, "DISCORD_TOKEN=") && len(l) > 15 {
				hasToken = true
			}
		}
		if hasToken {
			fmt.Println("  ✓ DISCORD_TOKEN is set")
			passed++
		} else {
			fmt.Println("  ✗ DISCORD_TOKEN is missing or empty")
			failed++
		}
		if unused := config.UnusedKeys(configPath); len(unused) > 0 {
			fmt.Printf("  ⚠ No longer used, safe to delete: %s\n", strings.Join(unused, ", "))
			fmt.Println("    (agent, model and channels are picked in Discord: !model, !channel)")
		}
	} else {
		fmt.Println("  ✗ Config not found. Run: pigeon-claw init")
		failed++
	}
	fmt.Println()

	// 2. Custom prompt
	fmt.Println("[Prompt]")
	promptPath := filepath.Join(home, ".pigeon-claw", "prompt.md")
	if info, err := os.Stat(promptPath); err == nil {
		fmt.Printf("  ✓ Custom prompt: %s (%d bytes)\n", promptPath, info.Size())
		passed++
	} else {
		fmt.Println("  - No custom prompt (using built-in default)")
	}
	fmt.Println()

	// 3. Sessions
	fmt.Println("[Sessions]")
	sessDir := filepath.Join(home, ".pigeon-claw", "sessions")
	if entries, err := os.ReadDir(sessDir); err == nil {
		count := 0
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".json") {
				count++
			}
		}
		fmt.Printf("  ✓ Session directory: %s (%d channels)\n", sessDir, count)
		passed++
	} else {
		fmt.Println("  - No sessions yet")
	}
	fmt.Println()

	// 4. Agent CLIs — at least one; the first installed is the default.
	fmt.Println("[Agents]")
	found := 0
	for _, a := range []struct{ name, bin, install string }{
		{"Claude Code", findClaude(), "npm install -g @anthropic-ai/claude-code"},
		{"Codex", provider.FindCodexBin(), "npm install -g @openai/codex"},
		{"Antigravity CLI", provider.FindAntigravityBin(), "brew install --cask antigravity-cli"},
	} {
		path, err := exec.LookPath(a.bin)
		if a.bin == "" || err != nil {
			fmt.Printf("  - %s: not installed (%s)\n", a.name, a.install)
			continue
		}
		version := ""
		if out, err := exec.Command(path, "--version").Output(); err == nil {
			version = " " + strings.TrimSpace(string(out))
		}
		fmt.Printf("  ✓ %s: %s%s\n", a.name, path, version)
		found++
	}
	if found > 0 {
		passed++
	} else {
		fmt.Println("  ✗ No agent CLI installed — install one and sign in")
		failed++
	}
	fmt.Println()

	// 6. macOS Permissions
	fmt.Println("[macOS Permissions]")
	if testScreenRecording() {
		fmt.Println("  ✓ Screen Recording")
		passed++
	} else {
		fmt.Println("  ✗ Screen Recording — grant in System Settings > Privacy")
		failed++
	}
	if testAccessibility() {
		fmt.Println("  ✓ Accessibility")
		passed++
	} else {
		fmt.Println("  ✗ Accessibility — grant in System Settings > Privacy")
		failed++
	}
	fmt.Println()

	// 7. Daemon
	fmt.Println("[Daemon]")
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "com.pigeon-claw.plist")
	if _, err := os.Stat(plistPath); err == nil {
		fmt.Printf("  ✓ LaunchAgent installed: %s\n", plistPath)
		passed++
	} else {
		fmt.Println("  - LaunchAgent not installed (optional, use 'pigeon-claw start')")
	}
	out, _ := exec.Command("launchctl", "list").CombinedOutput()
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "pigeon-claw") {
			parts := strings.Fields(line)
			if len(parts) >= 1 && parts[0] != "-" {
				fmt.Printf("  ✓ Running (PID %s)\n", parts[0])
				passed++
			}
			break
		}
	}
	fmt.Println()

	// 8. Network
	fmt.Println("[Network]")
	pmOut, _ := exec.Command("pmset", "-g").CombinedOutput()
	pmStr := string(pmOut)
	if strings.Contains(pmStr, "sleep\t\t0") || strings.Contains(pmStr, "sleep                0") {
		fmt.Println("  ✓ Sleep disabled")
		passed++
	} else {
		fmt.Println("  ⚠ Sleep is enabled — run: sudo pmset -a sleep 0")
	}
	fmt.Println()

	// Summary
	fmt.Println("---")
	fmt.Printf("✓ %d passed", passed)
	if failed > 0 {
		fmt.Printf("  ✗ %d failed", failed)
	}
	fmt.Println()
}
