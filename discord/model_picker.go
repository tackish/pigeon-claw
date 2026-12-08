package discord

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/provider"
)

// modelSelectPrefix marks a select-menu interaction as a model change.
// The provider name follows it: "model:claude-cli".
const modelSelectPrefix = "model:"

// modelDefaultValue clears the model override. Discord rejects an empty
// option value, so the menu carries this sentinel instead.
const modelDefaultValue = "__default__"

// modelDefaultLabel names an unpinned model wherever one is displayed.
const modelDefaultLabel = "CLI 기본값"

// agentLabels are the names shown for providers in the picker and status.
var agentLabels = map[string]string{
	"claude-cli": "Claude Code",
	"codex-cli":  "Codex",
	"gemini-cli": "Gemini CLI",
	"claude":     "Claude API",
	"openai":     "OpenAI API",
	"gemini":     "Gemini API",
	"ollama":     "Ollama",
}

func agentLabel(name string) string {
	if l, ok := agentLabels[name]; ok {
		return l
	}
	return name
}

// isAgent reports whether p keeps its own sessions — those take their
// model per channel; API providers share one model across channels.
func isAgent(p provider.Provider) bool {
	_, ok := p.(provider.SessionAware)
	return ok
}

// channelModel is the model p runs for channelID: the channel's pick for
// an agent, otherwise the provider's configured model ("" = unpinned).
func (h *Handler) channelModel(channelID string, p provider.Provider) string {
	if isAgent(p) {
		if m := h.router.GetSessions().GetOrCreate(channelID).ModelFor(p.Name()); m != "" {
			return m
		}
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
				return modelDefaultLabel + " (" + name + ")"
			}
		}
	}
	return displayModel(model)
}

// displayModel renders a provider's configured model for the UI. Empty
// means nothing is pinned and the provider picks for itself.
func displayModel(model string) string {
	if model == "" {
		return modelDefaultLabel
	}
	return model
}

// modelChoice is one entry in a provider's picker.
type modelChoice struct {
	ID   string // value passed to SetModel — a CLI alias or a full model ID
	Name string // label shown in the menu
	Desc string // one-line hint under the label
}

// claudeCLIModels are offered for the claude-cli provider.
//
// Full IDs only — no aliases. An alias hides which model actually runs and
// does not track what you would expect: `opus` resolves to claude-opus-4-8,
// not claude-opus-5. The `[1m]` suffix selects the 1M-context variant; every
// entry below was verified against claude CLI 2.1.337.
var claudeCLIModels = []modelChoice{
	{ID: "claude-fable-5-2", Name: "claude-fable-5-2", Desc: "가장 강력 — 긴 작업"},
	{ID: "claude-opus-5-5[1m]", Name: "claude-opus-5-5[1m]", Desc: "복잡한 코딩·에이전트 작업, 1M 컨텍스트"},
	{ID: "claude-opus-5-5", Name: "claude-opus-5-5", Desc: "복잡한 코딩·에이전트 작업"},
	{ID: "claude-sonnet-5-5", Name: "claude-sonnet-5-5", Desc: "빠르고 저렴 — 일상 작업"},
	{ID: "claude-haiku-5-5", Name: "claude-haiku-5-5", Desc: "가장 빠르고 저렴"},
	{ID: "claude-opus-5[1m]", Name: "claude-opus-5[1m]", Desc: "이전 세대 Opus, 1M 컨텍스트"},
	{ID: "claude-opus-4-8", Name: "claude-opus-4-8", Desc: "이전 세대 Opus"},
}

// claudeAPIModels are offered for the `claude` provider, which posts to the
// Messages API rather than running the CLI.
//
// Deliberately not the CLI list: the `[1m]` suffix is a CLI convention for
// selecting the 1M-context variant, and the API rejects it as an unknown
// model. The API also has no notion of "no model" — the field is required —
// so this provider gets no unset option either (see picker below).
var claudeAPIModels = []modelChoice{
	{ID: "claude-fable-5-2", Name: "claude-fable-5-2", Desc: "가장 강력 — 긴 작업"},
	{ID: "claude-opus-5-5", Name: "claude-opus-5-5", Desc: "복잡한 코딩·에이전트 작업"},
	{ID: "claude-sonnet-5-5", Name: "claude-sonnet-5-5", Desc: "빠르고 저렴 — 일상 작업"},
	{ID: "claude-haiku-5-5", Name: "claude-haiku-5-5", Desc: "가장 빠르고 저렴"},
}

// modelChoicesFor returns the picker entries for a provider and whether that
// provider accepts having no model set. Returns nil for providers with no
// curated list — their model is set with `!model <provider> <model>`.
func modelChoicesFor(providerName string) (choices []modelChoice, allowUnset bool) {
	switch providerName {
	case "claude-cli":
		// Unset is meaningful here: it passes no --model and lets the CLI
		// run whatever it is configured for.
		return claudeCLIModels, true
	case "claude":
		return claudeAPIModels, false
	case "codex-cli", "gemini-cli":
		// Listed at runtime (see choicesFor); unset runs the CLI's own
		// configured model.
		return nil, true
	}
	return nil, false
}

// choicesFor adds the models an agent CLI reports about itself to the
// curated list. A CLI that cannot list them still gets its default entry
// and whatever is set now.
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
		return choices, allowUnset
	}
	for _, m := range models {
		choices = append(choices, modelChoice{ID: m.ID, Name: m.ID, Desc: m.Desc})
	}
	return choices, allowUnset
}

// maxMenuOptions is Discord's limit on options in one select menu.
const maxMenuOptions = 25

// sendModelPicker shows which agent and model this channel uses, with a
// menu per provider to switch. Like picking an agent in Orca: the choice
// belongs to the channel.
func (h *Handler) sendModelPicker(s *discordgo.Session, channelID string) {
	m := h.modelPicker(channelID)
	if _, err := s.ChannelMessageSendComplex(channelID, m); err != nil {
		slog.Warn("failed to send model picker", "error", err)
		s.ChannelMessageSend(channelID, m.Content)
	}
}

// modelPicker renders the picker: the agent and model in use now, the
// model each agent is mapped to in this channel, and a menu per provider.
// It is redrawn after every pick, so it always shows the stored mapping
// rather than whatever was clicked last.
func (h *Handler) modelPicker(channelID string) *discordgo.MessageSend {
	current := h.router.AgentFor(channelID)
	natives := h.router.GetSessions().GetOrCreate(channelID).NativeSessions()

	var sb strings.Builder
	for _, p := range h.router.GetProviders() {
		if p.Name() == current {
			fmt.Fprintf(&sb, "**지금**: **%s** · `%s`\n", agentLabel(p.Name()), h.modelName(channelID, p))
		}
	}
	sb.WriteString("**에이전트별 모델** (이 채널)\n")
	for _, p := range h.router.GetProviders() {
		marker := "- "
		if p.Name() == current {
			marker = "- ▶ "
		}
		line := fmt.Sprintf("%s%s: `%s`", marker, agentLabel(p.Name()), h.modelName(channelID, p))
		if n, ok := natives[p.Name()]; ok {
			line += " · 세션 `" + truncate(n.ID, 8) + "`"
		}
		if !isAgent(p) {
			line += " · API (모든 채널 공통)"
		}
		if pr, ok := p.(provider.PlanReporter); ok {
			if plan := pr.Plan(); plan != "" {
				line += " · 요금제 `" + plan + "`"
			}
		}
		if limits, _ := h.usage.get(p.Name()); len(limits) > 0 {
			line += " · 📊 " + formatLimitsShort(limits)
			if h.usage.peak(p.Name()) >= limitWarnPercent {
				line += " ⚠️"
			}
		}
		sb.WriteString(line + "\n")
	}
	sb.WriteString("-# 메뉴에서 고르면 그 에이전트로 전환하고 모델을 그 칸에 저장합니다. 같은 에이전트에서 모델만 바꾸면 같은 세션에서 이어지고, 맥락까지 넘기려면 `!handoff <모델>`.\n")

	var rows []discordgo.MessageComponent
	for _, p := range h.router.GetProviders() {
		if len(rows) >= 5 {
			// Discord allows at most 5 action rows per message.
			break
		}
		active := p.Name() == current
		model := h.channelModel(channelID, p)
		choices, allowUnset := choicesFor(p)

		options := make([]discordgo.SelectMenuOption, 0, len(choices)+2)
		// Offered only where an unset model means something. On the HTTP
		// API the model field is required, so picking "unset" there would
		// break every later request.
		if allowUnset {
			options = append(options, discordgo.SelectMenuOption{
				Label:       modelDefaultLabel,
				Value:       modelDefaultValue,
				Description: "모델을 지정하지 않고 CLI 설정을 따름",
				Default:     active && model == "",
			})
		}
		known := false
		for _, c := range choices {
			if len(options) >= maxMenuOptions-1 {
				break
			}
			if c.ID == model {
				known = true
			}
			options = append(options, discordgo.SelectMenuOption{
				Label:       c.Name,
				Value:       c.ID,
				Description: truncate(c.Desc, 100),
				// Only the channel's own agent shows a selection —
				// a preselected entry on another agent's menu would
				// read as if that agent were in use. Its mapped model
				// is in the placeholder instead.
				Default: active && c.ID == model,
			})
		}
		// A model set from config or `!model` may not be in the list —
		// keep it visible so the menu shows what is actually running.
		if !known && model != "" {
			options = append(options, discordgo.SelectMenuOption{
				Label:       model,
				Value:       model,
				Description: "이 채널에 저장된 모델",
				Default:     active,
			})
		}
		if len(options) == 0 {
			continue
		}

		placeholder := fmt.Sprintf("%s로 전환… (저장된 모델: %s)", agentLabel(p.Name()), modelLabel(p, model))
		if active {
			placeholder = fmt.Sprintf("%s 모델 선택", agentLabel(p.Name()))
		}
		rows = append(rows, discordgo.ActionsRow{
			Components: []discordgo.MessageComponent{
				discordgo.SelectMenu{
					CustomID:    modelSelectPrefix + p.Name(),
					Placeholder: truncate(placeholder, 150),
					Options:     options,
				},
			},
		})
	}

	if len(rows) == 0 {
		sb.WriteString("\n" + h.msgs.ModelUsage)
	}
	return &discordgo.MessageSend{Content: sb.String(), Components: rows}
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
		h.respondToComponent(s, i, "선택된 모델이 없습니다.")
		return true
	}
	model := data.Values[0]
	if model == modelDefaultValue {
		model = "" // clear the override; the provider picks for itself
	}

	if h.needsSessionChoice(i.ChannelID, providerName) {
		h.respondWith(s, i, h.sessionChoice(i.ChannelID, modeSwitch, providerName, modelSpec(model, true)))
		return true
	}
	// Redraw the picker in place so it shows the new mapping. Listing an
	// agent's models can outlast Discord's 3-second window, so the update
	// is deferred and the message edited after.
	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredMessageUpdate,
	}); err != nil {
		slog.Warn("interaction ack failed", "error", err)
	}
	text, err := h.switchModel(i.ChannelID, providerName, model, true)
	if err != nil {
		s.ChannelMessageSend(i.ChannelID, "-# ⚠️ "+err.Error())
		return true
	}
	picker := h.modelPicker(i.ChannelID)
	if _, err := s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{
		Content:    &picker.Content,
		Components: &picker.Components,
	}); err != nil {
		slog.Warn("failed to redraw model picker", "error", err)
	}
	s.ChannelMessageSend(i.ChannelID, "-# "+text)
	return true
}

// switchModel points channelID at a provider and, if setModel, a model on
// it. Agents take the model per channel; an API provider has one model
// for every channel, so setting it there changes it everywhere.
func (h *Handler) switchModel(channelID, providerName, model string, setModel bool) (string, error) {
	var target provider.Provider
	for _, p := range h.router.GetProviders() {
		if p.Name() == providerName {
			target = p
			break
		}
	}
	if target == nil {
		return "", fmt.Errorf(h.msgs.ProviderNotFound, providerName)
	}

	sess := h.router.GetSessions().GetOrCreate(channelID)
	previous := h.router.AgentFor(channelID)
	if isAgent(target) {
		sess.SetAgentModel(providerName, model, setModel)
		if previous != providerName {
			// A plain switch: no context comes along (see MarkSwitched).
			sess.MarkSwitched(providerName)
		}
	} else {
		if setModel {
			target.SetModel(model)
		}
		sess.SetAgentModel(providerName, "", false)
	}
	slog.Info("channel model changed", "channel", channelID, "provider", providerName,
		"model", model, "set_model", setModel)

	text := fmt.Sprintf("이 채널 → **%s** · `%s`", agentLabel(providerName), h.modelName(channelID, target))
	if isAgent(target) {
		if n, ok := sess.NativeSession(providerName); ok {
			text += " — 이 채널의 " + agentLabel(providerName) + " 세션 `" + truncate(n.ID, 8) + "…` 을 이어갑니다"
		} else {
			text += " — 새 세션으로 시작합니다"
		}
		if previous != providerName {
			text += " (대화는 넘기지 않음 — 넘기려면 `!handoff`)"
		}
	}
	if !isAgent(target) && setModel {
		text += " (API provider라 모든 채널에 적용)"
	}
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
