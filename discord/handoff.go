package discord

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/provider"
)

// Switching and handing over are two different things:
//
//   - a switch (!model, !claude, !codex, the picker, the switch button)
//     only changes the agent: it continues its own session in this channel,
//     or starts a new one, without the other agents' turns;
//   - a handoff (!handoff) has the agent being left write a note — goal,
//     state, decisions, next steps — and gives it to the next agent with
//     the user's next message.
//
// Either way, if the channel has no session for the agent yet, the user is
// asked first whether to continue one of its existing sessions or start
// a new one.

const (
	modeSwitch   = "switch"
	modeHandoff  = "handoff"
	modeFailover = "failover" // spec carries the failed message's ID

	// targetSelectPrefix: "target:<mode>:<agent>:<model spec>".
	targetSelectPrefix = "target:"
	// handoffButtonPrefix: "handoff:<agent>".
	handoffButtonPrefix = "handoff:"
	// handoffSelectPrefix: the !handoff menu, "handoffpick:<agent>".
	handoffSelectPrefix = "handoffpick:"
	// internalHandoff marks a queued handoff run; never typed by a user.
	internalHandoff = "\x00handoff "

	newSessionValue = "__new__"
)

// agentAliases lets commands name an agent briefly.
var agentAliases = map[string]string{
	"claude": "claude-cli",
	"codex":  "codex-cli",
	"gemini": "gemini-cli",
}

func resolveAgent(name string) string {
	if a, ok := agentAliases[name]; ok {
		return a
	}
	return name
}

// Model spec in custom IDs: "-" keeps the agent's model, "default" clears
// it, anything else sets it.
func modelSpec(model string, setModel bool) string {
	switch {
	case !setModel:
		return "-"
	case model == "":
		return "default"
	}
	return model
}

func parseModelSpec(spec string) (string, bool) {
	switch spec {
	case "-", "":
		return "", false
	case "default":
		return "", true
	}
	return spec, true
}

// needsSessionChoice reports whether the channel has never used agent —
// then the user picks an existing session or a new one first.
func (h *Handler) needsSessionChoice(channelID, agent string) bool {
	var target provider.Provider
	for _, p := range h.router.GetProviders() {
		if p.Name() == agent {
			target = p
		}
	}
	if target == nil {
		return false
	}
	if _, ok := target.(provider.SessionLister); !ok {
		return false // nothing to choose from
	}
	return !h.router.GetSessions().GetOrCreate(channelID).HasSlot(agent)
}

// sessionChoice builds the "existing or new session?" question for agent.
// Sessions from the folder the channel works in now come first.
func (h *Handler) sessionChoice(channelID, mode, agent, spec string) *discordgo.MessageSend {
	dir := h.router.GetSessions().GetOrCreate(channelID).GetLastDir()
	var sessions []offeredSession
	for _, o := range h.listAgentSessions(60) {
		if o.agent == agent {
			sessions = append(sessions, o)
		}
	}
	sameDir := func(o offeredSession) bool {
		return dir != "" && filepath.Clean(o.info.Cwd) == filepath.Clean(dir)
	}
	sort.SliceStable(sessions, func(i, j int) bool { return sameDir(sessions[i]) && !sameDir(sessions[j]) })

	options := []discordgo.SelectMenuOption{{
		Label:       "새 세션으로 시작",
		Value:       newSessionValue,
		Description: "지금 작업하던 폴더(" + shortPath(dir) + ")에서 새로 시작",
	}}
	for _, o := range sessions {
		if len(options) >= maxMenuOptions {
			break
		}
		h.offered.Store(o.agent+"|"+o.info.ID, o)
		desc := relativeTime(o.info.Updated) + " · " + shortPath(o.info.Cwd)
		if sameDir(o) {
			desc = "같은 폴더 · " + desc
		}
		options = append(options, discordgo.SelectMenuOption{
			Label:       truncate(o.info.Title, 100),
			Value:       o.info.ID,
			Description: truncate(desc, 100),
		})
	}

	var content string
	switch mode {
	case modeFailover:
		reason := ""
		if d := h.router.GetDebug(channelID); d != nil && d.LastError != "" {
			reason = " (" + truncate(d.LastError, 150) + ")"
		}
		content = fmt.Sprintf("⚠️ **%s** 실패%s.\n%s로 넘기려는데 이 채널에 %s 세션이 정해지지 않았습니다. 고르면 이 메시지를 %s로 다시 실행합니다.\n"+
			"-# 미리 정해두려면 `!session %s`",
			agentLabel(h.router.AgentFor(channelID)), reason, agentLabel(agent), agentLabel(agent), agentLabel(agent), strings.TrimSuffix(agent, "-cli"))
	case modeHandoff:
		content = fmt.Sprintf("**%s** — 이 채널에 %s 세션이 아직 없습니다. 기존 세션을 이어갈까요, 새로 시작할까요?\n-# 고르면 바로 인계합니다.",
			agentLabel(agent), agentLabel(agent))
	default:
		content = fmt.Sprintf("**%s** — 이 채널에 %s 세션이 아직 없습니다. 기존 세션을 이어갈까요, 새로 시작할까요?\n-# 고르면 바로 전환합니다.",
			agentLabel(agent), agentLabel(agent))
	}
	return &discordgo.MessageSend{
		Content: content,
		Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.SelectMenu{
				CustomID:    strings.Join([]string{"target", mode, agent, spec}, ":"),
				Placeholder: agentLabel(agent) + " 세션 선택",
				Options:     options,
			},
		}}},
	}
}

// requestSwitch is a plain switch from a text command.
func (h *Handler) requestSwitch(s *discordgo.Session, channelID, agent, model string, setModel bool) {
	if h.needsSessionChoice(channelID, agent) {
		s.ChannelMessageSendComplex(channelID, h.sessionChoice(channelID, modeSwitch, agent, modelSpec(model, setModel)))
		return
	}
	text, err := h.switchModel(channelID, agent, model, setModel)
	if err != nil {
		s.ChannelMessageSend(channelID, "-# "+err.Error())
		return
	}
	s.ChannelMessageSend(channelID, "-# "+text)
}

// requestHandoff starts !handoff. The only argument is where to go — a
// model ("gpt-5.5", "claude-sonnet-5-5") or an agent ("codex", keeping the
// model it has in this channel); the agent and model in use now are known.
// Without one it offers a menu of the other agents' models.
func (h *Handler) requestHandoff(s *discordgo.Session, channelID, arg string) {
	if arg == "" {
		h.sendHandoffPicker(s, channelID)
		return
	}
	if strings.ContainsAny(arg, " \t") {
		s.ChannelMessageSend(channelID, "-# 사용법: `!handoff <넘길 모델>` — 예: `!handoff gpt-5.5`, `!handoff codex`. 인자 없이 쓰면 목록에서 고릅니다.")
		return
	}
	agent, model, setModel := h.resolveModelTarget(channelID, arg, false)
	if agent == "" {
		s.ChannelMessageSend(channelID, fmt.Sprintf("-# `%s` 모델을 쓰는 에이전트를 찾지 못했습니다. `!handoff`로 목록에서 고르세요.", arg))
		return
	}
	if agent == h.router.AgentFor(channelID) {
		// Same agent: the session carries over by itself, nothing to hand over.
		text, err := h.switchModel(channelID, agent, model, setModel)
		if err != nil {
			s.ChannelMessageSend(channelID, "-# "+err.Error())
			return
		}
		s.ChannelMessageSend(channelID, "-# "+text+" — 같은 에이전트라 인계 없이 같은 세션에서 모델만 바꿨습니다")
		return
	}
	h.startHandoff(s, channelID, agent, modelSpec(model, setModel), nil)
}

// requestAgentShortcut handles "!codex" and "!codex <model>".
func (h *Handler) requestAgentShortcut(s *discordgo.Session, channelID, content string) {
	fields := strings.Fields(content)
	agent := agentShortcuts[fields[0]]
	switch len(fields) {
	case 1:
		h.requestSwitch(s, channelID, agent, "", false)
	case 2:
		model, setModel := parseModelSpec(fields[1])
		h.requestSwitch(s, channelID, agent, model, setModel)
	default:
		s.ChannelMessageSend(channelID, fmt.Sprintf("-# 사용법: `%s [모델]` — 예: `%s`, `%s default`(CLI 기본값). 요청은 `!`로 시작하지 않게 보내주세요.",
			fields[0], fields[0], fields[0]))
	}
}

// requestModelCommand handles "!model <model>", "!model <agent> [model]".
func (h *Handler) requestModelCommand(s *discordgo.Session, channelID string, args []string) {
	switch len(args) {
	case 1:
		agent, model, setModel := h.resolveModelTarget(channelID, args[0], true)
		if agent == "" {
			s.ChannelMessageSend(channelID, fmt.Sprintf("-# `%s`를 쓰는 에이전트를 찾지 못했습니다. `!model`로 목록에서 고르세요.", args[0]))
			return
		}
		h.requestSwitch(s, channelID, agent, model, setModel)
	case 2:
		model, setModel := parseModelSpec(args[1])
		h.requestSwitch(s, channelID, resolveAgent(args[0]), model, setModel)
	default:
		s.ChannelMessageSend(channelID, h.msgs.ModelUsage)
	}
}

// startHandoff asks for the target's session if the channel has none, then
// queues the handoff. With i set it answers that interaction.
func (h *Handler) startHandoff(s *discordgo.Session, channelID, agent, spec string, i *discordgo.InteractionCreate) {
	reply := func(text string) {
		if i != nil {
			h.respondToComponent(s, i, text)
		} else {
			s.ChannelMessageSend(channelID, "-# "+text)
		}
	}
	if msg := h.checkHandoffTarget(channelID, agent); msg != "" {
		reply(msg)
		return
	}
	if h.needsSessionChoice(channelID, agent) {
		choice := h.sessionChoice(channelID, modeHandoff, agent, spec)
		if i != nil {
			h.respondWith(s, i, choice)
		} else {
			s.ChannelMessageSendComplex(channelID, choice)
		}
		return
	}
	if i != nil {
		model, setModel := parseModelSpec(spec)
		h.respondToComponent(s, i, h.handoffRoute(channelID, agent, model, setModel)+" 인계를 시작합니다")
	}
	h.queueHandoff(s, channelID, agent, spec)
}

// resolveModelTarget finds the provider behind a model argument: an agent
// or provider name keeps its model; a model goes to the agent that lists
// it, or failing that the one its name points at. preferCurrent tries the
// channel's agent first (a model switch stays in its session), otherwise
// last (a handoff goes elsewhere).
func (h *Handler) resolveModelTarget(channelID, arg string, preferCurrent bool) (agent, model string, setModel bool) {
	var agents []provider.Provider
	current := h.router.AgentFor(channelID)
	for _, p := range h.router.GetProviders() {
		if p.Name() == resolveAgent(strings.ToLower(arg)) {
			return p.Name(), "", false // API providers too, for !model
		}
		if isAgent(p) {
			agents = append(agents, p)
		}
	}
	sort.SliceStable(agents, func(i, j int) bool {
		if preferCurrent {
			return agents[i].Name() == current && agents[j].Name() != current
		}
		return agents[j].Name() == current && agents[i].Name() != current
	})

	if arg == "default" {
		return "", "", false
	}
	for _, p := range agents {
		choices, _ := choicesFor(p)
		for _, c := range choices {
			if c.ID == arg {
				return p.Name(), arg, true
			}
		}
	}
	if guess := agentForModelName(arg); guess != "" {
		for _, p := range agents {
			if p.Name() == guess {
				return guess, arg, true
			}
		}
	}
	return "", "", false
}

// agentForModelName guesses an agent from a model name no agent listed.
func agentForModelName(model string) string {
	m := strings.ToLower(model)
	switch {
	case strings.HasPrefix(m, "claude-"), strings.HasPrefix(m, "opus"), strings.HasPrefix(m, "sonnet"),
		strings.HasPrefix(m, "haiku"), strings.HasPrefix(m, "fable"):
		return "claude-cli"
	case strings.HasPrefix(m, "gpt-"), strings.HasPrefix(m, "codex"), strings.HasPrefix(m, "o3"), strings.HasPrefix(m, "o4"):
		return "codex-cli"
	case strings.HasPrefix(m, "gemini-"):
		return "gemini-cli"
	}
	return ""
}

// handoffRoute renders "Claude Code · `opus` → Codex · `gpt-5.5`" for a
// handoff of channelID to agent (with model if setModel).
func (h *Handler) handoffRoute(channelID, agent, model string, setModel bool) string {
	from := h.router.AgentFor(channelID)
	return fmt.Sprintf("**%s** · `%s` → **%s** · `%s`",
		agentLabel(from), h.agentModelName(channelID, from, "", false), agentLabel(agent), h.agentModelName(channelID, agent, model, setModel))
}

// sendHandoffPicker offers every other agent's models to hand over to.
func (h *Handler) sendHandoffPicker(s *discordgo.Session, channelID string) {
	current := h.router.AgentFor(channelID)
	var rows []discordgo.MessageComponent
	for _, p := range h.router.GetProviders() {
		if !isAgent(p) || p.Name() == current || len(rows) >= 5 {
			continue
		}
		model := h.channelModel(channelID, p)
		choices, _ := choicesFor(p)
		options := []discordgo.SelectMenuOption{{
			Label:       truncate(modelLabel(p, model), 100),
			Value:       "-",
			Description: "이 채널에서 " + agentLabel(p.Name()) + "에 쓰던 모델 그대로",
		}}
		for _, c := range choices {
			if len(options) >= maxMenuOptions {
				break
			}
			if c.ID == model {
				continue
			}
			options = append(options, discordgo.SelectMenuOption{
				Label: c.Name, Value: c.ID, Description: truncate(c.Desc, 100),
			})
		}
		rows = append(rows, discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.SelectMenu{
				CustomID:    handoffSelectPrefix + p.Name(),
				Placeholder: agentLabel(p.Name()) + "로 인계…",
				Options:     options,
			},
		}})
	}
	if len(rows) == 0 {
		s.ChannelMessageSend(channelID, "-# 인계할 다른 에이전트가 없습니다.")
		return
	}
	content := fmt.Sprintf("**인계** — 지금 **%s** · `%s`\n"+
		"-# 넘길 모델을 고르면 지금 에이전트가 인계 노트를 쓰고 전환합니다. 노트는 다음 메시지와 함께 전달됩니다.",
		agentLabel(current), h.agentModelName(channelID, current, "", false))
	if _, err := s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{Content: content, Components: rows}); err != nil {
		slog.Warn("failed to send handoff picker", "error", err)
	}
}

// handleHandoffSelect applies a pick from the !handoff menu.
func (h *Handler) handleHandoffSelect(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	data := i.MessageComponentData()
	if !strings.HasPrefix(data.CustomID, handoffSelectPrefix) {
		return false
	}
	if len(data.Values) == 0 {
		h.respondToComponent(s, i, "선택된 모델이 없습니다.")
		return true
	}
	agent := strings.TrimPrefix(data.CustomID, handoffSelectPrefix)
	spec := data.Values[0] // "-" keeps the agent's model, otherwise a model
	h.startHandoff(s, i.ChannelID, agent, spec, i)
	return true
}

// checkHandoffTarget returns why agent cannot be handed over to, or "".
func (h *Handler) checkHandoffTarget(channelID, agent string) string {
	for _, p := range h.router.GetProviders() {
		if p.Name() == agent {
			if !isAgent(p) {
				return fmt.Sprintf("%s는 세션이 없는 API provider라 인계할 수 없습니다. `!model`로 전환하세요.", agent)
			}
			if h.router.AgentFor(channelID) == agent {
				return fmt.Sprintf("이미 %s를 쓰고 있습니다.", agentLabel(agent))
			}
			return ""
		}
	}
	return fmt.Sprintf(h.msgs.ProviderNotFound, agent)
}

// queueHandoff runs the handoff through the channel queue, so it never
// overlaps a request on the same session.
func (h *Handler) queueHandoff(s *discordgo.Session, channelID, agent, spec string) {
	h.dispatch(s, &discordgo.MessageCreate{Message: &discordgo.Message{
		ChannelID: channelID,
		Content:   internalHandoff + agent + " " + spec,
		Author:    &discordgo.User{},
	}}, false)
}

// runHandoff has the current agent write the note, then switches. Runs in
// the channel's queue slot.
func (h *Handler) runHandoff(s *discordgo.Session, m *discordgo.MessageCreate) {
	fields := strings.Fields(strings.TrimPrefix(m.Content, internalHandoff))
	if len(fields) != 2 {
		return
	}
	agent := fields[0]
	model, setModel := parseModelSpec(fields[1])
	channelID := m.ChannelID

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.cancelFuncs.Store(channelID, cancel)
	defer h.cancelFuncs.Delete(channelID)
	h.activeRequests.Store(channelID, "인계 노트 작성")
	defer h.activeRequests.Delete(channelID)
	stopTyping := h.startTyping(ctx, s, channelID)
	defer stopTyping()

	route := h.handoffRoute(channelID, agent, model, setModel)
	status, _ := s.ChannelMessageSend(channelID, "-# 📝 인계 노트 작성 중... "+route)
	if status != nil {
		defer s.ChannelMessageDelete(channelID, status.ID)
	}

	res, err := h.router.WriteHandoff(ctx, channelID, agent, nil)
	if err != nil {
		if ctx.Err() != nil {
			s.ChannelMessageSend(channelID, "-# 🛑 인계를 취소했습니다. 전환하지 않았습니다.")
			return
		}
		s.ChannelMessageSend(channelID, "-# ⚠️ "+err.Error())
		return
	}
	if len(res.Limits) > 0 {
		h.usage.record(res.From, res.Limits, false)
		h.updatePresence(s)
	}

	sess := h.router.GetSessions().GetOrCreate(channelID)
	sess.SetAgentModel(agent, model, setModel)
	sess.MarkSwitched(agent)
	if res.Note != "" {
		sess.SetHandoff(agent, res.Note)
	}
	slog.Info("handoff", "channel", channelID, "from", res.From, "to", agent,
		"fell_back", res.FellBack, "note_chars", len(res.Note))

	var text string
	switch {
	case res.Note == "":
		text = fmt.Sprintf("-# %s — 넘길 대화가 없어 그냥 전환했습니다.", route)
	case res.FellBack:
		text = fmt.Sprintf("-# 📝 %s — ⚠️ %s가 노트를 쓰지 못해(%s) 대화 기록으로 대신 인계합니다. 다음 메시지와 함께 전달됩니다.",
			route, agentLabel(res.From), truncate(fmt.Sprint(res.Reason), 120))
	default:
		text = fmt.Sprintf("-# 📝 %s — 인계 노트를 다음 메시지와 함께 전달합니다.", route)
	}
	send := &discordgo.MessageSend{Content: text}
	if res.Note != "" {
		send.Files = []*discordgo.File{{Name: "handoff.md", ContentType: "text/markdown", Reader: strings.NewReader(res.Note)}}
	}
	if _, err := s.ChannelMessageSendComplex(channelID, send); err != nil {
		slog.Warn("failed to post handoff note", "error", err)
	}
}

// agentModelName is agentModel for display, naming an unpinned agent's
// default; model overrides the channel's when setModel.
func (h *Handler) agentModelName(channelID, agent, model string, setModel bool) string {
	for _, p := range h.router.GetProviders() {
		if p.Name() == agent {
			if !setModel {
				model = h.channelModel(channelID, p)
			}
			return modelLabel(p, model)
		}
	}
	return displayModel(model)
}

// agentModel is the model agent runs for this channel.
func (h *Handler) agentModel(channelID, agent string) string {
	for _, p := range h.router.GetProviders() {
		if p.Name() == agent {
			return h.channelModel(channelID, p)
		}
	}
	return ""
}

// handleTargetSelect applies the "existing or new session?" answer, then
// carries on with the switch or handoff that asked.
func (h *Handler) handleTargetSelect(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	data := i.MessageComponentData()
	if !strings.HasPrefix(data.CustomID, targetSelectPrefix) {
		return false
	}
	parts := strings.SplitN(data.CustomID, ":", 4)
	if len(parts) != 4 || len(data.Values) == 0 {
		h.respondToComponent(s, i, "잘못된 선택입니다.")
		return true
	}
	mode, agent, spec := parts[1], parts[2], parts[3]
	channelID := i.ChannelID
	sess := h.router.GetSessions().GetOrCreate(channelID)

	picked := "새 세션"
	moved := ""
	if id := data.Values[0]; id != newSessionValue {
		var info provider.SessionInfo
		if v, ok := h.offered.Load(agent + "|" + id); ok {
			info = v.(offeredSession).info
		}
		moved = h.attachSession(channelID, agent, id, info.Cwd)
		picked = "세션 `" + truncate(orDefault(info.Title, id), 60) + "`"
	} else {
		// Settles the slot, so the question isn't asked again.
		sess.MarkSwitched(agent)
	}

	if mode == modeFailover {
		// Failover carries the conversation: the agent gets the whole
		// channel log with the retried message.
		sess.SetSynced(agent, 0)
		v, ok := h.failoverPending.LoadAndDelete(spec)
		if !ok {
			h.respondToComponent(s, i, agentLabel(agent)+" 칸을 "+picked+"로 정했습니다. 원래 메시지는 다시 보내주세요."+moved)
			return true
		}
		info := v.(*retryInfo)
		h.respondToComponent(s, i, agentLabel(agent)+" 칸을 "+picked+"로 정하고 메시지를 다시 실행합니다"+moved)
		h.dispatch(s, &discordgo.MessageCreate{Message: &discordgo.Message{
			ID:          spec,
			ChannelID:   channelID,
			Content:     info.content,
			Author:      &discordgo.User{ID: interactionUser(i)},
			Attachments: info.attachments,
		}}, false)
		return true
	}

	model, setModel := parseModelSpec(spec)
	if mode == modeHandoff {
		h.respondToComponent(s, i, fmt.Sprintf("%s 인계를 시작합니다 (%s)%s", h.handoffRoute(channelID, agent, model, setModel), picked, moved))
		h.queueHandoff(s, channelID, agent, spec)
		return true
	}
	text, err := h.switchModel(channelID, agent, model, setModel)
	if err != nil {
		h.respondToComponent(s, i, err.Error())
		return true
	}
	h.respondToComponent(s, i, text+" ("+picked+")"+moved)
	return true
}

func interactionUser(i *discordgo.InteractionCreate) string {
	if i.Member != nil && i.Member.User != nil {
		return i.Member.User.ID
	}
	if i.User != nil {
		return i.User.ID
	}
	return ""
}

// handleHandoffButton starts a handoff from the usage warning.
func (h *Handler) handleHandoffButton(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	id := i.MessageComponentData().CustomID
	if !strings.HasPrefix(id, handoffButtonPrefix) {
		return false
	}
	h.startHandoff(s, i.ChannelID, strings.TrimPrefix(id, handoffButtonPrefix), "-", i)
	return true
}

// respondWith answers a component interaction with a full message.
func (h *Handler) respondWith(s *discordgo.Session, i *discordgo.InteractionCreate, m *discordgo.MessageSend) {
	err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Content: m.Content, Components: m.Components},
	})
	if err != nil {
		slog.Warn("interaction response failed", "error", err)
	}
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
