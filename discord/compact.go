package discord

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bwmarrin/discordgo"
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
	h.activeRequests.Store(channelID, "세션 압축")
	defer h.activeRequests.Delete(channelID)
	h.inflight.Add(1)
	defer h.inflight.Done()
	stopTyping := h.startTyping(ctx, s, channelID)
	defer stopTyping()

	agent := agentLabel(h.router.AgentFor(channelID))
	status, _ := s.ChannelMessageSend(channelID, "-# 🗜 "+agent+" 세션 압축 중...")
	if status != nil {
		defer s.ChannelMessageDelete(channelID, status.ID)
	}

	res, err := h.router.Compact(ctx, channelID)
	switch {
	case ctx.Err() != nil:
		s.ChannelMessageSend(channelID, "-# 🛑 압축을 취소했습니다.")
	case err != nil:
		s.ChannelMessageSend(channelID, "-# ⚠️ 압축하지 못했습니다: "+compactError(err))
	default:
		s.ChannelMessageSend(channelID, "-# "+compactSummary(agent, res.CompactResult))
	}
}

// compactSummary says what a compaction did, as far as it is known.
func compactSummary(agent string, r provider.CompactResult) string {
	var b strings.Builder
	b.WriteString("🗜 " + agent + " 세션을 압축했습니다")
	switch {
	case r.Before > 0 && r.After > 0:
		fmt.Fprintf(&b, ": %s → %s 토큰", formatCount(r.Before), formatCount(r.After))
	case r.Before > 0:
		fmt.Fprintf(&b, " (압축 전 %s 토큰)", formatCount(r.Before))
	}
	b.WriteString(". 대화는 요약으로 이어집니다.")
	return b.String()
}

func compactError(err error) string {
	if errors.Is(err, provider.ErrSessionBusy) {
		return "세션이 다른 곳에서 쓰이고 있습니다. 잠시 후 다시 시도하세요."
	}
	return err.Error()
}
