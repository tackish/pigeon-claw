package discord

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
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
	"claude-cli":      "Claude Code",
	"codex-cli":       "Codex",
	"antigravity-cli": "Antigravity",
	"claude":          "Claude API",
	"openai":          "OpenAI API",
	"gemini":          "Gemini API",
	"ollama":          "Ollama",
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

// claudeCLIModels stand in for the claude-cli provider's own list (see
// ClaudeCLI.ListModels) when the CLI cannot be asked for it.
//
// Full IDs only, here and in the live list: an alias such as `opus` hides
// which model actually runs.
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
// curated list — their model is set in the config file.
func modelChoicesFor(providerName string) (choices []modelChoice, allowUnset bool) {
	switch providerName {
	case "claude-cli":
		// Unset is meaningful here: it passes no --model and lets the CLI
		// run whatever it is configured for.
		return claudeCLIModels, true
	case "claude":
		return claudeAPIModels, false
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
		choices = append([]modelChoice{{ID: set, Name: set, Desc: "봇 설정의 기본 모델"}}, choices...)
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

// sendModelPicker shows which agent and model this channel uses, with a
// menu per provider to switch. Like picking an agent in Orca: the choice
// belongs to the channel.
func (h *Handler) sendModelPicker(s *discordgo.Session, channelID string) {
	build := func() *discordgo.MessageSend { return h.modelPicker(channelID) }
	if err := h.sendMenu(s, channelID, build); err != nil {
		slog.Warn("failed to send model picker", "error", err)
		s.ChannelMessageSend(channelID, build().Content)
	}
}

// modelPicker renders the picker: the agent and model in use now, the
// model each agent is mapped to in this channel, and a menu per provider.
// Last comes the menu of the current agent's sessions. It is redrawn after every pick, so it always shows the stored mapping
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
	if h.isAgentName(current) {
		fmt.Fprintf(&sb, "-# 맨 아래 메뉴에서 **%s**의 새 세션을 시작하거나 다른 세션을 이어갑니다. 같은 세션을 터미널에서 동시에 쓰지는 마세요.\n", agentLabel(current))
	}

	// Discord allows at most 5 action rows per message.
	maxRows := 5
	if h.isAgentName(current) {
		maxRows-- // the session menu
	}
	var rows []discordgo.MessageComponent
	for _, p := range h.router.GetProviders() {
		if len(rows) >= maxRows {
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
		// A model set in the config or earlier may not be in the list —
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

	if h.isAgentName(current) {
		rows = append(rows, discordgo.ActionsRow{Components: []discordgo.MessageComponent{h.sessionMenu(channelID, current)}})
	}
	return &discordgo.MessageSend{Content: sb.String(), Components: rows}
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
		h.respondToComponent(s, i, "선택된 모델이 없습니다.")
		return true
	}
	model := data.Values[0]
	if model == modelDefaultValue {
		model = "" // clear the override; the provider picks for itself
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
	h.redrawPicker(s, i)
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
			text += " — 새 세션으로 시작합니다 (있던 세션을 이어가려면 `!model` 맨 아래에서 선택)"
		}
		if previous != providerName {
			text += " (대화는 넘기지 않음 — 넘기려면 `!handoff`)"
		}
	}
	if _, busy := h.activeRequests.Load(channelID); busy && previous != providerName {
		text += fmt.Sprintf(" · 지금 돌고 있는 요청은 %s가 마저 끝내고, 다음 메시지부터 적용됩니다 (멈추려면 `!cancel`)", agentLabel(previous))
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
