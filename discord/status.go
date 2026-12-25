package discord

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/i18n"
	"github.com/tackish/pigeon-claw/update"
)

// sendStatus answers !status with everything known
// about this channel: which process replied, what is running or waiting,
// which providers and models are configured, and the last request/error.
//
// This used to be three commands — !status, !provider and !debug — that
// overlapped so heavily you had to run all three to get a whole picture.
func (h *Handler) sendStatus(s *discordgo.Session, channelID string) {
	sess := h.router.GetSessions().GetOrCreate(channelID)

	// Host, PID and version identify which process answered. Every instance
	// on the token replies, so two answers here means two bots are live —
	// the thing that makes every command run twice. A machine-local lock
	// cannot catch a duplicate on another host, so surface it instead.
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
	}

	s.ChannelTyping(channelID)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	load := readSysLoad(ctx)
	cancel()

	var sb strings.Builder
	mark := hostMark(runtime.GOOS)
	if mark != "" {
		mark += " "
	}
	fmt.Fprintf(&sb, "**Status** — %s`%s` pid %d, v%s\n", mark, host, os.Getpid(), update.Current())
	if l := load.String(); l != "" {
		sb.WriteString("- " + l + "\n")
	}
	if t := h.topicStatus(channelID); t != "" {
		sb.WriteString("- " + t + "\n")
	}
	fmt.Fprintf(&sb, "- Channel: `%s`\n", channelID)
	agent := h.router.AgentFor(channelID)
	for _, p := range h.router.GetProviders() {
		if p.Name() == agent {
			fmt.Fprintf(&sb, "- Agent: **%s** · %s\n", agentLabel(agent), h.setupName(channelID, p))
		}
	}
	sb.WriteString("- " + i18n.F("Conversation log: %d entries", sess.LastSeq()) + "\n")
	natives := sess.NativeSessions()
	for _, p := range h.router.GetProviders() {
		n, ok := natives[p.Name()]
		if !ok {
			continue
		}
		fmt.Fprintf(&sb, "- "+i18n.T("%s session: `%s` · 📁 `%s`")+"\n", agentLabel(p.Name()), n.ID,
			shortPath(h.router.SessionDir(channelID, p.Name())))
	}

	// A queued message is answered with nothing but a 📥 reaction, so this
	// is the only place the user can see it is still coming.
	if active, ok := h.activeRequests.Load(channelID); ok {
		preview, _ := active.(string)
		if len(preview) > 60 {
			preview = preview[:60] + "..."
		}
		sb.WriteString("- " + i18n.F("Working on: `%s`", preview) + "\n")
	}
	if waiting := h.queueFor(channelID).depth(); waiting > 0 {
		sb.WriteString("- " + i18n.F("Queued: %d", waiting) + "\n")
	}

	sb.WriteString("\n" + i18n.T("**Agents** (only the picked one runs — no automatic switching)") + "\n")
	current := h.router.AgentFor(channelID)
	active := sess.GetActiveProvider()
	for _, p := range h.router.GetProviders() {
		marker := ""
		if p.Name() == current {
			marker = i18n.T(" ← this channel")
		}
		if p.Name() == active {
			marker += i18n.T(" · last reply")
		}
		fmt.Fprintf(&sb, "- %s (%s)%s\n", agentLabel(p.Name()), h.setupName(channelID, p), marker)
	}

	if usage := h.usageLines(); usage != "" {
		sb.WriteString("\n" + i18n.T("**Usage** (as of the last reply)") + "\n" + usage)
	}

	if debug := h.router.GetDebug(channelID); debug != nil {
		if !debug.LastRequestAt.IsZero() {
			sb.WriteString("\n**Last Request**\n")
			fmt.Fprintf(&sb, "- Time: %s\n", debug.LastRequestAt.Format("2006-01-02 15:04:05"))
			fmt.Fprintf(&sb, "- Message: `%s`\n", debug.LastRequestMsg)
			if !debug.LastCompleteAt.IsZero() {
				elapsed := debug.LastCompleteAt.Sub(debug.LastRequestAt).Truncate(time.Second)
				fmt.Fprintf(&sb, "- Completed: %s (%s, %d tokens)\n",
					debug.LastCompleteAt.Format("15:04:05"), elapsed, debug.LastTokens)
			} else {
				fmt.Fprintf(&sb, "- Status: **"+i18n.T("working")+"** ("+i18n.T("%s elapsed")+")\n",
					time.Since(debug.LastRequestAt).Truncate(time.Second))
			}
		}
		if debug.LastError != "" {
			sb.WriteString("\n**Last Error**\n")
			fmt.Fprintf(&sb, "- Provider: `%s`\n", debug.LastProvider)
			fmt.Fprintf(&sb, "- Time: %s\n", debug.LastErrorAt.Format("2006-01-02 15:04:05"))
			fmt.Fprintf(&sb, "- Error:\n```\n%s\n```\n", debug.LastError)
		}
	}

	sent, err := s.ChannelMessageSend(channelID, sb.String())
	// Read the channel back: a second reply to this same command is a
	// duplicate instance, which no machine-local check can see.
	if err == nil && sent != nil {
		go h.checkForTwin(s, channelID, sent.ID, "**Status**")
	}
}
