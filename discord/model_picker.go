package discord

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/i18n"
	"github.com/tackish/pigeon-claw/provider"
)

// modelSelectPrefix marks a select-menu interaction as a model change.
// The provider name follows it: "model:claude-cli".
const modelSelectPrefix = "model:"

// agentButtonPrefix marks a button of the picker's agent row; the agent
// follows.
const agentButtonPrefix = "agent:"

// modelDefaultValue clears the model override. Discord rejects an empty
// option value, so the menu carries this sentinel instead.
const modelDefaultValue = "__default__"

// modelDefaultLabel names an unpinned model wherever one is displayed.
func modelDefaultLabel() string { return i18n.T("CLI default") }

// agentLabels are the names shown for providers in the picker and status.
var agentLabels = map[string]string{
	"claude-cli":      "Claude Code",
	"codex-cli":       "Codex",
	"antigravity-cli": "Antigravity",
}

func agentLabel(name string) string {
	if l, ok := agentLabels[name]; ok {
		return l
	}
	return name
}

// channelModel is the model p runs for channelID: the channel's pick,
// otherwise the agent's configured model ("" = unpinned).
func (h *Handler) channelModel(channelID string, p provider.Provider) string {
	if m := h.router.GetSessions().GetOrCreate(channelID).ModelFor(p.Name()); m != "" {
		return m
	}
	return p.Model()
}

// modelName renders the model p runs for channelID: the channel's pick,
// or for an unpinned agent "CLI 기본값 (model its config selects)".
func (h *Handler) modelName(channelID string, p provider.Provider) string {
	return modelLabel(p, h.channelModel(channelID, p))
}

func modelLabel(p provider.Provider, model string) string {
	if model == "" && p != nil {
		if d, ok := p.(provider.DefaultModeler); ok {
			if name := d.DefaultModel(); name != "" {
				return modelDefaultLabel() + " (" + name + ")"
			}
		}
	}
	return displayModel(model)
}

// displayModel renders a provider's configured model for the UI. Empty
// means nothing is pinned and the provider picks for itself.
func displayModel(model string) string {
	if model == "" {
		return modelDefaultLabel()
	}
	return model
}

// modelChoice is one entry in a provider's picker.
type modelChoice struct {
	ID   string // value passed to SetModel — a CLI alias or a full model ID
	Name string // label shown in the menu
	Desc string // one-line hint under the label
}

// claudeCLIModels stand in for the claude-cli provider's own list (see
// ClaudeCLI.ListModels) when the CLI cannot be asked for it.
//
// Full IDs only, here and in the live list: an alias such as `opus` hides
// which model actually runs.
var claudeCLIModels = []modelChoice{
	{ID: "claude-fable-5-2", Name: "claude-fable-5-2", Desc: "Most capable — long tasks"},
	{ID: "claude-opus-5-5[1m]", Name: "claude-opus-5-5[1m]", Desc: "Complex coding and agent work, 1M context"},
	{ID: "claude-opus-5-5", Name: "claude-opus-5-5", Desc: "Complex coding and agent work"},
	{ID: "claude-sonnet-5-5", Name: "claude-sonnet-5-5", Desc: "Fast and cheap — everyday work"},
	{ID: "claude-haiku-5-5", Name: "claude-haiku-5-5", Desc: "Fastest and cheapest"},
	{ID: "claude-opus-5[1m]", Name: "claude-opus-5[1m]", Desc: "Previous-generation Opus, 1M context"},
	{ID: "claude-opus-4-8", Name: "claude-opus-4-8", Desc: "Previous-generation Opus"},
}

// modelChoicesFor returns the picker entries for a provider and whether that
// provider accepts having no model set. Returns nil for providers with no
// curated list.
func modelChoicesFor(providerName string) (choices []modelChoice, allowUnset bool) {
	switch providerName {
	case "claude-cli":
		// Unset is meaningful here: it passes no --model and lets the CLI
		// run whatever it is configured for.
		return claudeCLIModels, true
	case "codex-cli", "antigravity-cli":
		// Listed at runtime (see choicesFor); unset runs the CLI's own
		// configured model.
		return nil, true
	}
	return nil, false
}

// choicesFor lists a provider's models: what its CLI says it offers now,
// else the curated list. The model the bot is configured with is always
// among them, so it can be picked again after a change.
func choicesFor(p provider.Provider) ([]modelChoice, bool) {
	choices, allowUnset := modelChoicesFor(p.Name())
	lister, ok := p.(provider.ModelLister)
	if !ok {
		return choices, allowUnset
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	models, err := lister.ListModels(ctx)
	if err != nil {
		slog.Warn("listing models failed", "provider", p.Name(), "error", err)
	}
	if len(models) > 0 {
		choices = nil
		for _, m := range models {
			choices = append(choices, modelChoice{ID: m.ID, Name: m.ID, Desc: m.Desc})
		}
	}
	if set := p.Model(); set != "" && !slices.ContainsFunc(choices, func(c modelChoice) bool { return c.ID == set }) {
		choices = append([]modelChoice{{ID: set, Name: set, Desc: "The bot's default model"}}, choices...)
	}
	return choices, allowUnset
}

// refreshModels asks every agent CLI for its models again, all at once.
func (h *Handler) refreshModels() {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, p := range h.router.GetProviders() {
		r, ok := p.(provider.ModelRefresher)
		if !ok {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := r.RefreshModels(ctx); err != nil {
				slog.Warn("refreshing models failed", "provider", r.(provider.Provider).Name(), "error", err)
			}
		}()
	}
	wg.Wait()
}

// sendMenu posts a model menu with the models known now, then asks the CLIs
// for theirs and corrects the menu if anything changed — a new model, or
// another plan.
func (h *Handler) sendMenu(s *discordgo.Session, channelID string, build func() *discordgo.MessageSend) error {
	msg, err := s.ChannelMessageSendComplex(channelID, build())
	shown := h.offeredModels()
	if err != nil {
		return err
	}
	go func() {
		h.refreshModels()
		if h.offeredModels() == shown {
			return // leave a menu the user may have open alone
		}
		fresh := build()
		if _, err := s.ChannelMessageEditComplex(&discordgo.MessageEdit{
			Channel: channelID, ID: msg.ID, Content: &fresh.Content, Components: &fresh.Components,
		}); err != nil {
			slog.Warn("failed to update model menu", "error", err)
		}
	}()
	return nil
}

// offeredModels sums up what the model menus are made of.
func (h *Handler) offeredModels() string {
	var sb strings.Builder
	for _, p := range h.router.GetProviders() {
		choices, _ := choicesFor(p)
		fmt.Fprintf(&sb, "%s %v", p.Name(), choices)
		if pr, ok := p.(provider.PlanReporter); ok {
			sb.WriteString(pr.Plan())
		}
	}
	return sb.String()
}

// maxMenuOptions is Discord's limit on options in one select menu.
const maxMenuOptions = 25

// sendModelPicker shows which agent and model this channel uses, with
// buttons and menus to change them. Like picking an agent in Orca: the choice
// belongs to the channel.
func (h *Handler) sendModelPicker(s *discordgo.Session, channelID string) {
	build := func() *discordgo.MessageSend { return h.modelPicker(channelID) }
	if err := h.sendMenu(s, channelID, build); err != nil {
		slog.Warn("failed to send model picker", "error", err)
		s.ChannelMessageSend(channelID, build().Content)
	}
}

// modelPicker renders the picker. On top, what answers this channel: agent,
// model, thinking level, session, and whether a request is running on it.
// Below, a button per agent with the one in use lit, then what that agent
// alone has - a menu of models, a toggle of thinking levels, a menu of
// sessions: five rows at most, Discord's limit. It is redrawn
// after every pick, so it shows the stored settings rather than whatever was
// clicked last.
func (h *Handler) modelPicker(channelID string) *discordgo.MessageSend {
	current := h.router.AgentFor(channelID)
	var active provider.Provider
	var buttons []discordgo.MessageComponent
	var others []string
	for _, p := range h.router.GetProviders() {
		b := discordgo.Button{Label: agentLabel(p.Name()), Style: discordgo.SecondaryButton, CustomID: agentButtonPrefix + p.Name()}
		if p.Name() == current {
			active = p
			b.Style = discordgo.SuccessButton
			b.Emoji = &discordgo.ComponentEmoji{Name: "✅"}
		} else if usage := h.usageShort(p.Name()); usage != "" {
			others = append(others, agentLabel(p.Name())+" "+usage)
		}
		if len(buttons) < 5 { // Discord's limit for one row
			buttons = append(buttons, b)
		}
	}
	if active == nil {
		return &discordgo.MessageSend{Content: i18n.T("No agent is installed.")}
	}

	var sb strings.Builder
	sb.WriteString("### " + i18n.F("✅ %s answers this channel", agentLabel(current)) + "\n")
	sb.WriteString("🤖 `" + h.modelName(channelID, active) + "`\n")
	if line := h.effortLine(channelID, active); line != "" {
		sb.WriteString(line + "\n")
	}
	var facts []string
	if n, ok := h.router.GetSessions().GetOrCreate(channelID).NativeSession(current); ok {
		facts = append(facts, "🧵 "+i18n.F("session `%s`", truncate(n.ID, 9)))
	} else if h.isAgentName(current) {
		facts = append(facts, "🧵 "+i18n.T("a new session with the next message"))
	}
	if pr, ok := active.(provider.PlanReporter); ok {
		if plan := pr.Plan(); plan != "" {
			facts = append(facts, i18n.F("plan `%s`", plan))
		}
	}
	if usage := h.usageShort(current); usage != "" {
		facts = append(facts, "📊 "+usage)
	}
	if len(facts) > 0 {
		sb.WriteString(strings.Join(facts, " · ") + "\n")
	}
	if name := h.otherRun(channelID); name != "" {
		sb.WriteString(i18n.F("⏳ The request running now finishes on %s. The above applies from the next one.", name) + "\n")
	} else if _, busy := h.router.Running(channelID); busy {
		sb.WriteString(i18n.T("⏳ Running a request on this now") + "\n")
	} else {
		sb.WriteString(i18n.T("🟢 Ready — your next message runs on this") + "\n")
	}
	if len(others) > 0 {
		sb.WriteString("-# " + i18n.F("Other agents: %s", strings.Join(others, " · ")) + "\n")
	}
	sb.WriteString("-# " + i18n.T("The green button is the agent in use; press another to switch. The conversation does not come along (`!handoff` takes it). Don't use the same session in a terminal at the same time.") + "\n")

	rows := []discordgo.MessageComponent{discordgo.ActionsRow{Components: buttons}}
	if menu, ok := h.modelMenu(channelID, active); ok {
		rows = append(rows, discordgo.ActionsRow{Components: []discordgo.MessageComponent{menu}})
	}
	rows = append(rows, h.effortButtons(channelID, active, effortButtonPrefix)...) // at most two
	if h.isAgentName(current) {
		rows = append(rows, discordgo.ActionsRow{Components: []discordgo.MessageComponent{h.sessionMenu(channelID, current)}})
	}
	return &discordgo.MessageSend{Content: sb.String(), Components: rows}
}

// usageShort is an agent's usage with a mark when it runs low, "" if unknown.
func (h *Handler) usageShort(agent string) string {
	limits, _ := h.usage.get(agent)
	text := formatLimitsShort(limits)
	if text != "" && h.usage.peak(agent) >= limitWarnPercent {
		text += " ⚠️"
	}
	return text
}

// modelMenu lists p's models with the channel's selected; ok is false when
// there are none to offer.
func (h *Handler) modelMenu(channelID string, p provider.Provider) (menu discordgo.SelectMenu, ok bool) {
	model := h.channelModel(channelID, p)
	choices, allowUnset := choicesFor(p)
	robot := &discordgo.ComponentEmoji{Name: "🤖"}

	options := make([]discordgo.SelectMenuOption, 0, len(choices)+2)
	if allowUnset {
		options = append(options, discordgo.SelectMenuOption{
			Label:       truncate(modelLabel(p, ""), 100),
			Value:       modelDefaultValue,
			Description: i18n.T("No model set: follow the CLI's own setting"),
			Emoji:       robot,
			Default:     model == "",
		})
	}
	known := false
	for _, c := range choices {
		if len(options) >= maxMenuOptions-1 {
			break
		}
		known = known || c.ID == model
		options = append(options, discordgo.SelectMenuOption{
			Label:       c.Name,
			Value:       c.ID,
			Description: truncate(c.Desc, 100),
			Emoji:       robot,
			Default:     c.ID == model,
		})
	}
	// A model set in the config or earlier may not be in the list — keep it
	// visible so the menu shows what is actually running.
	if !known && model != "" {
		options = append(options, discordgo.SelectMenuOption{
			Label:       model,
			Value:       model,
			Description: i18n.T("The model saved for this channel"),
			Emoji:       robot,
			Default:     true,
		})
	}
	return discordgo.SelectMenu{
		CustomID:    modelSelectPrefix + p.Name(),
		Placeholder: i18n.F("Pick a %s model", agentLabel(p.Name())),
		Options:     options,
	}, len(options) > 0
}

// redrawPicker shows the picker as it is now in place of the one picked from.
func (h *Handler) redrawPicker(s *discordgo.Session, i *discordgo.InteractionCreate) {
	picker := h.modelPicker(i.ChannelID)
	if _, err := s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{
		Content:    &picker.Content,
		Components: &picker.Components,
	}); err != nil {
		slog.Warn("failed to redraw model picker", "error", err)
	}
}

// truncate shortens s to at most n runes — Discord caps option
// descriptions at 100 characters and rejects the whole menu past that.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// handleModelSelect applies a pick from the model select menu. Returns false
// when the interaction is not one of ours.
func (h *Handler) handleModelSelect(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	data := i.MessageComponentData()
	if !strings.HasPrefix(data.CustomID, modelSelectPrefix) {
		return false
	}
	providerName := strings.TrimPrefix(data.CustomID, modelSelectPrefix)
	if len(data.Values) == 0 {
		// Every path out of here must answer the interaction, or Discord
		// shows the click as failed.
		h.respondToComponent(s, i, i18n.T("No model picked."))
		return true
	}
	model := data.Values[0]
	if model == modelDefaultValue {
		model = "" // clear the override; the provider picks for itself
	}

	h.ackRedraw(s, i)
	text, err := h.switchModel(i.ChannelID, providerName, model, true)
	if err != nil {
		s.ChannelMessageSend(i.ChannelID, "-# ⚠️ "+err.Error())
		return true
	}
	h.redrawPicker(s, i)
	s.ChannelMessageSend(i.ChannelID, "-# "+text)
	return true
}

// handleAgentButton applies a press in the picker's agent row: the channel
// moves to that agent, on the model it last had here. Returns false when the
// interaction is not one.
func (h *Handler) handleAgentButton(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	agent, ok := strings.CutPrefix(i.MessageComponentData().CustomID, agentButtonPrefix)
	if !ok {
		return false
	}
	h.ackRedraw(s, i)
	if agent == h.router.AgentFor(i.ChannelID) {
		h.redrawPicker(s, i) // in use already; bring the menu up to date
		return true
	}
	text, err := h.switchModel(i.ChannelID, agent, "", false)
	if err != nil {
		s.ChannelMessageSend(i.ChannelID, "-# ⚠️ "+err.Error())
		return true
	}
	h.redrawPicker(s, i)
	s.ChannelMessageSend(i.ChannelID, "-# "+text)
	return true
}

// ackRedraw answers an interaction whose message is redrawn after. Listing
// an agent's models can outlast Discord's 3-second window, so the update is
// deferred and the message edited later.
func (h *Handler) ackRedraw(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredMessageUpdate,
	}); err != nil {
		slog.Warn("interaction ack failed", "error", err)
	}
}

// switchModel points channelID at an agent and, if setModel, a model on
// it. The model is kept per channel.
func (h *Handler) switchModel(channelID, providerName, model string, setModel bool) (string, error) {
	var target provider.Provider
	for _, p := range h.router.GetProviders() {
		if p.Name() == providerName {
			target = p
			break
		}
	}
	if target == nil {
		return "", errors.New(i18n.F("Agent '%s' not found.", providerName))
	}

	sess := h.router.GetSessions().GetOrCreate(channelID)
	previous := h.router.AgentFor(channelID)
	sess.SetAgentModel(providerName, model, setModel)
	if previous != providerName {
		// A plain switch: no context comes along (see MarkSwitched).
		sess.MarkSwitched(providerName)
	}
	slog.Info("channel model changed", "channel", channelID, "provider", providerName,
		"model", model, "set_model", setModel)

	dropped := h.fitEffort(channelID, providerName)
	text := i18n.F("✅ This channel now runs **%s** · %s", agentLabel(providerName), h.setupName(channelID, target))
	if dropped != "" {
		text += i18n.F(" (this model has no effort `%s`, so it is back to the default)", dropped)
	}
	if n, ok := sess.NativeSession(providerName); ok {
		text += i18n.F(" — continues this channel's %s session `%s…`", agentLabel(providerName), truncate(n.ID, 8))
	} else {
		text += i18n.T(" — starts a new session (to continue an existing one, pick it at the bottom of `!model`)")
	}
	if previous != providerName {
		text += i18n.T(" (the conversation does not come along — `!handoff` takes it)")
	}
	text += h.afterRun(channelID)
	return text, nil
}

// respondToComponent acknowledges a component interaction with a visible
// message, so the picker click leaves a record of what changed.
func (h *Handler) respondToComponent(s *discordgo.Session, i *discordgo.InteractionCreate, text string) {
	err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Content: "-# " + text},
	})
	if err != nil {
		slog.Warn("model picker response failed", "error", err)
	}
}
