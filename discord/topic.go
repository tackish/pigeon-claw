package discord

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/i18n"
)

// topicInterval is how often this machine rewrites its channels' topics.
// Discord lets a channel's topic change twice in ten minutes; this stays
// clear of that.
const topicInterval = 6 * time.Minute

// topicChannels are the channels whose topic this machine keeps: the ones
// it answers in. Mention-only channels can be shared with the bot on
// another machine, and with no channel list it would be every channel the
// bot can see, so neither gets one.
func (h *Handler) topicChannels() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []string
	for ch, ok := range h.allowedChannels {
		if ok {
			out = append(out, ch)
		}
	}
	sort.Strings(out)
	return out
}

// topicLine is a channel's topic: the machine, every agent's usage and how
// busy the machine is — "🍎 Claude 5h 12% 7d 40% · Codex 7d 3% · CPU 23%
// GPU 5% · 15:04 기준".
func topicLine(mark, usage string, load sysLoad, at time.Time) string {
	var parts []string
	for _, p := range []string{usage, load.String(), i18n.F("as of %s", at.Format("15:04"))} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	line := strings.Join(parts, " · ")
	if mark != "" {
		line = mark + " " + line
	}
	return truncate(line, 1024)
}

// watchTopics keeps this machine's channel topics current until stop.
func (h *Handler) watchTopics(s *discordgo.Session, stop <-chan struct{}) {
	ticker := time.NewTicker(topicInterval)
	defer ticker.Stop()
	for {
		h.updateTopics(s)
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
	}
}

func (h *Handler) updateTopics(s *discordgo.Session) {
	channels := h.topicChannels()
	if len(channels) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	load := readSysLoad(ctx)
	cancel()
	topic := topicLine(hostMark(runtime.GOOS), h.usage.line(h.router.DefaultAgent()), load, time.Now())
	for _, ch := range channels {
		_, err := s.ChannelEdit(ch, &discordgo.ChannelEdit{Topic: topic})
		if err == nil {
			h.topicFailed.Delete(ch)
			continue
		}
		// Said once per channel: it fails the same way every time until
		// someone changes the bot's permissions.
		if _, said := h.topicFailed.LoadOrStore(ch, true); said {
			continue
		}
		var rest *discordgo.RESTError
		if errors.As(err, &rest) && rest.Response != nil && rest.Response.StatusCode == http.StatusForbidden {
			slog.Warn("cannot set the channel topic: give the bot the Manage Channels permission", "channel", ch)
		} else {
			slog.Warn("cannot set the channel topic", "channel", ch, "error", err)
		}
	}
}
