package discord

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/provider"
)

// Custom IDs of the !session menu: pick attaches and switches to the
// session's agent; map ("!session codex") only fills that agent's slot.
const (
	sessionSelectID = "session:pick"
	sessionMapID    = "session:map"
)

// offeredSession is one entry of a !session menu.
type offeredSession struct {
	agent string
	info  provider.SessionInfo
}

// agentShortcuts are the one-word agent switches: !claude, !codex, !gemini.
var agentShortcuts = map[string]string{
	"!claude": "claude-cli",
	"!codex":  "codex-cli",
	"!gemini": "gemini-cli",
}

// listAgentSessions gathers saved sessions from every agent that can list
// them, newest first.
func (h *Handler) listAgentSessions(limit int) []offeredSession {
	var all []offeredSession
	for _, p := range h.router.GetProviders() {
		lister, ok := p.(provider.SessionLister)
		if !ok {
			continue
		}
		infos, err := lister.ListSessions(limit)
		if err != nil {
			slog.Warn("listing sessions failed", "agent", p.Name(), "error", err)
			continue
		}
		for _, info := range infos {
			all = append(all, offeredSession{agent: p.Name(), info: info})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].info.Updated.After(all[j].info.Updated) })
	if len(all) > limit {
		all = all[:limit]
	}
	return all
}

// sendSessionPicker offers this machine's recent agent sessions. Picking
// one makes the channel continue that very session — the same session
// file, resumed, not a copy.
func (h *Handler) sendSessionPicker(s *discordgo.Session, channelID, agentArg string) {
	agentFilter := ""
	if agentArg != "" {
		agentFilter = resolveAgent(agentArg)
	}
	var sessions []offeredSession
	for _, o := range h.listAgentSessions(200) {
		if agentFilter == "" || o.agent == agentFilter {
			sessions = append(sessions, o)
		}
		if len(sessions) >= maxMenuOptions {
			break
		}
	}
	if len(sessions) == 0 {
		s.ChannelMessageSend(channelID, "-# 이 머신에 이어갈 수 있는 세션이 없습니다.")
		return
	}

	current := h.router.GetSessions().GetOrCreate(channelID).NativeSessions()
	// A menu may preselect one option: the session the channel's own agent
	// runs. Other agents' sessions here are only labelled.
	inUse := h.router.AgentFor(channelID)
	options := make([]discordgo.SelectMenuOption, 0, len(sessions))
	for _, o := range sessions {
		value := o.agent + "|" + o.info.ID
		h.offered.Store(value, o)

		desc := relativeTime(o.info.Updated) + " · " + shortPath(o.info.Cwd)
		here := false
		if n, ok := current[o.agent]; ok && n.ID == o.info.ID {
			desc = "이 채널의 " + shortAgentLabel(o.agent) + " 세션 · " + desc
			here = o.agent == inUse
		} else if others := h.router.GetSessions().ChannelsUsing(o.agent, o.info.ID); len(others) > 0 {
			desc = "다른 채널에서 사용 중 · " + desc
		}
		options = append(options, discordgo.SelectMenuOption{
			Label:       truncate("["+shortAgentLabel(o.agent)+"] "+o.info.Title, 100),
			Value:       value,
			Description: truncate(desc, 100),
			Default:     here,
		})
	}

	content := "**이어갈 세션 선택**\n" +
		"-# 고른 세션을 그대로 이어서 씁니다 (복사하지 않음). 채널은 그 세션의 에이전트와 폴더로 바뀝니다.\n"
	customID := sessionSelectID
	// Naming the agent in use is the same as plain !session: the pick
	// replaces the session it is running now. Only another agent's slot
	// is filled without switching.
	if agentFilter != "" && agentFilter != h.router.AgentFor(channelID) {
		content = fmt.Sprintf("**%s 세션 지정**\n"+
			"-# 이 채널의 %s 칸에 넣기만 하고, 지금 쓰는 에이전트는 바꾸지 않습니다. 전환·인계·자동 전환 때 이 세션을 이어갑니다.\n",
			agentLabel(agentFilter), agentLabel(agentFilter))
		customID = sessionMapID
	}
	content += "-# 같은 세션을 터미널에서 동시에 쓰지는 마세요."
	_, err := s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Content: content,
		Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.SelectMenu{CustomID: customID, Placeholder: "세션 선택", Options: options},
		}}},
	})
	if err != nil {
		slog.Warn("failed to send session picker", "error", err)
	}
}

// handleSessionSelect attaches the picked session to the channel.
func (h *Handler) handleSessionSelect(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	data := i.MessageComponentData()
	if data.CustomID != sessionSelectID && data.CustomID != sessionMapID {
		return false
	}
	if len(data.Values) == 0 {
		h.respondToComponent(s, i, "선택된 세션이 없습니다.")
		return true
	}
	value := data.Values[0]

	var picked offeredSession
	if v, ok := h.offered.Load(value); ok {
		picked = v.(offeredSession)
	} else {
		// The menu outlived a restart: look the session up again.
		for _, o := range h.listAgentSessions(200) {
			if o.agent+"|"+o.info.ID == value {
				picked = o
				break
			}
		}
	}
	if picked.agent == "" {
		h.respondToComponent(s, i, "세션을 찾을 수 없습니다. `!session`으로 목록을 다시 여세요.")
		return true
	}

	pick := data.CustomID == sessionSelectID
	moved := h.attachSession(i.ChannelID, picked.agent, picked.info.ID, picked.info.Cwd, pick)
	text := fmt.Sprintf("**%s** 칸 → 세션 `%s`", agentLabel(picked.agent), truncate(picked.info.Title, 60))
	if pick {
		h.router.GetSessions().GetOrCreate(i.ChannelID).SetAgentModel(picked.agent, "", false)
		text = "이 채널 → " + text + " 를 이어갑니다 · 작업 폴더 `" + shortPath(picked.info.Cwd) + "`"
	}
	text += moved
	h.respondToComponent(s, i, text)
	return true
}

// attachSession puts an existing session in agent's slot for this channel.
// A session belongs to one channel — two channels resuming it at once
// would run two agents on the same session file — so it is taken from any
// other channel.
//
// moveChannel moves the channel into the session's folder; only a plain
// !session pick does. Otherwise the channel keeps its folder — every agent
// in a channel works in the same one — and the session runs there.
// Returns notes for the user (channels it left, a folder mismatch), or "".
func (h *Handler) attachSession(channelID, agent, id, cwd string, moveChannel bool) string {
	store := h.router.GetSessions()
	var moved []string
	for _, ch := range store.ChannelsUsing(agent, id) {
		if ch != channelID {
			store.GetOrCreate(ch).DropNativeSession(agent)
			moved = append(moved, "<#"+ch+">")
		}
	}
	sess := store.GetOrCreate(channelID)
	sess.AttachSession(agent, id, cwd, moveChannel)
	slog.Info("session attached", "channel", channelID, "agent", agent, "session_id", id, "cwd", cwd,
		"move_channel", moveChannel)
	var notes string
	if len(moved) > 0 {
		notes += " — " + strings.Join(moved, ", ") + " 에서는 연결을 해제했습니다"
	}
	if dir := sess.GetDir(); !moveChannel && cwd != "" && shortPath(cwd) != shortPath(dir) {
		notes += fmt.Sprintf("\n-# ⚠️ 이 세션은 `%s`에서 쓰던 세션인데, 이 채널의 작업 폴더는 `%s`입니다. "+
			"채널 폴더에서 실행되고, 첫 요청 때 에이전트에게 폴더가 바뀐 걸 알려줍니다. 세션 폴더로 옮기려면 `!dir %s`",
			shortPath(cwd), shortPath(dir), shortPath(cwd))
	}
	return notes
}

// handleDir shows or sets the channel's working folder: every agent runs
// there, so the next one finds the files the last one changed.
func (h *Handler) handleDir(s *discordgo.Session, channelID, arg string) {
	sess := h.router.GetSessions().GetOrCreate(channelID)
	if arg == "" {
		s.ChannelMessageSend(channelID, fmt.Sprintf("-# 작업 폴더: `%s`\n-# 바꾸기: `!dir <경로>`", shortPath(sess.GetDir())))
		return
	}
	dir := expandHome(arg)
	if !filepath.IsAbs(dir) {
		s.ChannelMessageSend(channelID, "-# ⚠️ 절대 경로나 `~/...` 로 지정해 주세요.")
		return
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		s.ChannelMessageSend(channelID, fmt.Sprintf("-# ⚠️ 폴더가 없습니다: `%s`", dir))
		return
	}
	home, _ := os.UserHomeDir()
	if filepath.Clean(dir) == filepath.Clean(home) {
		dir = ""
	}
	sess.SetDir(dir)
	s.ChannelMessageSend(channelID, fmt.Sprintf("-# 이 채널의 작업 폴더 → `%s` — 모든 에이전트가 여기서 실행됩니다", shortPath(dir)))
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

// shortPath shows a path with the home directory as ~ ("" is home).
func shortPath(p string) string {
	home, _ := os.UserHomeDir()
	switch {
	case p == "" || p == home:
		return "~"
	case strings.HasPrefix(p, home+"/"):
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

func relativeTime(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "방금"
	case d < time.Hour:
		return fmt.Sprintf("%d분 전", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d시간 전", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%d일 전", int(d.Hours()/24))
	}
	return t.Local().Format("01/02")
}
