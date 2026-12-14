<p align="center">
  <img src="pigeon_claw.png" width="200" alt="pigeon-claw" />
</p>

<h1 align="center">pigeon-claw</h1>

<p align="center">
  <strong>A lightweight Discord-based remote Mac agent.</strong><br>
  Control your Mac through Discord chat — powered by LLMs, with switching between agents.
</p>

<p align="center">
  <a href="#the-token-problem">Why?</a> •
  <a href="#quick-start">Quick Start</a> •
  <a href="#providers">Providers</a> •
  <a href="#discord-commands">Commands</a> •
  <a href="#configuration">Config</a> •
  <a href="#korean">한국어</a>
</p>

---

## The Token Problem

Tools like [openclaw](https://github.com/openclaw/openclaw) are incredible — but they **eat tokens for breakfast**. A single complex task can burn through 50K–100K+ tokens because the agent replays the entire conversation history, loads multiple memory files, and injects a massive system prompt on every turn.

If you're on Claude Max ($200/mo), you hit rate limits fast. If you're on API billing, your wallet suffers.

**pigeon-claw fixes this:**

```
openclaw (typical request):
  System prompt: ~8,000 tokens (AGENTS.md + SOUL.md + TOOLS.md + MEMORY.md + skills)
  Conversation:  Full history replay every turn
  Memory search: Vector DB queries injected into context
  Total per turn: 30,000–100,000+ tokens

pigeon-claw (same request):
  System prompt: ~300 tokens (concise, no bloat)
  Conversation:  Claude CLI session resume (only new message sent per turn)
  Memory:        None in prompt (sessions persisted to disk, not context)
  Total per turn: 1,000–5,000 tokens
```

**That's 10–20x fewer tokens per interaction.** Same agent capabilities, fraction of the cost.

## How?

| | pigeon-claw | openclaw / others |
|---|---|---|
| **System prompt** | ~300 tokens, action-oriented | ~8,000+ tokens, multi-file injection |
| **Context management** | Claude CLI session resume (new message only) | Full history replay every turn |
| **Memory** | File-persisted sessions, zero prompt overhead | Vector DB + JSONL loaded into context |
| **Language** | Go (single binary, zero runtime deps) | Node.js / Python |
| **Providers** | Claude CLI + OpenAI + Gemini + Ollama | Claude only |
| **Switching agents** | From a menu, per channel; handoff note on request | None |
| **Sessions** | Survives crashes (JSON on disk) | In-memory (lost on restart) |
| **Setup** | Interactive wizard (`pigeon-claw init`) | Manual config |
| **Diagnostics** | `pigeon-claw doctor` | None |

## Features

- **Multi-provider** — Claude CLI, Codex CLI, Antigravity CLI, Claude API, OpenAI, Gemini, Ollama
- **Agent switching** — Each channel picks its own agent and model (Claude Code, Codex, Antigravity). The agent you pick is the only one that answers; nothing moves to another by itself
- **Per-channel sessions** — One long-lived native session per agent per channel, resumed every turn
- **Mention mode** — Respond to all messages or only when @mentioned
- **Runtime model switching** — Pick an agent and model from a dropdown with `!model`, filled with what each CLI offers your account right now
- **Switch or hand over** — `!model` just switches; `!handoff gpt-5.5` has the current agent write a handoff note and moves to that model
- **Continue existing sessions** — `!model` also attaches one of the machine's Claude Code / Codex / Antigravity sessions to a channel and resumes that very session (no copy)
- **Images in chat** — Agents drop screenshots/files in `$PIGEON_OUTBOX` and they are posted automatically
- **Usage always visible** — Every agent's subscription usage (e.g. `Claude 7d 40% · Codex 30d 25%`) in the bot's Discord status and under every reply, re-read every 5 minutes (`claude -p /usage`, Codex's own session files — no model turn). Crossing 80/90/95% shows a one-click handoff once
- **Token tracking** — Shows provider + token count on every response
- **Daemon management** — `start/stop/restart/status/logs`
- **Custom prompts** — Override system prompt via file
- **macOS integration** — Shell, AppleScript, screenshots, full disk access

## Prerequisites

- **macOS** (Apple Silicon or Intel)
- **Go 1.21+** — `brew install go` (only needed if building from source)
- **Discord account** — to create a bot

## Installation

### Homebrew (recommended)

```bash
brew tap tackish/pigeon-claw https://github.com/tackish/pigeon-claw
brew install pigeon-claw
```

### Build from source

```bash
git clone https://github.com/tackish/pigeon-claw.git
cd pigeon-claw
make build
```

## Quick Start

### Step 1: Create a Discord Bot

1. Go to [Discord Developer Portal](https://discord.com/developers/applications)
2. Click **New Application** → enter a name → **Create**
<img width="1472" height="295" alt="image" src="https://github.com/user-attachments/assets/cfd2d291-5515-42dc-88cf-6269cc2488dd" />

3. Go to **Bot** tab (left sidebar):

<img width="1469" height="894" alt="image" src="https://github.com/user-attachments/assets/3f006ea5-08cc-4383-9cfd-0e90ab3e743a" />

   - Click **Reset Token** → **Copy** the token (you'll need this later)
   - Scroll down to **Privileged Gateway Intents**:
     - Enable **Message Content Intent** (required — without this, the bot receives empty messages)
   - Scroll up to **Authorization Flow**:
     - Make sure **Requires OAuth2 Code Grant** is **OFF**
5. Go to **OAuth2** tab (left sidebar):

<img width="1390" height="741" alt="image" src="https://github.com/user-attachments/assets/34e2326f-81ea-4ecb-9025-5f2febdbe9dc" />

   - Under **OAuth2 URL Generator**, check only **`bot`** in Scopes

<img width="1395" height="814" alt="image" src="https://github.com/user-attachments/assets/26ba2e58-dc57-49b2-9430-497ba9f85ee5" />

   - Under **Bot Permissions**, check: `Send Messages`, `Attach Files`, `Read Message History`, `View Channels`, `Embed Links`, `Add Reactions or Administrator`
<img width="1414" height="226" alt="image" src="https://github.com/user-attachments/assets/73d26e30-44cd-43a2-ba6a-537da93be932" />

   - Copy the generated URL at the bottom
   - Open it in your browser → select your server → **Authorize**

> **Note:** No redirect URI is needed. The bot scope doesn't require OAuth2 callback.

### Step 2: Set up Claude CLI (recommended provider)

```bash
# Install Claude Code CLI
npm install -g @anthropic-ai/claude-code

# Log in (opens browser for authentication)
claude login
```

> Requires a [Claude Max/Pro subscription](https://claude.ai/settings/billing). No API key needed — the CLI authenticates via your browser session.

> **⚠️ Important: Anthropic Third-Party Tool Policy**
>
> As of April 2026, Anthropic [prohibits using Claude subscription OAuth tokens in third-party tools](https://www.theregister.com/2026/02/20/anthropic_clarifies_ban_third_party_claude_access/). pigeon-claw uses `claude -p` (the official Claude Code CLI) directly — it does **not** extract or intercept OAuth tokens. However, using subscription credentials to power autonomous agent loops through any wrapper may still conflict with [Anthropic's Consumer Terms of Service](https://www.anthropic.com/policies/consumer-terms).
>
> **Use at your own risk.** If you want to be fully compliant, use the `claude` provider with an `ANTHROPIC_API_KEY` instead of `claude-cli`. API usage is billed separately and has no third-party restrictions.

**Alternative: Ollama (free, local)**

```bash
brew install ollama
brew services start ollama
ollama pull gemma4:e4b       # lightweight model
```

### Step 3: Run setup wizard

```bash
pigeon-claw init
```

The interactive wizard will walk you through:
1. Discord bot token
2. LLM provider selection (Claude CLI, Ollama, API keys)
3. Channel configuration
4. macOS permissions (Full Disk Access, Accessibility, Screen Recording, Automation)

Config is saved to `~/.pigeon-claw/config`.

### Step 4: Run

```bash
pigeon-claw start          # background daemon
pigeon-claw serve          # foreground (useful for debugging)
```

That's it! Go to your Discord server and start chatting with the bot.

> **Tip:** Running `pigeon-claw` with no arguments will auto-launch the wizard if no config exists.

### Finding Channel IDs

To restrict the bot to specific channels, you need Discord channel IDs:

1. Open Discord → **User Settings** (gear icon) → **Advanced** → Enable **Developer Mode**
2. Right-click any channel → **Copy Channel ID**
3. Add to `~/.pigeon-claw/config`:
   ```bash
   ALLOWED_CHANNELS=123456789012345678
   MENTION_CHANNELS=987654321098765432
   ```

Or, from a channel the bot already answers in: `!channel add <channel ID or #channel>` (add `mention` for @mention-only). It is written to the config and takes effect immediately. Edits to these two lines in the config file are also picked up within a few seconds — no restart. Other settings still need `pigeon-claw restart`.

## Providers

| Provider | Description | Requirements |
|---|---|---|
| `claude-cli` | Runs Claude CLI (recommended) | [Claude Max/Pro](https://claude.ai) + `claude login` |
| `codex-cli` | Runs OpenAI Codex CLI (`codex exec`) | `codex` installed and logged in |
| `antigravity-cli` | Runs Google's Antigravity CLI headless (`agy`) — Gemini models | `agy` installed and signed in |
| `claude` | Anthropic API | `ANTHROPIC_API_KEY` |
| `openai` | OpenAI API | `OPENAI_API_KEY` |
| `gemini` | Google Gemini API | `GEMINI_API_KEY` |
| `ollama` | Local Ollama | `ollama serve` running |

```bash
# Recommended: Claude CLI first, Ollama as fallback
PROVIDER_PRIORITY=claude-cli,ollama
```

In a channel that has not picked an agent, a provider that fails (error, rate limit, timeout) is followed by the next one in `PROVIDER_PRIORITY`. List a single provider to turn that off. Once a channel has picked an agent, only that agent answers there.

`antigravity-cli` replaces `gemini-cli`: Google closed Gemini CLI to personal accounts in June 2026. Google's terms do not allow sharing one person's Antigravity quota with others, so keep it to channels only you use.

### Switching agents, handing over, and sessions

Agent CLIs that are installed (`AGENTS=auto`, the default) show up in `!model` even when they are not in `PROVIDER_PRIORITY`. Each channel keeps its own choice. The model menus list what each CLI offers right now; `!model` also shows the plan Codex is signed in with. After upgrading a ChatGPT plan, sign in to Codex again (`codex login`) — it keeps the old plan until its login refreshes — and the new models show up in pigeon-claw at once.

- **Switch** — `!model`. Only the agent changes: it continues *its own* session in this channel (or starts a new one). No context crosses over. Changing only the model keeps the same session (`claude --resume <id> --model …`).
- **Hand over** — `!handoff <model>`, e.g. `!handoff gpt-5.5` (or `!handoff codex` to keep Codex's model; no argument opens a menu). Only the target is named — the agent and model in use are known. The agent being left writes a handoff note (goal, state, decisions, next steps), and the next agent gets it with your next message. If the old agent can't answer (e.g. it hit its usage limit), the conversation log stands in for the note.
- **When the agent can't answer** (usage limit, error) — the reply says why, with buttons to switch or hand over; 🔄 then runs the same message on the agent you moved to. The bot never moves a channel off the agent you picked, and never passes its conversation to another one unless you ask with `!handoff`. Only channels that never picked an agent fall back along `PROVIDER_PRIORITY`, taking the conversation along.

**One session slot per agent per channel.** `channel_<id>.json` holds e.g. `claude-cli → <session id>`, `codex-cli → <session id>`. A switch to an agent whose slot is empty starts a new session; the menu at the bottom of `!model` offers its existing ones. A handoff asks first, as the note goes to the session you pick.

### Folders and existing sessions

pigeon-claw does not choose a folder. A session already knows the repo it works on: a resumed session runs in the folder its own file records (where it was started). A new session — e.g. Codex taking over from Claude — starts in the folder the channel's last turn ran in, so it works on the same repo; with no earlier turn, in your home folder.

The last menu of `!model` is for the sessions of the agent in use; pick another agent's model and it lists that one's. On top are new sessions: in the folder the channel works in, or in the agent's own folder, `~/pigeon-claw-sessions/<agent>` (made if missing; switching agents there moves to that agent's folder). Only that agent starts over; the others keep their sessions in the channel. Below them are that agent's sessions on the bot's machine — those from the same folder first, then the latest. Picking one **resumes that session itself** (`claude --resume <id>` / `codex exec resume <id>`, the same session file — nothing is copied) in its own folder, and leaves its own system prompt alone. Don't drive the same session from a terminal at the same time.

### Images and files

Agents get a `$PIGEON_OUTBOX` folder; anything saved there (e.g. `screencapture -x "$PIGEON_OUTBOX/screen.png"`) is posted to the chat with the reply. The default prompt tells agents to do this on their own. Images a reply names that the run created are posted too, so sessions picked in `!model` work without the prompt.

### Long-running work and sub-agents

Agent runs have no time limit; `!cancel` stops one. Whatever the agent writes reaches the channel as it writes it — a progress note between tool calls, or the answer to a question you asked mid-run — not only when its turn ends. While a run is going, the status message shows the agent's checklist (Claude's todo list, Codex's plan) and lists its sub-agents and background jobs — what each is, what it is doing now, how long it has run and how many tools it used:

```
⏳ 12m40s 경과
📋 할 일 1/3
✅ 실험 두 개 고르기
▶ 실험 결과 기다리는 중
▫ 결과 정리
🧵 서브에이전트 2개 · 백그라운드 2개
├ general-purpose · 실험 A — Running make test (8m2s, tool 14)
└ general-purpose · 실험 B — Reading results.csv (7m55s, tool 9)
```

When Claude Code sends sub-agents or commands to the background, the run stays open after its first answer until they all finish. Each one that ends is reported to the agent, which takes in the result and answers again — that answer is posted like any other. You can keep writing meanwhile; your messages reach the same run. Codex runs the same way through a long-lived `codex app-server` that pigeon-claw starts on its own socket (`~/.pigeon-claw/codex.sock`, log in `codex-server.log`) — as the Codex app does — instead of one `codex exec` per message. Its sub-agents keep working after the turn that started them, a message sent mid-turn reaches Codex at once, and when a sub-agent finishes pigeon-claw asks Codex to report it. The server outlives a pigeon-claw restart, so do its sub-agents; the next run picks them up. A session the bot is done with is let go about a minute later, so it opens in a terminal or the Codex app again. The server restarts by itself after you sign in to Codex again, once nothing runs on it. `PIGEON_CODEX_EXEC=1` goes back to `codex exec`, which is also used when the server cannot start. A request that ran for 3 minutes or more mentions you when it finishes.

Restarting pigeon-claw (`pigeon-claw restart`, `!update`, a brew upgrade) does not drop work. The running request is stopped and the channel told (⏸️); after the restart the agent is asked to pick it up where its session shows it stopped, and the messages queued behind it run as sent. A message sent right after a restart waits up to ~40 seconds for the stopped run to let go of its session.

### Usage limits

pigeon-claw reads every agent's subscription usage at start and every 5 minutes — `claude -p /usage` (answered locally, no model turn) and the rate limits Codex records in its session files — and after each reply. It is shown in the bot's Discord status, on the last line under every reply, in `!model`, `!status` and `!usage`. When an agent crosses 80%, 90% or 95% of a window, that reply says so once and offers buttons to hand over to — or just switch to — the agent with the most room left (agents whose usage is known come first). **다시 묻지 않기** turns the warnings off for good (`USAGE_WARNINGS=off` in the config); `!usage warn on` brings them back.

Every reply ends with the same footer:

```
✅ 완료 | 2m5s | 1.5k tokens
🤖 Claude Code · claude-opus-5-5[1m]        ← agent and model that answered
🧵 세션 322b8c1d · 📁 ~/work/a              ← the agent's session and the folder it runs in (its own)
🔧 Bash ×5 · Read ×3
📊 Claude 7d 84% ⚠️ · Codex 30d 25%
```

If a session's recorded folder differs from where it last ran (older versions moved channels between folders), the agent is told its working folder once, before that turn.

## Configuration

Config is loaded from `~/.pigeon-claw/config`. Created automatically by `pigeon-claw init`.

Run `pigeon-claw -h` for the full list.

| Variable | Required | Default | Description |
|---|---|---|---|
| `DISCORD_TOKEN` | **Yes** | - | Discord bot token |
| `PROVIDER_PRIORITY` | No | `claude,openai,gemini,ollama` | Comma-separated priority |
| `ALLOWED_CHANNELS` | No | (all) | Channels that respond to all messages |
| `USAGE_WARNINGS` | No | on | `off` stops the usage warnings under replies (usage is still shown) |
| `MENTION_CHANNELS` | No | - | Channels that respond only to @mentions |
| `SYSTEM_PROMPT_FILE` | No | `~/.pigeon-claw/prompt.md` | Custom prompt file path |
| `REQUEST_TIMEOUT` | No | none | Optional limit per API provider call (e.g. `60s`). Nothing times out by default; agent CLI runs (Claude Code, Codex, Antigravity) never do — `!cancel` stops one |
| `EXEC_TIMEOUT` | No | `60s` | Shell command timeout |
| `MAX_TOOL_ITERATIONS` | No | `10` | Max tool use loop iterations |
| `MAX_TOOL_OUTPUT` | No | `4000` | Max tool result length (chars) |
| `SESSION_DIR` | No | `~/.pigeon-claw/sessions/` | Session file directory |
| `AGENTS` | No | `auto` | Agent CLIs offered for switching: `auto` (installed ones), `none`, or e.g. `codex-cli,antigravity-cli` |
| `CLAUDE_CLI_MODEL` | No | `claude-opus-5-5[1m]` | Default claude-cli model |
| `CODEX_CLI_MODEL` | No | (Codex config) | Default codex-cli model |
| `ANTIGRAVITY_CLI_MODEL` | No | (picked in `agy`) | Default antigravity-cli model, e.g. `gemini-4-hydrogen-high` |
| `LOG_LEVEL` | No | `info` | `debug`, `info`, `warn`, `error` |

## Discord Commands

Type these in any channel the bot is active in:

| Command | Description | Example |
|---|---|---|
| `!reset` | Start the channel's conversation over (keeps the agent/model choice) | `!reset` |
| `!cancel` | Cancel the running request and the queue. Codex sub-agents keep working; `!cancel all` stops them too | `!cancel`, `!cancel all` |
| `!compact` | Compact the current agent's session: the agent summarizes the conversation and carries on from the summary, so later requests send fewer tokens. Runs after the request in progress; the session file keeps the full history | `!compact` |
| `!status` | Agent, folder, sessions, usage, queue and last error | `!status` |
| `!model` | Pick this channel's agent, model and session from dropdowns, or start a new session | `!model` |
| `!usage` | Re-read every agent's usage now | `!usage` |
| `!usage warn on\|off` | Turn the 80/90/95% warnings on or off (saved in the config) | `!usage warn off` |
| `!handoff [model]` | Hand over to that model with a note from the current agent; no model opens a menu | `!handoff gpt-5.5` |
| `!channels` | List the channels this bot answers in, with each one's agent and its session's folder | `!channels` |
| `!channel add <channel> [mention]` | Answer in another channel too; `remove` drops one. Saved to the config, no restart | `!channel add 123456789012345678` |

### Examples

```
# Hand the work over to Codex on gpt-5.5, with a note from the current agent
!handoff gpt-5.5

# Switch agent, model or session, or start a new one — nothing handed over
!model

# Check what's running
!status
```

## Custom Prompts

Override the system prompt with a file. Priority order:

1. `SYSTEM_PROMPT_FILE` env var path
2. `~/.pigeon-claw/prompt.md` (default location)
3. `SYSTEM_PROMPT` env var (inline)
4. Built-in default prompt

```bash
cat > ~/.pigeon-claw/prompt.md << 'EOF'
You are a helpful assistant with full macOS access.
Always be concise.
EOF
```

## Daemon Management

```bash
pigeon-claw start      # Start as background daemon
pigeon-claw stop       # Stop the daemon
pigeon-claw restart    # Restart (stop + start)
pigeon-claw status     # Check if running
pigeon-claw logs       # Tail logs in real-time
pigeon-claw doctor     # Diagnose config, permissions, and connectivity
```

To keep the Mac awake and connected:
```bash
sudo pmset -a sleep 0
sudo pmset -a networkoversleep 0
```

### Doctor

Run `pigeon-claw doctor` to check everything at once:

```
$ pigeon-claw doctor

[Config]
  ✓ Config found: ~/.pigeon-claw/config
  ✓ DISCORD_TOKEN is set
  ✓ PROVIDER_PRIORITY is set

[Claude CLI]
  ✓ Binary: ~/.local/bin/claude
  ✓ Version: 2.1.91

[Ollama]
  ✓ Ollama is running (localhost:11434)

[macOS Permissions]
  ✓ Screen Recording
  ✓ Accessibility

[Daemon]
  ✓ Running (PID 46062)

---
✓ 10 passed
```

## Tools (for API providers)

`claude-cli` uses its own built-in tools (shell, file access, web search, etc.).

API providers (claude, openai, gemini, ollama) use pigeon-claw's built-in tools:

| Tool | Description |
|---|---|
| `shell_exec` | Execute any shell command |
| `read_file` | Read file contents |
| `write_file` | Write/create files |
| `screenshot` | Capture macOS screen |
| `list_dir` | List directory contents |
| `osascript` | Run AppleScript for macOS automation |

## Status Reactions

The bot reacts to your messages with emoji to show what's happening:

| Emoji | Meaning |
|---|---|
| 👀 | Processing your request |
| ✅ | Completed (simple response) |
| ⚙ | Completed (used tools) |
| 🔧 | Completed (heavy tool use, 6+ calls) |
| 📸 | Screenshot included |
| ⚡ | Fallback provider was used |
| ❌ | All providers failed |

When `claude-cli` is running a complex task, you'll also see intermediate status updates (e.g., `🔧 shell_exec`, `thinking...`) that auto-delete when the response arrives.

## Architecture

```mermaid
flowchart LR
    U[Discord User] --> H[Handler]
    H --> R[Router]
    R --> S[(Session)]
    R --> P1[claude-cli]
    R -.->|failover| P2[ollama / API]

    P1 -->|"--resume --session-id"| CLI[Claude CLI]
    P2 -->|full history| LLM[LLM API]

    CLI --> H
    LLM --> H
    H --> U
```

**Agent CLIs** (Claude, Codex, Gemini) keep the conversation in their own session stores. pigeon-claw stores only, per channel, the chosen agent/model, each agent's native session ID, and a text log of the conversation (`channel_<id>.log.jsonl`, never trimmed). Only the new message is sent each turn. A session is replaced only when the agent reports it no longer exists — then a new one is seeded from the log. Cancels, timeouts and failed runs keep it. API providers fall back to a sliding window (last N messages).

---

## Korean

pigeon-claw는 Discord 기반 원격 Mac 에이전트입니다. openclaw의 무거운 토큰 사용을 해결하기 위한 경량 프록시로, Discord 채널에서 대화하면 LLM이 Mac을 자율 제어합니다.

자세한 내용은 위 영문 문서를 참고하세요. 기본 응답 언어는 한국어로 설정되어 있습니다.

## License

MIT
