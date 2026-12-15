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
	"github.com/tackish/pigeon-claw/i18n"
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

const channelUsage = "`!channel add <channel ID or #channel> [mention]` · `!channel remove <channel>` · `!channels` (list)"

// handleChannel adds or removes a channel this bot answers in. The change
// is written to the config file and applies at once — no restart.
func (h *Handler) handleChannel(s *discordgo.Session, channelID, args string) {
	fields := strings.Fields(args)
	if len(fields) == 0 || fields[0] == "list" {
		h.sendChannelList(s, channelID)
		return
	}
	if len(fields) < 2 || (fields[0] != "add" && fields[0] != "remove") {
		s.ChannelMessageSend(channelID, "-# "+i18n.T(channelUsage))
		return
	}
	match := channelRefRe.FindStringSubmatch(fields[1])
	if match == nil {
		s.ChannelMessageSend(channelID, "-# "+i18n.T("⚠️ Give a channel ID (a number) or a `#channel` mention."))
		return
	}
	target := match[1]
	allowed, mention := h.channelLists()
	if len(allowed) == 0 && len(mention) == 0 {
		s.ChannelMessageSend(channelID, "-# "+i18n.T("There is no channel filter now, so the bot answers in every channel. Nothing to add."))
		return
	}

	switch fields[0] {
	case "add":
		mentionOnly := len(fields) > 2 && fields[2] == "mention"
		ch, err := s.Channel(target)
		if err != nil {
			s.ChannelMessageSend(channelID, "-# "+i18n.F("⚠️ Channel `%s` not found. Check that the bot can see it.", target))
			return
		}
		allowed = slices.DeleteFunc(allowed, func(id string) bool { return id == target })
		mention = slices.DeleteFunc(mention, func(id string) bool { return id == target })
		kind := i18n.T("answers every message")
		if mentionOnly {
			mention = append(mention, target)
			kind = i18n.T("answers only @mentions")
		} else {
			allowed = append(allowed, target)
		}
		if !h.saveChannels(s, channelID, allowed, mention) {
			return
		}
		s.ChannelMessageSend(channelID, "-# "+i18n.F("✅ Added <#%s> (`%s`) — %s. Saved to the config file; it applies now, no restart.", target, ch.Name, kind))

	case "remove":
		was := slices.Contains(allowed, target) || slices.Contains(mention, target)
		if !was {
			s.ChannelMessageSend(channelID, "-# "+i18n.F("<#%s> is not in the list.", target))
			return
		}
		allowed = slices.DeleteFunc(allowed, func(id string) bool { return id == target })
		mention = slices.DeleteFunc(mention, func(id string) bool { return id == target })
		if len(allowed) == 0 && len(mention) == 0 {
			// An empty filter means every channel, the opposite of removing one.
			s.ChannelMessageSend(channelID, "-# "+i18n.T("⚠️ The last channel can't be removed — with an empty list the bot would answer in every channel."))
			return
		}
		if !h.saveChannels(s, channelID, allowed, mention) {
			return
		}
		s.ChannelMessageSend(channelID, "-# "+i18n.F("Removed <#%s> — the bot no longer answers there.", target))
	}
}

func (h *Handler) saveChannels(s *discordgo.Session, channelID string, allowed, mention []string) bool {
	if err := config.SetChannels(config.Path(), allowed, mention); err != nil {
		slog.Error("failed to save channels", "error", err)
		s.ChannelMessageSend(channelID, "-# "+i18n.T("⚠️ Could not write the config file: ")+err.Error())
		return false
	}
	h.SetChannels(allowed, mention)
	slog.Info("channels changed", "allowed", allowed, "mention", mention)
	return true
}

func (h *Handler) sendChannelList(s *discordgo.Session, channelID string) {
	allowed, mention := h.channelLists()
	if len(allowed) == 0 && len(mention) == 0 {
		s.ChannelMessageSend(channelID, "-# "+i18n.T("No channel filter — the bot answers in every channel.")+"\n-# "+i18n.T(channelUsage))
		return
	}
	var sb strings.Builder
	sb.WriteString(i18n.F("**Channels this bot answers in** (%d)", len(allowed)+len(mention)) + "\n")
	line := func(id, kind string) {
		fmt.Fprintf(&sb, "- <#%s> `%s` — %s%s\n", id, id, kind, h.channelNote(s, id, channelID))
	}
	for _, id := range allowed {
		line(id, i18n.T("every message"))
	}
	for _, id := range mention {
		line(id, i18n.T("@mentions only"))
	}
	sb.WriteString("-# " + i18n.T(channelUsage))
	s.ChannelMessageSend(channelID, sb.String())
}

// channelNote marks the channel the list was asked in, the channel's
// agent, and channels the bot can no longer see (deleted, or no access).
func (h *Handler) channelNote(s *discordgo.Session, id, here string) string {
	var notes []string
	if id == here {
		notes = append(notes, i18n.T("📍 this channel"))
	}
	if _, err := s.State.Channel(id); err != nil {
		if _, err := s.Channel(id); err != nil {
			notes = append(notes, i18n.T("⚠️ the bot can't see it"))
		}
	}
	if h.router != nil {
		agent := h.router.AgentFor(id)
		notes = append(notes, shortAgentLabel(agent)+" · "+shortPath(h.router.SessionDir(id, agent)))
	}
	if len(notes) == 0 {
		return ""
	}
	return " · " + strings.Join(notes, " · ")
}
