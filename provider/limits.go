package provider

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// claudeWindows names Claude's usage windows the way the UI shows them.
var claudeWindows = map[string]string{
	"five_hour":        "5h",
	"seven_day":        "7d",
	"seven_day_opus":   "7d opus",
	"seven_day_sonnet": "7d sonnet",
}

// parseClaudeRateLimit reads a stream-json rate_limit_event's
// rate_limit_info. Every window the CLI reports is taken (unifiedWindows),
// falling back to the single top-level window.
func parseClaudeRateLimit(raw json.RawMessage) []RateLimit {
	if len(raw) == 0 {
		return nil
	}
	type window struct {
		Utilization *float64 `json:"utilization"`
		ResetsAt    int64    `json:"resetsAt"`
	}
	var info struct {
		window
		Type    string            `json:"rateLimitType"`
		Windows map[string]window `json:"unifiedWindows"`
	}
	if json.Unmarshal(raw, &info) != nil {
		return nil
	}
	conv := func(name string, w window) (RateLimit, bool) {
		if w.Utilization == nil {
			return RateLimit{}, false
		}
		label := claudeWindows[name]
		if label == "" {
			label = name
		}
		l := RateLimit{Window: label, UsedPercent: *w.Utilization * 100}
		if w.ResetsAt > 0 {
			l.ResetsAt = time.Unix(w.ResetsAt, 0)
		}
		return l, true
	}
	var out []RateLimit
	for name, w := range info.Windows {
		if l, ok := conv(name, w); ok {
			out = append(out, l)
		}
	}
	if len(out) == 0 && info.Type != "" {
		if l, ok := conv(info.Type, info.window); ok {
			out = append(out, l)
		}
	}
	return sortedLimitsSlice(out)
}

func sortedLimits(m map[string]RateLimit) []RateLimit {
	out := make([]RateLimit, 0, len(m))
	for _, l := range m {
		out = append(out, l)
	}
	return sortedLimitsSlice(out)
}

// sortedLimitsSlice orders windows shortest first, so "5h" reads before
// "7d".
func sortedLimitsSlice(ls []RateLimit) []RateLimit {
	sort.Slice(ls, func(i, j int) bool { return windowLen(ls[i].Window) < windowLen(ls[j].Window) })
	if len(ls) == 0 {
		return nil
	}
	return ls
}

func windowLen(w string) int {
	n, unit := 0, ""
	fmt.Sscanf(w, "%d%s", &n, &unit)
	switch {
	case strings.HasPrefix(unit, "h"):
		return n * 60
	case strings.HasPrefix(unit, "d"):
		return n * 1440
	}
	return 1 << 30
}

// windowLabel names a Codex window from its length in minutes.
func windowLabel(minutes int) string {
	switch {
	case minutes <= 0:
		return "?"
	case minutes%1440 == 0:
		return fmt.Sprintf("%dd", minutes/1440)
	case minutes%60 == 0:
		return fmt.Sprintf("%dh", minutes/60)
	}
	return fmt.Sprintf("%dm", minutes)
}

// codexLimits reads the latest rate limits Codex recorded for a thread.
// `codex exec --json` does not stream them, but the session's rollout file
// holds a token_count event with them after every turn.
func codexLimits(threadID string) []RateLimit {
	if threadID == "" {
		return nil
	}
	home, _ := os.UserHomeDir()
	matches, _ := filepath.Glob(filepath.Join(home, ".codex", "sessions", "*", "*", "*", "rollout-*-"+threadID+".jsonl"))
	if len(matches) == 0 {
		return nil
	}
	head, tail, err := readHeadTail(matches[0])
	if err != nil {
		return nil
	}
	data := tail
	if data == nil {
		data = head
	}
	return parseCodexLimits(data)
}

func parseCodexLimits(data []byte) []RateLimit {
	type window struct {
		UsedPercent   float64 `json:"used_percent"`
		WindowMinutes int     `json:"window_minutes"`
		ResetsAt      int64   `json:"resets_at"`
	}
	var last []RateLimit
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.Contains(line, `"token_count"`) || !strings.Contains(line, `"rate_limits"`) {
			continue
		}
		var ev struct {
			Payload struct {
				RateLimits struct {
					Primary   *window `json:"primary"`
					Secondary *window `json:"secondary"`
				} `json:"rate_limits"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		var ls []RateLimit
		for _, w := range []*window{ev.Payload.RateLimits.Primary, ev.Payload.RateLimits.Secondary} {
			if w == nil {
				continue
			}
			l := RateLimit{Window: windowLabel(w.WindowMinutes), UsedPercent: w.UsedPercent}
			if w.ResetsAt > 0 {
				l.ResetsAt = time.Unix(w.ResetsAt, 0)
			}
			ls = append(ls, l)
		}
		if len(ls) > 0 {
			last = ls
		}
	}
	return sortedLimitsSlice(last)
}
