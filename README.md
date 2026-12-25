<p align="center">
  <img src="assets/pigeon.png" width="140" alt="pigeon-claw" />
</p>

<h1 align="center">pigeon-claw</h1>

<p align="center">
  <strong>Drive Claude Code, Codex and Antigravity on your Mac from Discord.</strong>
</p>

<p align="center">
  <a href="#install">Install</a> •
  <a href="#setup">Setup</a> •
  <a href="#using-it">Using it</a> •
  <a href="#commands">Commands</a> •
  <a href="#configuration">Config</a>
</p>

---

<p align="center">
  <img src="assets/flow.gif" width="720" alt="A message from Discord reaches the pigeon on your Mac, which steers Claude Code, Codex or Antigravity; the answer comes back to Discord" />
</p>

Write in a Discord channel. The pigeon on your Mac hands it to the agent you picked — Claude Code, Codex or Antigravity — which does the work there, and the answer comes back to the channel. Each channel has its own agent, model and session; switch between them from one menu.

<p align="center">
  <img src="assets/sessions.gif" width="720" alt="The agent works in its session on disk; on a restart pigeon-claw notes the stopped request, reads its notes on start, resumes the same session ID, and !model points the channel to another session" />
</p>

Nothing lives only in the bot. The agent keeps its own session files; pigeon-claw keeps a note per channel (which agent, which session ID) and, when it stops, a note of the request that was running. On start it reads both and resumes that same session ID with the request, telling the agent to check how far it got and finish the rest — or, if the answer was already there, just posts it. `!model` points the channel's note to another session.

## Install

```bash
brew tap tackish/pigeon-claw https://github.com/tackish/pigeon-claw
brew install pigeon-claw
```

From source: `git clone https://github.com/tackish/pigeon-claw.git && cd pigeon-claw && make build`.

Needs macOS and at least one agent CLI, signed in:

| Agent | Install and sign in |
|---|---|
| Claude Code | `npm install -g @anthropic-ai/claude-code` → `claude login` |
| Codex | `codex` installed → `codex login` |
| Antigravity | `agy` installed and signed in |

### Windows (preview)

In PowerShell:

```powershell
irm https://raw.githubusercontent.com/tackish/pigeon-claw/main/install.ps1 | iex
```

It puts `pigeon-claw.exe` in `%LOCALAPPDATA%\pigeon-claw` and on your PATH. Then `pigeon-claw init` and `pigeon-claw start`, as below. Install the agent CLIs with their own Windows installers (`claude.exe`, `codex.exe`); Claude Code on Windows also needs Git for Windows. For Antigravity, `!model` lists agy's saved sessions with the `sqlite3` command, which Windows lacks: `winget install SQLite.SQLite` (without it, Antigravity works but its saved sessions don't show).

How it differs from the Mac:

- `start` runs the bot hidden in the background and adds it to the user's Run key, so it starts at every sign-in (no restart after a crash). `stop` asks it to save what it was doing and shut down. Take it out of sign-in with `reg delete HKCU\Software\Microsoft\Windows\CurrentVersion\Run /v pigeon-claw /f`.
- `!update` downloads the newest release from GitHub and restarts on it; running `install.ps1` again does the same.
- `!cancel` ends the agent and everything it started.
- If Codex can't run its app server on Windows, pigeon-claw runs each request with `codex exec`: it works, but a message sent mid-request waits for the next one, and Codex sub-agents end with the request.
- Agents are told to use PowerShell. There are no macOS permission checks.

> **Claude subscription and third-party tools.** pigeon-claw runs the official `claude` CLI; it never touches its tokens. Driving a subscription through any wrapper may still conflict with [Anthropic's Consumer Terms](https://www.anthropic.com/policies/consumer-terms). Use at your own risk. Google's terms do not allow sharing one person's Antigravity quota: keep it to channels only you use.

## Setup

### 1. Make a Discord bot

1. [Discord Developer Portal](https://discord.com/developers/applications) → **New Application**.
2. **Bot** tab → **Reset Token** → copy the token. Turn on **Message Content Intent**. Leave **Requires OAuth2 Code Grant** off.
3. **OAuth2** tab → URL Generator → scope **`bot`** → permissions `Send Messages`, `Attach Files`, `Read Message History`, `View Channels`, `Embed Links`, `Add Reactions`, `Manage Channels` (for the usage in the channel topic; or `Administrator`).
4. Open the generated URL → pick your server → **Authorize**.

### 2. Run the wizard

```bash
pigeon-claw init
```

It asks for the bot token and the channels, shows which agent CLIs are installed, and checks macOS permissions (Full Disk Access, Accessibility, Screen Recording, Automation). The config goes to `~/.pigeon-claw/config`.

### 3. Start

```bash
pigeon-claw start     # in the background
```

Write in the channel. To add channels later: `!channel add <#channel or ID>` (add `mention` to answer only when @mentioned). Channel IDs: Discord → Settings → Advanced → Developer Mode, then right-click a channel → **Copy Channel ID**.

## Using it

### Talk

Write what you want done. While the agent works:

- What it does shows up in order, between what it says: `🔧 go test ./...`, `📄 Read main.go`, `✏️ Edit e280.py (+22 −3)`. A live progress message sits at the bottom with its checklist, sub-agents and background jobs.
- What it writes reaches the channel as it writes it. Pictures it opens or saves are posted too.
- You can keep writing; your messages reach the same run.
- A background job or sub-agent that ends leaves `✅ background command: … done`.
- Every reply ends with a footer: time, agent and model, session and folder, usage.

```
✅ Done | 2m5s | 1.5k tokens
🤖 Claude Code · claude-opus-5-5[1m] · 🧠 high
🧵 session 322b8c1d · 📁 ~/work/app
📊 Claude 7d 84% ⚠️ · Codex 30d 25%
```

Runs have no time limit. `!cancel` stops one. A run of 3 minutes or more mentions you when it ends.

### `!model` — agent, model, effort, session

One menu for everything. On top it says what answers this channel — agent, model, effort, session — and whether a request is running on it or still finishing on what you had before.

1. **A button per agent**; the green one is in use. Press another and the channel switches at once, to the model it last had there. Only that agent answers, even when it is out of quota; nothing moves to another agent by itself.
2. **Its models**, listed live by the CLI.
3. **Effort** — how hard the model thinks, as a row of steps from the levels that model has (`low` … `max`, `ultra` on some Codex models). Blue is the default, green your pick; press green again for the default. Pressing one while a request runs is fine: that request finishes as it started, the next one uses the new level. Models without the setting don't show the steps; Antigravity has it in the model's name (`…-high`). Codex's **persistent** mode (GPT-6.3 Astra, Codex 0.179 or later) comes last, marked ⏳ and left out of the gauge: it doesn't think deeper, it keeps at one request on its own, for hours or more, checking and fixing until nothing useful is left. It uses a lot; `!cancel` stops it. After a Codex update, pigeon-claw restarts its Codex server once nothing runs on it, so new models and levels show up.
4. **Its sessions.**
   - **Start a new session…**: a fresh conversation in a folder you pick, like in Finder:

     ```
     📂 ~ › game-design › game                  ← the folder open now
     [ ~ › ] [ game-design › ] [ game ]          ← breadcrumb: press one to go up to it
     [ 📁 Open a subfolder (12) ▾ ]              ← go into a subfolder (by name, ◀ ▶ for more)
     [ 🕘 Go to a recent work folder ▾ ]         ← where sessions recently worked
     [ ✅ Start in "game" ] [ ✏️ Type a path ] [ Back ]
     ```

     It opens on the folder the channel works in: press ✅ right away to clear the context and carry on from your notes there (`state.md`). Folders with a `state.md`, `CLAUDE.md` or `AGENTS.md`, or a git repo, say so. ✅ asks for a name (optional) — what the session goes by in this menu, the Claude/Codex app and `claude --resume`. Antigravity names its own.
   - **Saved sessions** on this Mac — the one in use, then the same folder's, then the latest. Picking one resumes that very session (the same session file) in its own folder. Sessions from the Claude app, VS Code or a terminal show up here too.

Starting a new session resets only that agent; the channel's other agents keep theirs. Don't drive one session from two places at once.

**Where the agent works.** A session always runs in the folder it was started in. Ask it to read `state.md` and it reads the one there; the footer's 📁 shows which folder that is. An agent switched to without a session of its own starts in the channel's folder, so it sees the same files.

### `!handoff` — move the work to another agent

`!handoff gpt-5.5` (or `!handoff codex`, or no argument for a menu): the current agent writes a handoff note — goal, state, decisions, next steps — and the next agent gets it with your next message. If the current agent can't answer (e.g. out of quota), the conversation log stands in for the note.

`!model` only switches; nothing is handed over. Wherever the channel changes agent — here, or with a switch button — the effort steps come with the message.

### When an agent can't answer

The reply says why (usage limit, bad model, error), with buttons to switch or hand over. 🔄 on it reruns the message on the agent you moved to.

### Usage

Every agent's subscription usage is read every 5 minutes and after replies. It is shown in full in every footer, in `!usage`, and in the topic of each channel the bot answers in, rewritten every 6 minutes with how busy the machine is: `🍎 Claude 5h 12% 7d 40% · Codex 7d 3% · CPU 23% GPU 5% · 15:04 기준`. Each machine reads its own logins and writes only its own channels' topics (🍎 Mac, 🪟 Windows), so one bot run on a Mac and a Windows PC keeps them apart; mention-only channels, which may be shared, are left alone. The bot needs the **Manage Channels** permission for this. The bot's Discord status is left empty, since both machines would share it. Crossing 80/90/95% warns once with handoff buttons; **Don't ask again** or `!usage warn off` turns that off.

### Restarts and updates

`pigeon-claw restart`, `!update` or a brew upgrade stop the running request and tell the channel (⏸️). After the restart the agent picks it up in its session, and queued messages run as sent. Sub-agents and background commands of the stopped Claude run end with it; only what the agent detached (`nohup`) keeps running.

## Commands

| Command | What it does |
|---|---|
| `!model` | Pick the agent, model, effort and session, or start a new session |
| `!handoff [model]` | Hand the work over with a note from the current agent |
| `!compact` | Have the agent summarize the session and carry on from the summary (fewer tokens per request) |
| `!cancel` | Stop the running request and the queue (`!cancel all` also stops Codex sub-agents) |
| `!reset` | Start the channel's conversation over for every agent (the agent/model choice stays) |
| `!status` | Machine (🍎/🪟) and its CPU/GPU, agent, folder, sessions, usage, queue, last error |
| `!usage` | Re-read every agent's usage now; `!usage warn on\|off` |
| `!channels` | Channels this bot answers in, with their agent and folder |
| `!language [en\|ko]` | The language of the bot's own messages: English (default) or 한국어. Agents answer in the language you write in |
| `!channel add\|remove <channel> [mention]` | Answer in another channel too, or stop; saved, no restart |
| `!update` | Update pigeon-claw and restart |
| `!help` | This list |

Reactions on your message: 👀 working · ✅ ⚙ 🔧 done · ⏸️ stopped by a restart · 🛑 cancelled · ❌ failed.

## Configuration

`~/.pigeon-claw/config` (written by `pigeon-claw init`). Only the bot token is required: the agent, model and session of each channel are picked in Discord with `!model`, and every installed agent CLI (Claude Code, Codex, Antigravity) is offered there. A channel that never picked one uses Claude Code, or the first installed.

| Variable | Default | |
|---|---|---|
| `DISCORD_TOKEN` | — | Bot token (required) |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `ALLOWED_CHANNELS` | all | Channels that answer every message; written by `!channel` |
| `MENTION_CHANNELS` | — | Channels that answer only @mentions; written by `!channel` |
| `USAGE_WARNINGS` | on | `off` stops the 80/90/95% warnings; written by `!usage warn` |
| `LANGUAGE` | `en` | Language of the bot's messages (`en`, `ko`); written by `!language` |

Channel lists are picked up within seconds; other changes need `pigeon-claw restart`. Your own system prompt goes in `~/.pigeon-claw/prompt.md`. `pigeon-claw doctor` names keys an older version wrote that are no longer used.

Agents save pictures to `$PIGEON_OUTBOX` to post them; the default prompt tells them so.

## Running it

```bash
pigeon-claw start | stop | restart | status
pigeon-claw logs       # follow the log
pigeon-claw doctor     # check config, CLIs, permissions, daemon
```

Keep the Mac awake: `sudo pmset -a sleep 0 && sudo pmset -a networkoversleep 0`.

## License

MIT
