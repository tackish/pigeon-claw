package cmd

import (
	"fmt"
	"os"
)

var version = "dev"

func Execute() {
	if len(os.Args) < 2 {
		// If no .env exists, run wizard first
		if !envExists() {
			fmt.Println("No configuration found. Starting setup wizard...")
			fmt.Println()
			runInit()
			return
		}
		runServe()
		return
	}

	switch os.Args[1] {
	case "serve":
		runServe()
	case "init":
		runInit()
	case "start":
		runDaemon("start")
	case "stop":
		runDaemon("stop")
	case "restart":
		runDaemon("restart")
	case "status":
		runDaemon("status")
	case "logs":
		runDaemon("logs")
	case "doctor":
		runDoctor()
	case "help", "-h", "--help":
		printHelp()
	case "version", "-v", "--version":
		fmt.Printf("pigeon-claw %s\n", version)
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		printHelp()
		os.Exit(1)
	}
}

func printHelp() {
	fmt.Printf(`pigeon-claw %s — Discord-based remote Mac agent

A lightweight alternative to openclaw. Chat in Discord, LLM controls your Mac.

Usage:
  pigeon-claw                Run the bot (or setup wizard if not configured)
  pigeon-claw init           Interactive setup wizard
  pigeon-claw serve          Run in foreground

Daemon:
  pigeon-claw start          Start as background daemon
  pigeon-claw stop           Stop the daemon
  pigeon-claw restart        Restart (stop + start)
  pigeon-claw status         Check if running
  pigeon-claw logs           Tail logs in real-time

Info:
  pigeon-claw doctor         Diagnose config, permissions, and connectivity
  pigeon-claw help           Show this help
  pigeon-claw version        Print version

Providers:
  claude-cli    Claude CLI via Max subscription (no API key, recommended)
  codex-cli     Codex CLI (codex exec, logged-in codex)
  gemini-cli    Gemini CLI (gemini -p, authenticated gemini)
  claude        Anthropic API (ANTHROPIC_API_KEY)
  openai        OpenAI API (OPENAI_API_KEY)
  gemini        Google Gemini API (GEMINI_API_KEY)
  ollama        Local Ollama (default localhost:11434)

Environment (.env file or env vars):
  DISCORD_TOKEN          Discord bot token (required)
  PROVIDER_PRIORITY      Priority order (e.g., claude-cli,ollama)
  ALLOWED_CHANNELS       Channel IDs that respond to all messages
  MENTION_CHANNELS       Channel IDs that respond only to @mentions
  SYSTEM_PROMPT_FILE     Custom prompt file (default: ~/.pigeon-claw/prompt.md)
  SYSTEM_PROMPT          Inline custom prompt (lower priority than file)
  MAX_SESSION_MESSAGES   Sliding window size (default: 50)
  REQUEST_TIMEOUT        Optional limit per API provider call (default: none); agent CLIs never time out
  EXEC_TIMEOUT           Shell command timeout (default: 60s)
  MAX_TOOL_ITERATIONS    Max tool use loop (default: 10)
  AGENTS                 Agent CLIs offered for switching: auto, none, or a list (default: auto)
  CLAUDE_CLI_MODEL       Default claude-cli model
  CODEX_CLI_MODEL        Default codex-cli model (default: Codex config)
  GEMINI_CLI_MODEL       Default gemini-cli model (default: Gemini config)
  LOG_LEVEL              debug, info, warn, error (default: info)

Discord Commands (full list: !help):
  !model                 Pick this channel's agent and model
  !claude !codex !gemini Switch this channel's agent (no context carried)
  !handoff [model]       Hand over to that model with a note from the current agent
  !session [agent]       Continue one of this machine's sessions
  !channels              List the channels the bot answers in
  !channel add <id>      Answer in another channel too (no restart)
  !status                Agent, sessions, usage, queue
  !new [agent]           New session in ~/pigeon-claw-sessions/<agent>
  !reset / !cancel       Start over / cancel the running request (!cancel all: Codex sub-agents too)
  !compact               Compact the agent session into a summary to save tokens

Config: ~/.pigeon-claw/config (created by init wizard)
Sessions: ~/.pigeon-claw/sessions/

Quick Start:
  1. pigeon-claw init          # interactive setup wizard
  2. pigeon-claw start         # run as daemon
`, version)
}
