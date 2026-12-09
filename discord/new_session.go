package discord

import (
	"strings"

	"github.com/bwmarrin/discordgo"
)

// internalNew marks a queued !new run; never typed by a user.
const internalNew = "\x00new "

// queueNewSession puts !new on the channel's queue: a request still
// running would otherwise save its old session back over the new one.
func (h *Handler) queueNewSession(s *discordgo.Session, channelID, agent string) {
	h.dispatch(s, &discordgo.MessageCreate{Message: &discordgo.Message{
		ChannelID: channelID,
		Content:   internalNew + agent,
		Author:    &discordgo.User{},
	}}, false)
}

// runNewSession starts the channel over on a new session in the agent's
// folder under ~/pigeon-claw-sessions. Runs in the channel's queue slot.
func (h *Handler) runNewSession(s *discordgo.Session, m *discordgo.MessageCreate) {
	agent := strings.TrimSpace(strings.TrimPrefix(m.Content, internalNew))
	if agent != "" {
		agent = resolveAgent(agent)
	}
	agent, dir, err := h.router.NewSession(m.ChannelID, agent)
	if err != nil {
		s.ChannelMessageSend(m.ChannelID, "-# ⚠️ 새 세션을 만들지 못했습니다: "+err.Error())
		return
	}
	s.ChannelMessageSend(m.ChannelID, "-# 🆕 새 "+agentLabel(agent)+" 세션 — 폴더 `"+shortPath(dir)+
		"`. 다음 메시지부터 새 대화로 시작합니다.")
}
