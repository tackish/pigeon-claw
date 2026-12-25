package discord

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
		h.recordTopic(ch, err)
	}
}

// topicResult is how the last try at a channel's topic went.
type topicResult struct {
	at  time.Time
	err string // "" when it was set
}

// recordTopic keeps the result for !status and logs when it changes: a
// failure the first time it is seen (it repeats every try until someone
// changes the bot's permissions), and the first success after one.
func (h *Handler) recordTopic(ch string, err error) {
	now := topicResult{at: time.Now(), err: topicError(err)}
	prev, seen := h.topics.Swap(ch, now)
	before := ""
	if seen {
		before = prev.(topicResult).err
	}
	switch {
	case now.err != "" && now.err != before:
		if strings.Contains(now.err, "403") {
			slog.Warn("cannot set the channel topic: give the bot the Manage Channels permission", "channel", ch, "error", now.err)
		} else {
			slog.Warn("cannot set the channel topic", "channel", ch, "error", now.err)
		}
	case now.err == "" && (before != "" || !seen):
		slog.Info("channel topic set", "channel", ch)
	}
}

// topicError is err as Discord put it: "403 Missing Permissions (50013)".
func topicError(err error) string {
	if err == nil {
		return ""
	}
	var rest *discordgo.RESTError
	if errors.As(err, &rest) && rest.Response != nil {
		if rest.Message != nil && rest.Message.Message != "" {
			return fmt.Sprintf("%d %s (%d)", rest.Response.StatusCode, rest.Message.Message, rest.Message.Code)
		}
		return rest.Response.Status
	}
	return err.Error()
}

// topicStatus is the !status line on channelID's topic ("" when this
// machine does not keep it).
func (h *Handler) topicStatus(channelID string) string {
	v, ok := h.topics.Load(channelID)
	if !ok {
		return ""
	}
	r := v.(topicResult)
	if r.err != "" {
		return i18n.F("Channel topic: could not set it (%s) — %s", relativeTime(r.at), r.err)
	}
	return i18n.F("Channel topic: updated %s", relativeTime(r.at))
}
