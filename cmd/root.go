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

Agents (every one installed is offered in !model; Claude Code is the default):
  claude-cli       Claude Code (claude, signed in)
  codex-cli        Codex (codex, signed in)
  antigravity-cli  Antigravity CLI (agy, signed in)

Config file (~/.pigeon-claw/config):
  DISCORD_TOKEN          Discord bot token (required)
  LOG_LEVEL              debug, info, warn, error (optional, default: info)
  LANGUAGE               Bot message language, en or ko (written by !language)
  Channels and usage warnings are written here by !channel and !usage.
  The system prompt can be replaced with ~/.pigeon-claw/prompt.md.

Discord Commands (full list: !help):
  !model                 Pick this channel's agent, model and session
  !handoff [model]       Hand over to that model with a note from the current agent
  !channels              List the channels the bot answers in
  !language [en|ko]      Language of the bot's own messages
  !channel add <id>      Answer in another channel too (no restart)
  !status                Agent, sessions, usage, queue
  !reset / !cancel       Start over / cancel the running request (!cancel all: Codex sub-agents too)
  !compact               Compact the agent session into a summary to save tokens

Config: ~/.pigeon-claw/config (created by init wizard)
Sessions: ~/.pigeon-claw/sessions/

Quick Start:
  1. pigeon-claw init          # interactive setup wizard
  2. pigeon-claw start         # run as daemon
`, version)
}
