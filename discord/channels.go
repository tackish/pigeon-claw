package discord

import (
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/config"
)

// SetChannels replaces the channel filters while the bot runs. Reports
// whether anything changed.
func (h *Handler) SetChannels(allowed, mention []string) bool {
	toSet := func(ids []string) map[string]bool {
		m := make(map[string]bool, len(ids))
		for _, id := range ids {
			m[id] = true
		}
		return m
	}
	a, m := toSet(allowed), toSet(mention)
	h.mu.Lock()
	defer h.mu.Unlock()
	if mapsEqual(a, h.allowedChannels) && mapsEqual(m, h.mentionChannels) {
		return false
	}
	h.allowedChannels, h.mentionChannels = a, m
	return true
}

func mapsEqual(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func (h *Handler) channelLists() (allowed, mention []string) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for id := range h.allowedChannels {
		allowed = append(allowed, id)
	}
	for id := range h.mentionChannels {
		mention = append(mention, id)
	}
	sort.Strings(allowed)
	sort.Strings(mention)
	return allowed, mention
}

var channelRefRe = regexp.MustCompile(`^(?:<#)?(\d{15,25})>?$`)

const channelUsage = "-# `!channel add <채널ID 또는 #채널> [mention]` · `!channel remove <채널>` · `!channels` (목록)"

// handleChannel adds or removes a channel this bot answers in. The change
// is written to the config file and applies at once — no restart.
func (h *Handler) handleChannel(s *discordgo.Session, channelID, args string) {
	fields := strings.Fields(args)
	if len(fields) == 0 || fields[0] == "list" {
		h.sendChannelList(s, channelID)
		return
	}
	if len(fields) < 2 || (fields[0] != "add" && fields[0] != "remove") {
		s.ChannelMessageSend(channelID, channelUsage)
		return
	}
	match := channelRefRe.FindStringSubmatch(fields[1])
	if match == nil {
		s.ChannelMessageSend(channelID, "-# ⚠️ 채널 ID(숫자)나 `#채널` 멘션으로 지정해 주세요.")
		return
	}
	target := match[1]
	allowed, mention := h.channelLists()
	if len(allowed) == 0 && len(mention) == 0 {
		s.ChannelMessageSend(channelID, "-# 지금은 채널 필터가 없어 모든 채널에 응답하고 있습니다. 추가할 필요가 없습니다.")
		return
	}

	switch fields[0] {
	case "add":
		mentionOnly := len(fields) > 2 && fields[2] == "mention"
		ch, err := s.Channel(target)
		if err != nil {
			s.ChannelMessageSend(channelID, fmt.Sprintf("-# ⚠️ 채널 `%s`를 찾을 수 없습니다. 봇이 그 채널을 볼 수 있는지 확인하세요.", target))
			return
		}
		allowed = slices.DeleteFunc(allowed, func(id string) bool { return id == target })
		mention = slices.DeleteFunc(mention, func(id string) bool { return id == target })
		kind := "모든 메시지에 응답"
		if mentionOnly {
			mention = append(mention, target)
			kind = "@멘션에만 응답"
		} else {
			allowed = append(allowed, target)
		}
		if !h.saveChannels(s, channelID, allowed, mention) {
			return
		}
		s.ChannelMessageSend(channelID, fmt.Sprintf("-# ✅ <#%s> (`%s`) 추가 — %s. 설정 파일에 저장했고 재시작 없이 바로 적용됩니다.", target, ch.Name, kind))

	case "remove":
		was := slices.Contains(allowed, target) || slices.Contains(mention, target)
		if !was {
			s.ChannelMessageSend(channelID, fmt.Sprintf("-# <#%s>는 목록에 없습니다.", target))
			return
		}
		allowed = slices.DeleteFunc(allowed, func(id string) bool { return id == target })
		mention = slices.DeleteFunc(mention, func(id string) bool { return id == target })
		if len(allowed) == 0 && len(mention) == 0 {
			// An empty filter means every channel, the opposite of removing one.
			s.ChannelMessageSend(channelID, "-# ⚠️ 마지막 채널은 뺄 수 없습니다 — 목록이 비면 모든 채널에 응답하게 됩니다.")
			return
		}
		if !h.saveChannels(s, channelID, allowed, mention) {
			return
		}
		s.ChannelMessageSend(channelID, fmt.Sprintf("-# <#%s> 제거 — 이제 그 채널에는 응답하지 않습니다.", target))
	}
}

func (h *Handler) saveChannels(s *discordgo.Session, channelID string, allowed, mention []string) bool {
	if err := config.SetChannels(config.Path(), allowed, mention); err != nil {
		slog.Error("failed to save channels", "error", err)
		s.ChannelMessageSend(channelID, "-# ⚠️ 설정 파일에 쓰지 못했습니다: "+err.Error())
		return false
	}
	h.SetChannels(allowed, mention)
	slog.Info("channels changed", "allowed", allowed, "mention", mention)
	return true
}

func (h *Handler) sendChannelList(s *discordgo.Session, channelID string) {
	allowed, mention := h.channelLists()
	if len(allowed) == 0 && len(mention) == 0 {
		s.ChannelMessageSend(channelID, "-# 채널 필터 없음 — 모든 채널에 응답합니다.\n"+channelUsage)
		return
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "**이 봇이 응답하는 채널** (%d개)\n", len(allowed)+len(mention))
	line := func(id, kind string) {
		fmt.Fprintf(&sb, "- <#%s> `%s` — %s%s\n", id, id, kind, h.channelNote(s, id, channelID))
	}
	for _, id := range allowed {
		line(id, "모든 메시지")
	}
	for _, id := range mention {
		line(id, "@멘션만")
	}
	sb.WriteString(channelUsage)
	s.ChannelMessageSend(channelID, sb.String())
}

// channelNote marks the channel the list was asked in, the channel's
// agent, and channels the bot can no longer see (deleted, or no access).
func (h *Handler) channelNote(s *discordgo.Session, id, here string) string {
	var notes []string
	if id == here {
		notes = append(notes, "📍 이 채널")
	}
	if _, err := s.State.Channel(id); err != nil {
		if _, err := s.Channel(id); err != nil {
			notes = append(notes, "⚠️ 봇이 볼 수 없음")
		}
	}
	if h.router != nil {
		dir := h.router.GetSessions().GetOrCreate(id).GetDir()
		notes = append(notes, shortAgentLabel(h.router.AgentFor(id))+" · "+shortPath(dir))
	}
	if len(notes) == 0 {
		return ""
	}
	return " · " + strings.Join(notes, " · ")
}
