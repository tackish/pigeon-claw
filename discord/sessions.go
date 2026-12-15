package discord

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/provider"
)

// sessionSelectPrefix marks the session menu under the model menus; the
// agent whose sessions it lists follows.
const sessionSelectPrefix = "session:"

// A new session starts in a folder chosen in the folder picker
// (browseValue), which opens on the folder the channel works in.

// internalSession marks a queued pick from the session menu, "<agent>
// <value>"; never typed by a user.
const internalSession = "\x00session "

// offeredSession is one entry of a session menu.
type offeredSession struct {
	agent string
	info  provider.SessionInfo
}

// agentSessions lists agent's saved sessions, newest first.
func (h *Handler) agentSessions(agent string, limit int) []provider.SessionInfo {
	for _, p := range h.router.GetProviders() {
		lister, ok := p.(provider.SessionLister)
		if !ok || p.Name() != agent {
			continue
		}
		infos, err := lister.ListSessions(limit)
		if err != nil {
			slog.Warn("listing sessions failed", "agent", agent, "error", err)
		}
		return infos
	}
	return nil
}

// savedSessionOptions are menu entries for up to room of agent's saved
// sessions: the one this channel uses, then those that worked in dir, then
// the rest, each newest first.
func (h *Handler) savedSessionOptions(channelID, agent, dir string, room int) []discordgo.SelectMenuOption {
	store := h.router.GetSessions()
	current, _ := store.GetOrCreate(channelID).NativeSession(agent)
	rank := func(info provider.SessionInfo) int {
		switch {
		case current.ID != "" && info.ID == current.ID:
			return 0
		case dir != "" && filepath.Clean(info.Cwd) == filepath.Clean(dir):
			return 1
		}
		return 2
	}
	// Discord refuses a whole message over one repeated value.
	seen := map[string]bool{}
	infos := slices.DeleteFunc(slices.Clone(h.agentSessions(agent, 60)), func(info provider.SessionInfo) bool {
		dup := seen[info.ID]
		seen[info.ID] = true
		return dup
	})
	sort.SliceStable(infos, func(i, j int) bool { return rank(infos[i]) < rank(infos[j]) })
	if len(infos) > room {
		infos = infos[:room]
	}

	var options []discordgo.SelectMenuOption
	for _, info := range infos {
		h.offered.Store(agent+"|"+info.ID, offeredSession{agent: agent, info: info})
		desc := relativeTime(info.Updated) + " · " + shortPath(info.Cwd)
		switch r := rank(info); {
		case r == 0:
			desc = "지금 세션 · " + desc
		case len(store.ChannelsUsing(agent, info.ID)) > 0:
			desc = "다른 채널에서 사용 중 · " + desc
		case r == 1:
			desc = "같은 폴더 · " + desc
		}
		options = append(options, discordgo.SelectMenuOption{
			Label:       truncate(orDefault(info.Title, info.ID), 100),
			Value:       info.ID,
			Description: truncate(desc, 100),
		})
	}
	return options
}

// sessionMenu is the menu of agent's sessions for the channel: new ones
// first, then the saved ones.
func (h *Handler) sessionMenu(channelID, agent string) discordgo.SelectMenu {
	here := h.router.SessionDir(channelID, agent)
	options := []discordgo.SelectMenuOption{{
		Label:       "새 세션으로 시작…",
		Value:       browseValue,
		Description: truncate("폴더 고르기 · 지금 "+shortPath(here), 100),
	}}
	placeholder := agentLabel(agent) + " 세션 — 새 세션으로 시작합니다"
	current, has := h.router.GetSessions().GetOrCreate(channelID).NativeSession(agent)
	if has {
		placeholder = agentLabel(agent) + " 세션 — 지금 `" + truncate(current.ID, 9) + "`"
	}
	for _, o := range h.savedSessionOptions(channelID, agent, here, maxMenuOptions-len(options)) {
		o.Default = has && o.Value == current.ID
		options = append(options, o)
	}
	return discordgo.SelectMenu{CustomID: sessionSelectPrefix + agent, Placeholder: placeholder, Options: options}
}

// handleSessionSelect applies a pick from the session menu. It goes through
// the channel's queue: a request still running would otherwise save its
// own session back over the one picked.
func (h *Handler) handleSessionSelect(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	data := i.MessageComponentData()
	agent, ok := strings.CutPrefix(data.CustomID, sessionSelectPrefix)
	if !ok {
		return false
	}
	if len(data.Values) == 0 || !h.isAgentName(agent) {
		h.respondToComponent(s, i, "지난 메뉴입니다. `!model`을 다시 여세요.")
		return true
	}
	if data.Values[0] == browseValue {
		h.openFolderPicker(s, i, agent)
		return true
	}
	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredMessageUpdate,
	}); err != nil {
		slog.Warn("interaction ack failed", "error", err)
	}
	h.queueSessionPick(s, i.ChannelID, agent, data.Values[0])
	h.redrawPicker(s, i)
	return true
}

// queueSessionPick puts a session pick in the channel's queue.
func (h *Handler) queueSessionPick(s *discordgo.Session, channelID, agent, value string) {
	if _, busy := h.activeRequests.Load(channelID); busy {
		s.ChannelMessageSend(channelID, "-# 지금 요청이 끝나면 세션을 바꿉니다.")
	}
	h.dispatch(s, &discordgo.MessageCreate{Message: &discordgo.Message{
		ChannelID: channelID,
		Content:   internalSession + agent + " " + value,
		Author:    &discordgo.User{},
	}}, false)
}

// runSessionPick applies a queued pick. Runs in the channel's queue slot.
func (h *Handler) runSessionPick(s *discordgo.Session, m *discordgo.MessageCreate) {
	agent, value, ok := strings.Cut(strings.TrimPrefix(m.Content, internalSession), " ")
	if !ok {
		return
	}
	s.ChannelMessageSend(m.ChannelID, "-# "+h.applySession(m.ChannelID, agent, value))
}

// applySession puts the channel on agent with the session picked, and
// returns what to tell the user.
func (h *Handler) applySession(channelID, agent, value string) string {
	if folder, picked := strings.CutPrefix(value, newInDirPrefix); value == newSessionValue || picked {
		dir, name := h.router.SessionDir(channelID, agent), ""
		if picked {
			dir, name, _ = strings.Cut(folder, nameSep)
		}
		if err := h.router.NewNamedSession(channelID, agent, dir, name); err != nil {
			return "⚠️ 새 세션을 만들지 못했습니다: " + err.Error()
		}
		named := ""
		if name != "" {
			named = " **" + name + "**"
		}
		return fmt.Sprintf("🆕 이 채널 → 새 **%s** 세션%s · 📁 `%s`. 다음 메시지부터 새 대화입니다.", agentLabel(agent), named, shortPath(dir))
	}

	var info provider.SessionInfo
	if v, ok := h.offered.Load(agent + "|" + value); ok {
		info = v.(offeredSession).info
	} else {
		// The menu outlived a restart: look the session up again.
		for _, o := range h.agentSessions(agent, 200) {
			if o.ID == value {
				info = o
			}
		}
	}
	if info.ID == "" {
		return "세션을 찾을 수 없습니다. `!model`을 다시 여세요."
	}
	moved := h.attachSession(channelID, agent, info.ID, info.Cwd)
	h.router.GetSessions().GetOrCreate(channelID).SetAgentModel(agent, "", false)
	return fmt.Sprintf("이 채널 → **%s** 세션 `%s` 을 이어갑니다 · 📁 `%s`%s",
		agentLabel(agent), truncate(orDefault(info.Title, info.ID), 60), shortPath(info.Cwd), moved)
}

// attachSession puts an existing session in agent's slot for this channel.
// It runs in its own folder, as recorded in its file. A session belongs to
// one channel — two channels resuming it at once would run two agents on
// the same session file — so it is taken from any other channel. Returns
// a note naming those channels, or "".
func (h *Handler) attachSession(channelID, agent, id, cwd string) string {
	store := h.router.GetSessions()
	var moved []string
	for _, ch := range store.ChannelsUsing(agent, id) {
		if ch != channelID {
			store.GetOrCreate(ch).DropNativeSession(agent)
			moved = append(moved, "<#"+ch+">")
		}
	}
	store.GetOrCreate(channelID).AttachSession(agent, id, cwd)
	slog.Info("session attached", "channel", channelID, "agent", agent, "session_id", id, "cwd", cwd)
	if len(moved) == 0 {
		return ""
	}
	return " — " + strings.Join(moved, ", ") + " 에서는 연결을 해제했습니다"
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
