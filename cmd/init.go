package cmd

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/tackish/pigeon-claw/provider"
)

func envExists() bool {
	home, _ := os.UserHomeDir()
	_, err := os.Stat(filepath.Join(home, ".pigeon-claw", "config"))
	return err == nil
}

func runInit() {
	reader := bufio.NewReader(os.Stdin)
	home, _ := os.UserHomeDir()
	configDir := filepath.Join(home, ".pigeon-claw")
	envPath := filepath.Join(configDir, "config")

	fmt.Println("=== pigeon-claw Setup Wizard ===")
	fmt.Println()

	// Step 1: Discord Token
	fmt.Println("[1/4] Discord Bot Token")
	fmt.Println()
	fmt.Println("  You need a Discord bot token. If you don't have one:")
	fmt.Println("  1. Go to https://discord.com/developers/applications")
	fmt.Println("  2. New Application → Bot tab → Reset Token → Copy")
	fmt.Println("  3. Enable 'Message Content Intent' under Privileged Gateway Intents")
	fmt.Println("  4. OAuth2 tab → check 'bot' scope → copy invite URL → open in browser")
	fmt.Println()
	fmt.Print("  Paste your Discord bot token: ")
	token, _ := reader.ReadString('\n')
	token = strings.TrimSpace(token)
	if token == "" {
		fmt.Println("  ✗ Token is required. Run 'pigeon-claw init' again when ready.")
		os.Exit(1)
	}
	fmt.Println("  ✓ Token set")
	fmt.Println()

	// Step 2: Agents — nothing to choose here: every installed agent CLI is
	// offered in Discord's !model, Claude Code first.
	fmt.Println("[2/4] Agent CLIs")
	fmt.Println()
	found := false
	for _, a := range []struct{ name, bin, install string }{
		{"Claude Code", findClaude(), "npm install -g @anthropic-ai/claude-code, then: claude login"},
		{"Codex", provider.FindCodexBin(), "npm install -g @openai/codex, then: codex login"},
		{"Antigravity CLI", provider.FindAntigravityBin(), "brew install --cask antigravity-cli, then sign in with agy"},
	} {
		if path, err := exec.LookPath(a.bin); a.bin != "" && err == nil {
			fmt.Printf("  ✓ %s: %s\n", a.name, path)
			found = true
		} else {
			fmt.Printf("  - %s: not installed (%s)\n", a.name, a.install)
		}
	}
	if !found {
		fmt.Println()
		fmt.Println("  ✗ No agent CLI found. Install at least one and sign in before starting the bot.")
	}
	fmt.Println("  Pick the agent and model per channel in Discord with !model.")
	fmt.Println()

	// Step 3: Channels
	fmt.Println("[3/4] Channel Configuration")
	fmt.Println()
	fmt.Println("  Restrict the bot to specific channels? (optional; change later with !channel)")
	fmt.Println("  To find a channel ID: Discord → Settings → Advanced → Developer Mode → right-click channel → Copy ID")
	fmt.Println()
	fmt.Print("  Channel IDs (comma-separated, or press Enter to respond in all channels): ")
	channels, _ := reader.ReadString('\n')
	channels = strings.TrimSpace(channels)

	var channelEnv string
	if channels != "" {
		channelEnv = fmt.Sprintf("ALLOWED_CHANNELS=%s\n", channels)

		fmt.Println()
		fmt.Print("  Any mention-only channels? (bot responds only to @mentions, comma-separated, or Enter to skip): ")
		mention, _ := reader.ReadString('\n')
		mention = strings.TrimSpace(mention)
		if mention != "" {
			channelEnv += fmt.Sprintf("MENTION_CHANNELS=%s\n", mention)
		}
	}

	fmt.Println()

	// Step 4: Custom Prompt
	fmt.Println("[4/4] Custom System Prompt")
	fmt.Println()
	fmt.Println("  The system prompt tells the agent how to behave.")
	fmt.Println("  A default prompt is built-in:")
	fmt.Println("    - Execute tasks directly, briefly")
	fmt.Println("    - Close every reply with what was done and what needs attention")
	fmt.Println("    - Post screenshots and files to the chat")
	fmt.Println()
	fmt.Println("  You can override it later by editing ~/.pigeon-claw/prompt.md")
	fmt.Println()
	fmt.Print("  Customize the prompt now? [y/N]: ")
	promptAnswer, _ := reader.ReadString('\n')
	promptAnswer = strings.TrimSpace(strings.ToLower(promptAnswer))
	if promptAnswer == "y" || promptAnswer == "yes" {
		fmt.Println()
		fmt.Println("  Enter your prompt (end with an empty line):")
		fmt.Println("  Tip: add role, rules, or constraints for your use case.")
		fmt.Println()
		var lines []string
		for {
			line, _ := reader.ReadString('\n')
			line = strings.TrimRight(line, "\n\r")
			if line == "" {
				break
			}
			lines = append(lines, line)
		}
		if len(lines) > 0 {
			promptPath := filepath.Join(configDir, "prompt.md")
			os.WriteFile(promptPath, []byte(strings.Join(lines, "\n")+"\n"), 0644)
			fmt.Printf("  ✓ Prompt saved to %s\n", promptPath)
		}
	} else {
		fmt.Println("  ✓ Using default prompt (you can customize later)")
	}

	fmt.Println()

	fmt.Println()

	// Write .env
	os.MkdirAll(configDir, 0755)

	var env strings.Builder
	env.WriteString(fmt.Sprintf("DISCORD_TOKEN=%s\n", token))
	if channelEnv != "" {
		env.WriteString(channelEnv)
	}

	if err := os.WriteFile(envPath, []byte(env.String()), 0600); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to write config: %s\n", err)
		os.Exit(1)
	}

	fmt.Printf("✓ Config saved to %s\n", envPath)
	fmt.Println()

	// Ask about permissions (macOS only)
	if runtime.GOOS == "darwin" {
		fmt.Print("Run macOS permission setup now? [Y/n]: ")
		answer, _ := reader.ReadString('\n')
		answer = strings.TrimSpace(strings.ToLower(answer))
		if answer == "" || answer == "y" || answer == "yes" {
			fmt.Println()
			runPermission()
		}
	}

	fmt.Println()
	fmt.Println("=== Setup Complete ===")
	fmt.Println()
	fmt.Println("  Start the bot:")
	fmt.Println("    pigeon-claw start      # background")
	fmt.Println("    pigeon-claw serve      # foreground")
	fmt.Println()
	fmt.Println("  Edit config later:")
	if runtime.GOOS == "windows" {
		fmt.Printf("    notepad %s\n", envPath)
	} else {
		fmt.Printf("    nano %s\n", envPath)
	}
}
