package discord

import (
	"context"
	"errors"
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/i18n"
	"github.com/tackish/pigeon-claw/provider"
)

// internalCompact marks a queued !compact run; never typed by a user.
const internalCompact = "\x00compact"

// queueCompact puts a compaction on the channel's queue, so it runs after
// whatever is running now — compacting a session mid-turn would cut the
// agent off — and nothing starts on the session while it runs.
func (h *Handler) queueCompact(s *discordgo.Session, channelID string) {
	h.dispatch(s, &discordgo.MessageCreate{Message: &discordgo.Message{
		ChannelID: channelID,
		Content:   internalCompact,
		Author:    &discordgo.User{},
	}}, false)
}

// runCompact compacts the channel's agent session. Runs in the channel's
// queue slot.
func (h *Handler) runCompact(s *discordgo.Session, m *discordgo.MessageCreate) {
	channelID := m.ChannelID
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.cancelFuncs.Store(channelID, cancel)
	defer h.cancelFuncs.Delete(channelID)
	h.activeRequests.Store(channelID, i18n.T("compacting the session"))
	defer h.activeRequests.Delete(channelID)
	h.inflight.Add(1)
	defer h.inflight.Done()
	stopTyping := h.startTyping(ctx, s, channelID)
	defer stopTyping()

	agent := agentLabel(h.router.AgentFor(channelID))
	status, _ := s.ChannelMessageSend(channelID, "-# 🗜 "+i18n.F("Compacting the %s session...", agent))
	if status != nil {
		defer s.ChannelMessageDelete(channelID, status.ID)
	}

	res, err := h.router.Compact(ctx, channelID)
	switch {
	case ctx.Err() != nil:
		s.ChannelMessageSend(channelID, "-# "+i18n.T("🛑 Compaction cancelled."))
	case err != nil:
		s.ChannelMessageSend(channelID, "-# "+i18n.T("⚠️ Could not compact: ")+compactError(err))
	default:
		s.ChannelMessageSend(channelID, "-# "+compactSummary(agent, res.CompactResult))
	}
}

// compactSummary says what a compaction did, as far as it is known.
func compactSummary(agent string, r provider.CompactResult) string {
	var b strings.Builder
	b.WriteString("🗜 " + i18n.F("Compacted the %s session", agent))
	switch {
	case r.Before > 0 && r.After > 0:
		b.WriteString(": " + i18n.F("%s → %s tokens", formatCount(r.Before), formatCount(r.After)))
	case r.Before > 0:
		b.WriteString(" " + i18n.F("(%s tokens before)", formatCount(r.Before)))
	}
	b.WriteString(i18n.T(". The conversation continues from the summary."))
	return b.String()
}

func compactError(err error) string {
	if errors.Is(err, provider.ErrSessionBusy) {
		return i18n.T("The session is in use elsewhere. Try again in a moment.")
	}
	return err.Error()
}
