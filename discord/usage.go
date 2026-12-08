package discord

import (
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/router"
)

// limitWarnPercent is the usage at which a reply suggests switching to
// another agent before this one runs out.
const limitWarnPercent = 80

// switchButtonPrefix marks a "switch agent" button: "switch:codex-cli".
const switchButtonPrefix = "switch:"

// usageTracker keeps the latest subscription usage each agent reported.
// It feeds the bot's Discord status, so the numbers are always on screen
// without asking.
type usageTracker struct {
	mu       sync.Mutex
	byAgent  map[string]agentUsage
	presence string // last status text sent, to skip no-op updates
}

type agentUsage struct {
	limits []provider.RateLimit
	at     time.Time
}

func (u *usageTracker) record(agent string, limits []provider.RateLimit) {
	if len(limits) == 0 {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.byAgent == nil {
		u.byAgent = map[string]agentUsage{}
	}
	u.byAgent[agent] = agentUsage{limits: limits, at: time.Now()}
}

func (u *usageTracker) get(agent string) ([]provider.RateLimit, time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	a := u.byAgent[agent]
	return a.limits, a.at
}

// peak is the fullest window an agent last reported (0 if unknown).
func (u *usageTracker) peak(agent string) float64 {
	limits, _ := u.get(agent)
	max := 0.0
	for _, l := range limits {
		if l.UsedPercent > max {
			max = l.UsedPercent
		}
	}
	return max
}

// presenceText renders every agent's usage on one line for the bot's
// status, e.g. "Claude 7d 91% · Codex 30d 17%".
func (u *usageTracker) presenceText() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	agents := make([]string, 0, len(u.byAgent))
	for a := range u.byAgent {
		agents = append(agents, a)
	}
	sort.Strings(agents)
	var parts []string
	for _, a := range agents {
		parts = append(parts, shortAgentLabel(a)+" "+formatLimitsShort(u.byAgent[a].limits))
	}
	return strings.Join(parts, " · ")
}

// shortAgentLabel drops the product suffix so the status line stays short.
func shortAgentLabel(name string) string {
	return strings.TrimSuffix(strings.TrimSuffix(agentLabel(name), " Code"), " CLI")
}

// formatLimitsShort: "5h 12% 7d 91%".
func formatLimitsShort(limits []provider.RateLimit) string {
	parts := make([]string, 0, len(limits))
	for _, l := range limits {
		parts = append(parts, fmt.Sprintf("%s %.0f%%", l.Window, l.UsedPercent))
	}
	return strings.Join(parts, " ")
}

// formatLimitsLong: "7d 91% 사용 (리셋 12/14 09:00)".
func formatLimitsLong(limits []provider.RateLimit) string {
	parts := make([]string, 0, len(limits))
	for _, l := range limits {
		p := fmt.Sprintf("%s %.0f%% 사용", l.Window, l.UsedPercent)
		if !l.ResetsAt.IsZero() {
			p += " (리셋 " + l.ResetsAt.Local().Format("01/02 15:04") + ")"
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, ", ")
}

// updatePresence puts every agent's usage in the bot's Discord status.
func (h *Handler) updatePresence(s *discordgo.Session) {
	text := h.usage.presenceText()
	h.usage.mu.Lock()
	same := text == h.usage.presence
	h.usage.presence = text
	h.usage.mu.Unlock()
	if same || text == "" {
		return
	}
	if err := s.UpdateCustomStatus(text); err != nil {
		slog.Warn("failed to update bot status", "error", err)
	}
}

// sendSummary posts a reply's closing line with the agent's usage. Past
// limitWarnPercent it adds a button that moves the channel to the agent
// with the most room left — one click, and the conversation carries over.
func (h *Handler) sendSummary(s *discordgo.Session, channelID string, result *router.HandleResult, summary string) {
	if result.Provider != "" && len(result.Limits) > 0 {
		h.usage.record(result.Provider, result.Limits)
		h.updatePresence(s)
	}

	limits, _ := h.usage.get(result.Provider)
	if len(limits) > 0 {
		summary += " | 한도 " + formatLimitsShort(limits)
	}

	var rows []discordgo.MessageComponent
	if peak := h.usage.peak(result.Provider); peak >= limitWarnPercent {
		summary += fmt.Sprintf("\n-# ⚠️ %s 한도: %s", agentLabel(result.Provider), formatLimitsLong(limits))
		if alt := h.alternativeAgent(result.Provider); alt != "" {
			rows = append(rows, discordgo.ActionsRow{Components: []discordgo.MessageComponent{
				discordgo.Button{
					Label:    agentLabel(alt) + "로 인계",
					Style:    discordgo.PrimaryButton,
					CustomID: handoffButtonPrefix + alt,
				},
				discordgo.Button{
					Label:    agentLabel(alt) + "로 전환만",
					Style:    discordgo.SecondaryButton,
					CustomID: switchButtonPrefix + alt,
				},
			}})
		}
	}

	if _, err := s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
		Content:    summary,
		Components: rows,
	}); err != nil {
		slog.Warn("failed to send summary", "error", err)
	}
}

// alternativeAgent picks the agent (other than current) with the most
// usage left, preferring ones whose usage is known to be low.
func (h *Handler) alternativeAgent(current string) string {
	best, bestPeak := "", 101.0
	for _, p := range h.router.GetProviders() {
		if p.Name() == current || !isAgent(p) {
			continue
		}
		if peak := h.usage.peak(p.Name()); peak < bestPeak && peak < limitWarnPercent {
			best, bestPeak = p.Name(), peak
		}
	}
	return best
}

// handleSwitchButton applies a "switch agent" button. Returns false when
// the interaction is not one.
func (h *Handler) handleSwitchButton(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	id := i.MessageComponentData().CustomID
	if !strings.HasPrefix(id, switchButtonPrefix) {
		return false
	}
	agent := strings.TrimPrefix(id, switchButtonPrefix)
	if h.needsSessionChoice(i.ChannelID, agent) {
		h.respondWith(s, i, h.sessionChoice(i.ChannelID, modeSwitch, agent, "-"))
		return true
	}
	text, err := h.switchModel(i.ChannelID, agent, "", false)
	if err != nil {
		h.respondToComponent(s, i, err.Error())
		return true
	}
	h.respondToComponent(s, i, text)
	return true
}

// usageLines renders known usage for !status.
func (h *Handler) usageLines() string {
	var sb strings.Builder
	for _, p := range h.router.GetProviders() {
		limits, at := h.usage.get(p.Name())
		if len(limits) == 0 {
			continue
		}
		fmt.Fprintf(&sb, "- %s: %s — %s 기준\n", agentLabel(p.Name()), formatLimitsLong(limits),
			time.Since(at).Truncate(time.Minute).String()+" 전")
	}
	return sb.String()
}
