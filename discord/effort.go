package discord

import (
	"log/slog"
	"slices"
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/i18n"
	"github.com/tackish/pigeon-claw/provider"
)

// effortButtonPrefix marks a step of the thinking-level toggle; the agent and
// the level follow: "effort:codex-cli:high".
const effortButtonPrefix = "effort:"

// effortOnlyPrefix marks the same toggle under a message other than the
// picker - a handoff or a switch - where a press redraws the toggle alone.
const effortOnlyPrefix = "effortonly:"

// effortHints say what a level is for. The CLIs name the levels alike.
var effortHints = map[string]string{
	"minimal": "Barely thinks — simple lookups",
	"low":     "Quick — light thinking",
	"medium":  "Balanced — everyday work",
	"high":    "Thinks deeper — complex work",
	"xhigh":   "Thinks much deeper — slower, uses more",
	"max":     "As deep as it goes — the hardest problems",
	"ultra":   "Deepest, and splits work among sub-agents by itself",
	// Codex's persistent mode: it keeps at one request, following up on
	// its own, until nothing useful is left — for hours, even a day.
	persistentEffort: "Not deeper: keeps at it on its own for hours, checking and fixing until nothing is left — uses a lot",
}

// persistentEffort is Codex's persistent mode. Codex lists it after its
// deepest level, but it is about how long the agent keeps going, not how
// hard it thinks: it is shown apart from the steps of depth.
const persistentEffort = "persistent"

// depthLevels leaves persistent mode out of levels.
func depthLevels(levels []string) (depth []string, persistent bool) {
	for _, l := range levels {
		if l == persistentEffort {
			persistent = true
		} else {
			depth = append(depth, l)
		}
	}
	return depth, persistent
}

// effortName renders how hard p's model thinks in channelID: the level
// picked, or "CLI default (level)". "" for a model without the setting.
func (h *Handler) effortName(channelID string, p provider.Provider) string {
	model := h.channelModel(channelID, p)
	if levels, known := provider.EffortsOf(p, model); !known || len(levels) == 0 {
		return ""
	}
	if set := h.router.GetSessions().GetOrCreate(channelID).EffortFor(p.Name()); set != "" {
		return set
	}
	return defaultEffortLabel(p, model)
}

func defaultEffortLabel(p provider.Provider, model string) string {
	if d := provider.EffortOf(p, "", model); d != "" {
		return modelDefaultLabel() + " (" + d + ")"
	}
	return modelDefaultLabel()
}

// setupName is the model and thinking level p runs in channelID.
func (h *Handler) setupName(channelID string, p provider.Provider) string {
	return setupText(h.modelName(channelID, p), h.effortName(channelID, p))
}

func setupText(model, effort string) string {
	text := "`" + model + "`"
	switch effort {
	case "":
	case persistentEffort:
		text += " · ⏳ " + i18n.T("persistent mode")
	default:
		text += " · 🧠 " + i18n.F("effort `%s`", effort)
	}
	return text
}

// effortButtons is a toggle with a step per level the channel's model has:
// the picked one is green, the default blue while nothing is picked. Pressing
// the green one again goes back to the default. Persistent mode comes last,
// marked ⏳ as not a step of depth. nil when the model has no levels.
func (h *Handler) effortButtons(channelID string, p provider.Provider, prefix string) []discordgo.MessageComponent {
	model := h.channelModel(channelID, p)
	levels, known := provider.EffortsOf(p, model)
	if !known || len(levels) == 0 {
		return nil
	}
	depth, persistent := depthLevels(levels)
	room := 2 * maxRowButtons
	if persistent {
		room--
	}
	if len(depth) > room {
		depth = depth[:room]
	}
	set := h.router.GetSessions().GetOrCreate(channelID).EffortFor(p.Name())
	byDefault := provider.EffortOf(p, "", model)
	button := func(l string) discordgo.Button {
		b := discordgo.Button{Label: l, Style: discordgo.SecondaryButton, CustomID: prefix + p.Name() + ":" + l}
		switch {
		case l == set:
			b.Style, b.Emoji = discordgo.SuccessButton, &discordgo.ComponentEmoji{Name: "🧠"}
		case set == "" && l == byDefault:
			b.Style, b.Emoji = discordgo.PrimaryButton, &discordgo.ComponentEmoji{Name: "🧠"}
			b.Label = i18n.F("%s (default)", l)
		}
		if l == persistentEffort {
			b.Emoji = &discordgo.ComponentEmoji{Name: "⏳"}
		}
		return b
	}
	perRow := len(depth)
	if persistent {
		perRow++
	}
	if perRow > maxRowButtons {
		perRow = (perRow + 1) / 2 // two even rows
	}
	var rows [][]discordgo.MessageComponent
	for chunk := range slices.Chunk(depth, perRow) {
		var buttons []discordgo.MessageComponent
		for _, l := range chunk {
			buttons = append(buttons, button(l))
		}
		rows = append(rows, buttons)
	}
	if persistent {
		if len(rows) == 0 || len(rows[len(rows)-1]) == maxRowButtons {
			rows = append(rows, nil)
		}
		rows[len(rows)-1] = append(rows[len(rows)-1], button(persistentEffort))
	}
	out := make([]discordgo.MessageComponent, len(rows))
	for i, r := range rows {
		out[i] = discordgo.ActionsRow{Components: r}
	}
	return out
}

// effortOnly is agent's toggle for a message that says the channel moved to
// it, so the level is picked along with the model there, too.
func (h *Handler) effortOnly(channelID, agent string) []discordgo.MessageComponent {
	if p := h.providerNamed(agent); p != nil {
		return h.effortButtons(channelID, p, effortOnlyPrefix)
	}
	return nil
}

// maxRowButtons is Discord's limit on buttons in one row.
const maxRowButtons = 5

// effortGauge draws where level stands among the model's levels of depth:
// "▰▰▰▱▱". "" for persistent mode, which is not one.
func effortGauge(levels []string, level string) string {
	levels, _ = depthLevels(levels)
	i := slices.Index(levels, level)
	if i < 0 {
		return ""
	}
	return strings.Repeat("▰", i+1) + strings.Repeat("▱", len(levels)-i-1)
}

// effortLine describes the level in use: its gauge, name and what it is for.
func (h *Handler) effortLine(channelID string, p provider.Provider) string {
	model := h.channelModel(channelID, p)
	levels, known := provider.EffortsOf(p, model)
	if !known || len(levels) == 0 {
		return ""
	}
	set := h.router.GetSessions().GetOrCreate(channelID).EffortFor(p.Name())
	level := provider.EffortOf(p, set, model)
	line := "🧠 " + i18n.F("effort `%s`", h.effortName(channelID, p))
	if level == persistentEffort {
		line = "⏳ " + i18n.T("persistent mode")
	}
	if g := effortGauge(levels, level); g != "" {
		line += " " + g
	}
	if hint := effortHints[level]; hint != "" {
		line += " · " + i18n.T(hint)
	}
	return line
}

// fitEffort drops agent's thinking level when the channel's model doesn't
// have it, and returns the level dropped.
func (h *Handler) fitEffort(channelID, agent string) string {
	sess := h.router.GetSessions().GetOrCreate(channelID)
	set := sess.EffortFor(agent)
	p := h.providerNamed(agent)
	if set == "" || p == nil {
		return ""
	}
	levels, known := provider.EffortsOf(p, h.channelModel(channelID, p))
	if !known || slices.Contains(levels, set) {
		return ""
	}
	sess.SetEffort(agent, "")
	return set
}

func (h *Handler) providerNamed(name string) provider.Provider {
	for _, p := range h.router.GetProviders() {
		if p.Name() == name {
			return p
		}
	}
	return nil
}

// handleEffortButton applies a press on the thinking-level toggle and
// redraws it. Returns false when the interaction is not one.
func (h *Handler) handleEffortButton(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	id := i.MessageComponentData().CustomID
	rest, inPicker := strings.CutPrefix(id, effortButtonPrefix)
	if !inPicker {
		var ok bool
		if rest, ok = strings.CutPrefix(id, effortOnlyPrefix); !ok {
			return false
		}
	}
	agent, level, _ := strings.Cut(rest, ":")
	if agent != h.router.AgentFor(i.ChannelID) {
		h.respondToComponent(s, i, i18n.T("That menu is out of date. Open `!model` again."))
		return true
	}
	h.ackRedraw(s, i)
	if problem := h.toggleEffort(i.ChannelID, agent, level); problem != "" {
		s.ChannelMessageSend(i.ChannelID, "-# ⚠️ "+problem)
	}
	if inPicker {
		h.redrawPicker(s, i)
		return true
	}
	rows := h.effortOnly(i.ChannelID, agent)
	if _, err := s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Components: &rows}); err != nil {
		slog.Warn("failed to redraw the effort toggle", "error", err)
	}
	return true
}

// toggleEffort sets how hard agent's model thinks in channelID, or goes back
// to the default when level is the one picked already. Like a model, it
// applies from the next request. Returns what went wrong, if anything.
func (h *Handler) toggleEffort(channelID, agent, level string) string {
	p := h.providerNamed(agent)
	if p == nil {
		return i18n.F("Agent '%s' not found.", agent)
	}
	if levels, _ := provider.EffortsOf(p, h.channelModel(channelID, p)); !slices.Contains(levels, level) {
		return i18n.F("`%s` has no effort `%s`.", h.modelName(channelID, p), level)
	}
	sess := h.router.GetSessions().GetOrCreate(channelID)
	if sess.EffortFor(agent) == level {
		level = ""
	}
	sess.SetEffort(agent, level)
	slog.Info("channel effort changed", "channel", channelID, "provider", agent, "effort", level)
	return ""
}

// afterRun says that the request running now still runs on what it started
// with, "" when there is none or nothing differs.
func (h *Handler) afterRun(channelID string) string {
	if name := h.otherRun(channelID); name != "" {
		return i18n.F(" · the request running now finishes on %s; this applies from the next one (`!cancel` stops it)", name)
	}
	return ""
}

// otherRun names what the request in progress runs on when that is not the
// channel's current setup; "" otherwise.
func (h *Handler) otherRun(channelID string) string {
	run, ok := h.router.Running(channelID)
	if !ok {
		return ""
	}
	agent := h.router.AgentFor(channelID)
	p := h.providerNamed(agent)
	if p == nil {
		return ""
	}
	model := h.channelModel(channelID, p)
	picked := h.router.GetSessions().GetOrCreate(channelID).EffortFor(agent)
	// A run that started before its default level was known has none noted.
	sameEffort := run.Effort == provider.EffortOf(p, picked, model) || (run.Effort == "" && picked == "")
	if run.Agent == agent && run.Model == model && sameEffort {
		return ""
	}
	return "**" + agentLabel(run.Agent) + "** · " + setupText(modelLabel(h.providerNamed(run.Agent), run.Model), run.Effort)
}
