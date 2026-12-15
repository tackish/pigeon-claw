package discord

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/i18n"
	"github.com/tackish/pigeon-claw/provider"
)

// Switching and handing over are two different things:
//
//   - a switch (the !model menu, the switch button)
//     only changes the agent: it continues its own session in this channel,
//     or starts a new one, without the other agents' turns. From then on
//     that agent alone answers, even when it is out of usage;
//   - a handoff (!handoff) has the agent being left write a note — goal,
//     state, decisions, next steps — and gives it to the next agent with
//     the user's next message.
//
// A switch takes effect at once; which session the agent continues is picked
// in the same !model menu. A handoff to an agent with no session in the
// channel asks first, as the note goes to the session picked.

const (
	modeHandoff = "handoff"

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
	"claude":      "claude-cli",
	"codex":       "codex-cli",
	"antigravity": "antigravity-cli",
	"agy":         "antigravity-cli",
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
	dir := h.router.StartDir(channelID, agent)
	options := append([]discordgo.SelectMenuOption{{
		Label:       i18n.T("Start a new session"),
		Value:       newSessionValue,
		Description: truncate(i18n.F("Start fresh in the current folder (%s)", shortPath(dir)), 100),
	}}, h.savedSessionOptions(channelID, agent, dir, maxMenuOptions-1)...)

	content := i18n.F("**%s** — this channel has no %s session yet. Continue an existing one, or start a new one?\n-# The handoff starts as soon as you pick.",
		agentLabel(agent), agentLabel(agent))
	return &discordgo.MessageSend{
		Content: content,
		Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.SelectMenu{
				CustomID:    strings.Join([]string{"target", mode, agent, spec}, ":"),
				Placeholder: i18n.F("Pick a %s session", agentLabel(agent)),
				Options:     options,
			},
		}}},
	}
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
		s.ChannelMessageSend(channelID, "-# "+i18n.T("Usage: `!handoff <model>` — e.g. `!handoff gpt-5.5`, `!handoff codex`. Without one, pick from a list."))
		return
	}
	agent, model, setModel := h.resolveModelTarget(channelID, arg)
	if agent == "" {
		s.ChannelMessageSend(channelID, "-# "+i18n.F("No agent runs a model `%s`. Pick from the list with `!handoff`.", arg))
		return
	}
	if agent == h.router.AgentFor(channelID) {
		// Same agent: the session carries over by itself, nothing to hand over.
		text, err := h.switchModel(channelID, agent, model, setModel)
		if err != nil {
			s.ChannelMessageSend(channelID, "-# "+err.Error())
			return
		}
		s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
			Content:    "-# " + text + i18n.T(" — same agent, so only the model changed, in the same session"),
			Components: h.effortOnly(channelID, agent),
		})
		return
	}
	h.startHandoff(s, channelID, agent, modelSpec(model, setModel), nil)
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
		h.respondToComponent(s, i, i18n.F("Starting the handoff %s", h.handoffRoute(channelID, agent, model, setModel)))
	}
	h.queueHandoff(s, channelID, agent, spec)
}

// resolveModelTarget finds the agent behind !handoff's argument: an agent's
// name keeps its model; a model goes to the agent that lists it, or failing
// that the one its name points at. The channel's own agent is tried last,
// as a handoff goes elsewhere.
func (h *Handler) resolveModelTarget(channelID, arg string) (agent, model string, setModel bool) {
	var agents []provider.Provider
	current := h.router.AgentFor(channelID)
	for _, p := range h.router.GetProviders() {
		if p.Name() == resolveAgent(strings.ToLower(arg)) {
			return p.Name(), "", false
		}
		agents = append(agents, p)
	}
	sort.SliceStable(agents, func(i, j int) bool {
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
		return "antigravity-cli"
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
	build := func() *discordgo.MessageSend { return h.handoffPicker(channelID) }
	if err := h.sendMenu(s, channelID, build); err != nil {
		slog.Warn("failed to send handoff picker", "error", err)
	}
}

func (h *Handler) handoffPicker(channelID string) *discordgo.MessageSend {
	current := h.router.AgentFor(channelID)
	var rows []discordgo.MessageComponent
	for _, p := range h.router.GetProviders() {
		if p.Name() == current || len(rows) >= 5 {
			continue
		}
		model := h.channelModel(channelID, p)
		choices, _ := choicesFor(p)
		options := []discordgo.SelectMenuOption{{
			Label:       truncate(modelLabel(p, model), 100),
			Value:       "-",
			Description: i18n.F("The model this channel uses on %s", agentLabel(p.Name())),
		}}
		for _, c := range choices {
			if len(options) >= maxMenuOptions {
				break
			}
			if c.ID == model {
				continue
			}
			options = append(options, discordgo.SelectMenuOption{
				Label: c.Name, Value: c.ID, Description: truncate(i18n.T(c.Desc), 100),
			})
		}
		rows = append(rows, discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.SelectMenu{
				CustomID:    handoffSelectPrefix + p.Name(),
				Placeholder: i18n.F("Hand over to %s…", agentLabel(p.Name())),
				Options:     options,
			},
		}})
	}
	if len(rows) == 0 {
		return &discordgo.MessageSend{Content: "-# " + i18n.T("There is no other agent to hand over to.")}
	}
	content := i18n.F("**Handoff** — now **%s** · `%s`\n"+
		"-# Pick the model to hand over to: the current agent writes a handoff note, then the channel switches. The note goes with your next message.",
		agentLabel(current), h.agentModelName(channelID, current, "", false))
	return &discordgo.MessageSend{Content: content, Components: rows}
}

// handleHandoffSelect applies a pick from the !handoff menu.
func (h *Handler) handleHandoffSelect(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	data := i.MessageComponentData()
	if !strings.HasPrefix(data.CustomID, handoffSelectPrefix) {
		return false
	}
	if len(data.Values) == 0 {
		h.respondToComponent(s, i, i18n.T("No model picked."))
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
			if h.router.AgentFor(channelID) == agent {
				return i18n.F("Already using %s.", agentLabel(agent))
			}
			return ""
		}
	}
	return i18n.F("Agent '%s' not found.", agent)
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
	h.activeRequests.Store(channelID, i18n.T("writing a handoff note"))
	defer h.activeRequests.Delete(channelID)
	stopTyping := h.startTyping(ctx, s, channelID)
	defer stopTyping()

	route := h.handoffRoute(channelID, agent, model, setModel)
	status, _ := s.ChannelMessageSend(channelID, "-# "+i18n.F("📝 Writing the handoff note... %s", route))
	if status != nil {
		defer s.ChannelMessageDelete(channelID, status.ID)
	}

	res, err := h.router.WriteHandoff(ctx, channelID, agent, nil)
	if err != nil {
		if ctx.Err() != nil {
			s.ChannelMessageSend(channelID, "-# "+i18n.T("🛑 Handoff cancelled. The channel did not switch."))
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
	h.fitEffort(channelID, agent)
	sess.MarkSwitched(agent)
	if res.Note != "" {
		sess.SetHandoff(agent, res.Note)
	}
	slog.Info("handoff", "channel", channelID, "from", res.From, "to", agent,
		"fell_back", res.FellBack, "note_chars", len(res.Note))

	var text string
	switch {
	case res.Note == "":
		text = "-# " + i18n.F("%s — nothing to hand over, so it just switched.", route)
	case res.FellBack:
		text = "-# " + i18n.F("📝 %s — ⚠️ %s could not write a note (%s), so the conversation log goes over instead, with your next message.",
			route, agentLabel(res.From), truncate(fmt.Sprint(res.Reason), 120))
	default:
		text = "-# " + i18n.F("📝 %s — the handoff note goes with your next message.", route)
	}
	send := &discordgo.MessageSend{Content: text, Components: h.effortOnly(channelID, agent)}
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
// carries on with the handoff that asked.
func (h *Handler) handleTargetSelect(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	data := i.MessageComponentData()
	if !strings.HasPrefix(data.CustomID, targetSelectPrefix) {
		return false
	}
	parts := strings.SplitN(data.CustomID, ":", 4)
	if len(parts) != 4 || len(data.Values) == 0 {
		h.respondToComponent(s, i, i18n.T("Invalid choice."))
		return true
	}
	mode, agent, spec := parts[1], parts[2], parts[3]
	if mode != modeHandoff {
		h.respondToComponent(s, i, i18n.T("That menu is out of date. Open `!model` again."))
		return true
	}
	channelID := i.ChannelID
	sess := h.router.GetSessions().GetOrCreate(channelID)

	picked := i18n.T("a new session")
	moved := ""
	if id := data.Values[0]; id != newSessionValue {
		var info provider.SessionInfo
		if v, ok := h.offered.Load(agent + "|" + id); ok {
			info = v.(offeredSession).info
		}
		moved = h.attachSession(channelID, agent, id, info.Cwd)
		picked = i18n.F("session `%s`", truncate(orDefault(info.Title, id), 60))
	} else {
		// Settles the slot, so the question isn't asked again.
		sess.MarkSwitched(agent)
	}

	model, setModel := parseModelSpec(spec)
	h.respondToComponent(s, i, i18n.F("Starting the handoff %s (%s)", h.handoffRoute(channelID, agent, model, setModel), picked)+moved)
	h.queueHandoff(s, channelID, agent, spec)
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
