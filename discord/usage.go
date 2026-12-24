package discord

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/config"
	"github.com/tackish/pigeon-claw/i18n"
	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/router"
)

// Usage warnings: a reply warns, with handoff/switch buttons, when the
// agent's usage crosses one of these — once per step, not on every reply.
var limitWarnSteps = []float64{80, 90, 95}

// limitWarnPercent is the first warning step; agents past it are not
// suggested as somewhere to move to.
const limitWarnPercent = 80

const (
	// usagePollInterval is how often every agent's usage is re-read, so the
	// numbers on screen stay current without anyone asking.
	usagePollInterval = 5 * time.Minute
	// usageRefreshAfter: a reply re-reads its agent's usage when the last
	// reading is older than this.
	usageRefreshAfter = time.Minute
)

// switchButtonPrefix marks a "switch agent" button: "switch:codex-cli".
const switchButtonPrefix = "switch:"

// usageWarnOffID is the warning's "don't ask again" button.
const usageWarnOffID = "usagewarn:off"

// usageTracker keeps the latest subscription usage of each agent. It feeds
// the bot's Discord status and every reply's footer.
type usageTracker struct {
	mu       sync.Mutex
	warnOff  bool // the user turned the warnings off ("Don't ask again")
	byAgent  map[string]agentUsage
	warned   map[string]float64 // warning step last shown per agent
	inflight map[string]bool
	presence string // last status text sent, to skip no-op updates
}

type agentUsage struct {
	limits []provider.RateLimit
	at     time.Time
}

// record stores an agent's usage. full replaces what was known (a complete
// reading); otherwise the windows given update their namesakes — a reply
// may report only the window it is close to.
func (u *usageTracker) record(agent string, limits []provider.RateLimit, full bool) {
	if len(limits) == 0 {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.byAgent == nil {
		u.byAgent = map[string]agentUsage{}
	}
	if !full {
		merged := map[string]provider.RateLimit{}
		var order []string
		for _, l := range append(append([]provider.RateLimit{}, u.byAgent[agent].limits...), limits...) {
			k := l.Window + "|" + l.Scope
			if _, ok := merged[k]; !ok {
				order = append(order, k)
			}
			merged[k] = l
		}
		limits = limits[:0:0]
		for _, k := range order {
			limits = append(limits, merged[k])
		}
	}
	u.byAgent[agent] = agentUsage{limits: limits, at: time.Now()}
}

func (u *usageTracker) get(agent string) ([]provider.RateLimit, time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	a := u.byAgent[agent]
	return a.limits, a.at
}

// peak is the fullest window every model of an agent counts against
// (0 if unknown).
func (u *usageTracker) peak(agent string) float64 {
	limits, _ := u.get(agent)
	max := 0.0
	for _, l := range limits {
		if l.Scope == "" && l.UsedPercent > max {
			max = l.UsedPercent
		}
	}
	return max
}

// crossedStep returns the warning step agent's usage has newly crossed,
// or 0. Falling back under the first step re-arms the warnings.
func (u *usageTracker) crossedStep(agent string) float64 {
	peak := u.peak(agent)
	step := 0.0
	for _, s := range limitWarnSteps {
		if peak >= s {
			step = s
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.warned == nil {
		u.warned = map[string]float64{}
	}
	last := u.warned[agent]
	u.warned[agent] = step
	if step > last {
		return step
	}
	return 0
}

// line renders every agent's usage on one line, first first:
// "Claude 7d 84% ⚠️ · Codex 30d 25%".
func (u *usageTracker) line(first string) string {
	u.mu.Lock()
	agents := make([]string, 0, len(u.byAgent))
	for a := range u.byAgent {
		agents = append(agents, a)
	}
	u.mu.Unlock()
	sort.Slice(agents, func(i, j int) bool {
		if (agents[i] == first) != (agents[j] == first) {
			return agents[i] == first
		}
		return agents[i] < agents[j]
	})
	var parts []string
	for _, a := range agents {
		limits, _ := u.get(a)
		text := formatLimitsShort(limits)
		if text == "" {
			continue
		}
		if u.peak(a) >= limitWarnPercent {
			text += " ⚠️"
		}
		parts = append(parts, shortAgentLabel(a)+" "+text)
	}
	return strings.Join(parts, " · ")
}

// statusLine is every agent's usage in the 30-odd characters the member
// list shows: its short name and its fullest window, first first —
// "Claude 64% Codex 22% Agy 45%". The footer has the windows and warnings.
func (u *usageTracker) statusLine(first string) string {
	return statusForm(u.statusParts(first), 0)
}

// statusPart is one agent on the status line.
type statusPart struct {
	agent string
	used  float64
}

// statusParts are the agents with a known usage, first first.
func (u *usageTracker) statusParts(first string) []statusPart {
	u.mu.Lock()
	agents := make([]string, 0, len(u.byAgent))
	for a := range u.byAgent {
		agents = append(agents, a)
	}
	u.mu.Unlock()
	sort.Slice(agents, func(i, j int) bool {
		if (agents[i] == first) != (agents[j] == first) {
			return agents[i] == first
		}
		return agents[i] < agents[j]
	})
	var parts []statusPart
	for _, a := range agents {
		if formatLimitsShort(u.limitsOf(a)) == "" {
			continue
		}
		parts = append(parts, statusPart{a, u.peak(a)})
	}
	return parts
}

// statusForm writes parts the roomiest way first: 0 "Claude 64% Codex
// 22%", 1 "Claude64% Codex22%", 2 "Cl64% Cx22%".
func statusForm(parts []statusPart, form int) string {
	words := make([]string, len(parts))
	for i, p := range parts {
		name, sep := agentCode(p.agent), " "
		if form >= 1 {
			sep = ""
		}
		if form >= 2 {
			name = tinyAgentCode(p.agent)
		}
		words[i] = fmt.Sprintf("%s%s%.0f%%", name, sep, p.used)
	}
	return strings.Join(words, " ")
}

// tinyAgentCode is an agent's name in two letters, for when the full
// names don't fit the member list.
func tinyAgentCode(agent string) string {
	if c, ok := map[string]string{"claude-cli": "Cl", "codex-cli": "Cx", "antigravity-cli": "Ag"}[agent]; ok {
		return c
	}
	r := []rune(agentCode(agent))
	return string(r[:min(2, len(r))])
}

// statusWidth is how much of the member list the bot's status may take,
// in cells: an emoji takes two. Discord cuts the status at a width, not a
// number of characters; this stays under what was seen to be cut.
const statusWidth = 28

// cells is text's width in cells: two for an emoji, one for the rest.
func cells(text string) int {
	n := 0
	for _, r := range text {
		if r >= 0x2600 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// fitStatus is the status with mark in front, in the roomiest form that
// fits statusWidth; when even the tightest doesn't, the last agents go
// (the first is the one the bot uses by default).
func fitStatus(mark string, parts []statusPart) string {
	with := func(line string) string {
		if mark == "" {
			return line
		}
		return mark + " " + line
	}
	if len(parts) == 0 {
		return ""
	}
	for n := len(parts); n > 0; n-- {
		for form := 0; form <= 2; form++ {
			if line := with(statusForm(parts[:n], form)); cells(line) <= statusWidth {
				return line
			}
		}
	}
	return with(statusForm(parts[:1], 2))
}

func (u *usageTracker) limitsOf(agent string) []provider.RateLimit {
	limits, _ := u.get(agent)
	return limits
}

// agentCodes are the agents' names on the status line, as short as they
// can be and still be read: Antigravity goes by its command, agy.
var agentCodes = map[string]string{"claude-cli": "Claude", "codex-cli": "Codex", "antigravity-cli": "Agy"}

func agentCode(name string) string {
	if c, ok := agentCodes[name]; ok {
		return c
	}
	return shortAgentLabel(name)
}

// shortAgentLabel drops the product suffix so the status line stays short.
func shortAgentLabel(name string) string {
	return strings.TrimSuffix(strings.TrimSuffix(agentLabel(name), " Code"), " CLI")
}

// formatLimitsShort: "5h 12% 7d 40%" — the windows every model counts
// against; per-model windows are in the long form.
func formatLimitsShort(limits []provider.RateLimit) string {
	parts := make([]string, 0, len(limits))
	for _, l := range limits {
		if l.Scope == "" {
			parts = append(parts, fmt.Sprintf("%s %.0f%%", l.Window, l.UsedPercent))
		}
	}
	return strings.Join(parts, " ")
}

// formatLimitsLong: "7d 40% 사용 (리셋 12/14 09:00), 7d Fable 2% 사용 (…)".
func formatLimitsLong(limits []provider.RateLimit) string {
	parts := make([]string, 0, len(limits))
	for _, l := range limits {
		w := l.Window
		if l.Scope != "" {
			w += " " + l.Scope
		}
		p := i18n.F("%s %.0f%% used", w, l.UsedPercent)
		if !l.ResetsAt.IsZero() {
			p += " " + i18n.F("(resets %s)", l.ResetsAt.Local().Format("01/02 15:04"))
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, ", ")
}

// updatePresence puts every agent's usage in the bot's Discord status.
func (h *Handler) updatePresence(s *discordgo.Session) {
	text := h.presenceText()
	h.usage.mu.Lock()
	same := text == h.usage.presence
	h.usage.presence = text
	h.usage.mu.Unlock()
	if same || text == "" || s == nil {
		return
	}
	if err := s.UpdateCustomStatus(truncate(text, 128)); err != nil {
		slog.Warn("failed to update bot status", "error", err)
	}
}

// presenceText is the bot's status: which machine read it, then every
// agent's usage, short ("" if none is known yet).
func (h *Handler) presenceText() string {
	return fitStatus(hostMark(runtime.GOOS), h.usage.statusParts(h.router.DefaultAgent()))
}

// hostMark is the machine's mark in front of the bot's status. One bot can
// run on two machines, each answering its own channels with its own
// logins, and the bot has one status: the mark says whose usage it shows.
func hostMark(goos string) string {
	return map[string]string{"darwin": "🍎", "windows": "🪟", "linux": "🐧"}[goos]
}

// StatusOnConnect is the status to set when the bot (re)connects — the
// usage when it is known, else the version — and makes the next usage
// update send it again, since a reconnect clears what was set.
func (h *Handler) StatusOnConnect() string {
	h.usage.mu.Lock()
	h.usage.presence = ""
	h.usage.mu.Unlock()
	if text := h.presenceText(); text != "" {
		return text
	}
	if mark := hostMark(runtime.GOOS); mark != "" {
		return mark + " " + StatusText()
	}
	return StatusText()
}

// WatchUsage keeps every agent's usage current: read at start, then every
// usagePollInterval, so the status shows it without anyone asking.
func (h *Handler) WatchUsage(s *discordgo.Session, stop <-chan struct{}) {
	go h.refreshModels() // so the first menu opens at once
	ticker := time.NewTicker(usagePollInterval)
	defer ticker.Stop()
	for {
		h.refreshAllUsage(s)
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
	}
}

func (h *Handler) refreshAllUsage(s *discordgo.Session) {
	var wg sync.WaitGroup
	for _, p := range h.router.GetProviders() {
		if _, ok := p.(provider.UsageReporter); ok {
			wg.Add(1)
			go func(name string) {
				defer wg.Done()
				h.refreshUsage(s, name)
			}(p.Name())
		}
	}
	wg.Wait()
}

// refreshUsage re-reads one agent's usage; concurrent calls for the same
// agent collapse into one.
func (h *Handler) refreshUsage(s *discordgo.Session, agent string) {
	var reporter provider.UsageReporter
	for _, p := range h.router.GetProviders() {
		if r, ok := p.(provider.UsageReporter); ok && p.Name() == agent {
			reporter = r
		}
	}
	if reporter == nil {
		return
	}
	h.usage.mu.Lock()
	if h.usage.inflight == nil {
		h.usage.inflight = map[string]bool{}
	}
	if h.usage.inflight[agent] {
		h.usage.mu.Unlock()
		return
	}
	h.usage.inflight[agent] = true
	h.usage.mu.Unlock()
	defer func() {
		h.usage.mu.Lock()
		delete(h.usage.inflight, agent)
		h.usage.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	limits, err := reporter.Usage(ctx)
	if err != nil {
		slog.Debug("reading usage failed", "agent", agent, "error", err)
		return
	}
	h.usage.record(agent, limits, true)
	h.updatePresence(s)
}

// sendSummary posts a reply's footer — what ran, where, and every agent's
// usage — on fixed lines:
//
//	✅ 완료 | 2m5s | 1.5k tokens
//	🤖 Claude Code · claude-opus-5-5[1m]
//	🧵 세션 322b8c1d · 📁 ~/work/a
//	🔧 Bash ×5
//	📊 Claude 7d 84% ⚠️ · Codex 30d 25%
//
// When the agent's usage crosses a warning step it says so once, with
// buttons to move to the agent with the most room.
// notifyAfter is how long a request runs before its finish mentions the
// user who sent it.
const notifyAfter = 3 * time.Minute

// steps are what the agent did, kept above the summary so the reply shows
// how it got there.
func (h *Handler) sendSummary(s *discordgo.Session, channelID string, result *router.HandleResult, elapsed time.Duration, delivered bool, notify string, steps []string) {
	if result.Provider != "" && len(result.Limits) > 0 {
		h.usage.record(result.Provider, result.Limits, false)
		h.updatePresence(s)
	}
	if _, at := h.usage.get(result.Provider); time.Since(at) > usageRefreshAfter {
		go h.refreshUsage(s, result.Provider)
	}

	head := requestHead(result, elapsed, delivered)
	if notify != "" {
		head = "<@" + notify + "> " + head
	}
	lines := append(append([]string{}, steps...), head)
	if who := h.whoLine(channelID, result); who != "" {
		lines = append(lines, who)
	}
	if where := h.whereLine(channelID, result.Provider); where != "" {
		lines = append(lines, where)
	}
	if tools := formatTools(result.ToolsRun, result.ToolsUsed); tools != "" {
		lines = append(lines, tools)
	}
	if usage := h.usage.line(result.Provider); usage != "" {
		lines = append(lines, "📊 "+usage)
	}
	text := "-# " + strings.Join(lines, "\n-# ")

	var rows []discordgo.MessageComponent
	if step := h.usage.crossedStep(result.Provider); step > 0 && !h.usageWarningsOff() {
		limits, _ := h.usage.get(result.Provider)
		text += "\n" + i18n.F("⚠️ **%s usage over %.0f%%** — %s", agentLabel(result.Provider), step, formatLimitsLong(limits))
		var buttons []discordgo.MessageComponent
		if alt := h.alternativeAgent(result.Provider); alt != "" {
			buttons = append(buttons,
				discordgo.Button{
					Label:    i18n.F("Hand over to %s", agentLabel(alt)),
					Style:    discordgo.PrimaryButton,
					CustomID: handoffButtonPrefix + alt,
				},
				discordgo.Button{
					Label:    i18n.F("Just switch to %s", agentLabel(alt)),
					Style:    discordgo.SecondaryButton,
					CustomID: switchButtonPrefix + alt,
				})
		}
		buttons = append(buttons, discordgo.Button{
			Label:    i18n.T("Don't ask again"),
			Style:    discordgo.SecondaryButton,
			CustomID: usageWarnOffID,
		})
		rows = append(rows, discordgo.ActionsRow{Components: buttons})
	}

	if _, err := s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Content:    text,
		Components: rows,
	}); err != nil {
		slog.Warn("failed to send summary", "error", err)
	}
}

// whoLine names the agent and model that answered: the model as this
// channel set it ("claude-opus-5-5[1m]", where the CLI reports the base
// name), or what the CLI reported when nothing was set.
func (h *Handler) whoLine(channelID string, result *router.HandleResult) string {
	if result.Provider == "" {
		return ""
	}
	model := result.Model
	if set := h.agentModel(channelID, result.Provider); set != "" && (model == "" || strings.HasPrefix(set, model)) {
		model = set
	}
	label := displayModel(model)
	if model == "" {
		label = h.agentModelName(channelID, result.Provider, "", true)
	}
	who := "🤖 " + agentLabel(result.Provider) + " · " + label
	switch result.Effort {
	case "":
	case persistentEffort:
		who += " · ⏳ " + result.Effort
	default:
		who += " · 🧠 " + result.Effort
	}
	return who
}

// whereLine names the agent's session and the folder it ran in — the
// session's own, recorded in its file.
func (h *Handler) whereLine(channelID, agent string) string {
	if !h.isAgentName(agent) {
		return ""
	}
	n, ok := h.router.GetSessions().GetOrCreate(channelID).NativeSession(agent)
	if !ok {
		return ""
	}
	return "🧵 " + i18n.F("session %s", truncate(n.ID, 9)) + " · 📁 " + shortPath(h.router.SessionDir(channelID, agent))
}

func (h *Handler) isAgentName(name string) bool {
	for _, p := range h.router.GetProviders() {
		if p.Name() == name {
			return true
		}
	}
	return false
}

// alternativeAgent picks the agent (other than current) with the most
// usage left. An agent whose usage is known beats one that reports none
// — unknown is not the same as unused.
func (h *Handler) alternativeAgent(current string) string {
	best, bestPeak, unknown := "", 101.0, ""
	for _, p := range h.router.GetProviders() {
		if p.Name() == current {
			continue
		}
		if limits, _ := h.usage.get(p.Name()); len(limits) == 0 {
			if unknown == "" {
				unknown = p.Name()
			}
			continue
		}
		if peak := h.usage.peak(p.Name()); peak < bestPeak && peak < limitWarnPercent {
			best, bestPeak = p.Name(), peak
		}
	}
	if best == "" {
		return unknown
	}
	return best
}

// SetUsageWarnings turns the usage warnings on or off for this run.
func (h *Handler) SetUsageWarnings(on bool) {
	h.usage.mu.Lock()
	h.usage.warnOff = !on
	h.usage.mu.Unlock()
}

func (h *Handler) usageWarningsOff() bool {
	h.usage.mu.Lock()
	defer h.usage.mu.Unlock()
	return h.usage.warnOff
}

// setUsageWarnings turns the warnings on or off and saves that in the
// config, so a restart keeps it. Returns the reply for the user.
func (h *Handler) setUsageWarnings(on bool) string {
	h.SetUsageWarnings(on)
	value, text := "off", i18n.T("Usage warnings are off. Usage still shows in the status and under replies. `!usage warn on` turns them back on")
	if on {
		value, text = "on", i18n.T("Usage warnings are on: one each time 80, 90 and 95% are crossed. `!usage warn off` turns them off")
	}
	if err := config.SetValue(config.Path(), config.UsageWarningsKey, value); err != nil {
		slog.Warn("failed to save usage warning setting", "error", err)
		text += "\n-# " + i18n.T("⚠️ Not saved to the config file, so a restart undoes it: ") + err.Error()
	}
	return text
}

// handleUsageWarnOff applies the warning's "don't ask again" button.
func (h *Handler) handleUsageWarnOff(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	if i.MessageComponentData().CustomID != usageWarnOffID {
		return false
	}
	h.respondToComponent(s, i, h.setUsageWarnings(false))
	return true
}

// handleSwitchButton applies a "switch agent" button. Returns false when
// the interaction is not one.
func (h *Handler) handleSwitchButton(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	id := i.MessageComponentData().CustomID
	if !strings.HasPrefix(id, switchButtonPrefix) {
		return false
	}
	agent := strings.TrimPrefix(id, switchButtonPrefix)
	text, err := h.switchModel(i.ChannelID, agent, "", false)
	if err != nil {
		h.respondToComponent(s, i, err.Error())
		return true
	}
	h.respondWith(s, i, &discordgo.MessageSend{Content: "-# " + text, Components: h.effortOnly(i.ChannelID, agent)})
	return true
}

// usageLines renders known usage, one agent per line.
func (h *Handler) usageLines() string {
	var sb strings.Builder
	for _, p := range h.router.GetProviders() {
		limits, at := h.usage.get(p.Name())
		if len(limits) == 0 {
			continue
		}
		fmt.Fprintf(&sb, "- %s: %s — %s\n", agentLabel(p.Name()), formatLimitsLong(limits), relativeTime(at))
	}
	return sb.String()
}

// sendUsage re-reads every agent's usage and shows it (!usage).
func (h *Handler) sendUsage(s *discordgo.Session, channelID string) {
	s.ChannelTyping(channelID)
	h.refreshAllUsage(s)
	lines := h.usageLines()
	if lines == "" {
		s.ChannelMessageSend(channelID, "-# "+i18n.T("No agent reports its usage."))
		return
	}
	s.ChannelMessageSend(channelID, i18n.T("**Usage**")+"\n"+lines+
		"-# "+i18n.T("Also shown in the bot status and under every reply (updated every 5 minutes)."))
}
