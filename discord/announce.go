package discord

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/config"
	"github.com/tackish/pigeon-claw/i18n"
	"github.com/tackish/pigeon-claw/update"
)

// After a restart nothing in the chat said which build came up, so there
// was no telling whether an update had taken. The bot now says so in its
// channels on every start, and keeps the version in its Discord status.

// lastVersionPath records the version the previous start ran.
func lastVersionPath() string {
	return filepath.Join(filepath.Dir(config.Path()), "last_version")
}

// versionLabel is how a version is shown: "v0.0.68", or "dev" for a local
// build.
func versionLabel(v string) string {
	if v == "" || v == "dev" {
		return "dev"
	}
	return "v" + strings.TrimPrefix(v, "v")
}

// startNotice is the line posted when the bot comes up: the version, and
// the one it replaced when that differs.
func startNotice(prev, cur string) string {
	if prev != "" && prev != cur {
		return "-# " + i18n.F("🕊️ pigeon-claw **%s** started (updated %s → %s)",
			versionLabel(cur), versionLabel(prev), versionLabel(cur))
	}
	return "-# " + i18n.F("🕊️ pigeon-claw **%s** started", versionLabel(cur))
}

// announceQuiet is how soon after the last start a start of the same
// version goes unannounced: a bot that keeps crashing and being restarted
// must not fill its channels with notices.
const announceQuiet = time.Minute

func shouldAnnounce(prev, cur string, last, now time.Time) bool {
	return prev != cur || last.IsZero() || now.Sub(last) >= announceQuiet
}

// StatusText is the bot's Discord status: the running version.
func StatusText() string {
	return "pigeon-claw " + versionLabel(update.Current())
}

// AnnounceStart posts the start notice in the channels the bot answers in
// (not the mention-only ones, which are shared), and in extra — the channel
// an !update came from — if that is not one of them.
func (h *Handler) AnnounceStart(s *discordgo.Session, extra string) {
	cur := update.Current()
	prev, last := "", time.Time{}
	if data, err := os.ReadFile(lastVersionPath()); err == nil {
		prev = strings.TrimSpace(string(data))
		if st, err := os.Stat(lastVersionPath()); err == nil {
			last = st.ModTime()
		}
	}
	if err := os.WriteFile(lastVersionPath(), []byte(cur+"\n"), 0600); err != nil {
		slog.Warn("could not record the running version", "error", err)
	}
	if !shouldAnnounce(prev, cur, last, time.Now()) {
		slog.Info("restarted again within a minute; not announcing", "version", versionLabel(cur))
		return
	}

	text := startNotice(prev, cur)
	allowed, _ := h.channelLists()
	targets := allowed
	if extra != "" && !contains(allowed, extra) {
		if _, _, serves := h.channelPolicy(extra); serves {
			targets = append(targets, extra)
		}
	}
	for _, ch := range targets {
		if _, err := s.ChannelMessageSend(ch, text); err != nil {
			slog.Warn("could not post the start notice", "channel", ch, "error", err)
		}
	}
	slog.Info("announced start", "version", versionLabel(cur), "previous", prev, "channels", len(targets))
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
