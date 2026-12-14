package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Usage asks the claude CLI for the account's usage — `claude -p /usage`
// is answered locally, without a model turn or a session file.
func (c *ClaudeCLI) Usage(ctx context.Context) ([]RateLimit, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, findClaudeBin(), "-p", "/usage", "--output-format", "json", "--no-session-persistence")
	cmd.Dir = agentWorkDir()
	cmd.Env = agentEnv()
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("claude /usage: %w", err)
	}
	var res struct {
		Result string `json:"result"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, fmt.Errorf("claude /usage: %w", err)
	}
	limits := parseClaudeUsage(res.Result, time.Now())
	if len(limits) == 0 {
		return nil, fmt.Errorf("claude /usage: no usage lines in %q", firstLine(res.Result))
	}
	return limits, nil
}

// "Current week (all models): 84% used · day 4 of 7 · resets Jan 9 at 9am (Asia/Seoul)"
// — the parts after "used" come and go between CLI versions, so only the
// "resets" one is looked for.
var claudeUsageLine = regexp.MustCompile(`^Current (session|week)(?: \(([^)]+)\))?: (\d+(?:\.\d+)?)% used(.*)$`)

func parseClaudeUsage(text string, now time.Time) []RateLimit {
	var out []RateLimit
	for _, line := range strings.Split(text, "\n") {
		m := claudeUsageLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		pct, _ := strconv.ParseFloat(m[3], 64)
		var resets string
		for _, part := range strings.Split(m[4], "·") {
			if r, ok := strings.CutPrefix(strings.TrimSpace(part), "resets "); ok {
				resets = r
			}
		}
		l := RateLimit{Window: "7d", UsedPercent: pct, ResetsAt: parseResetText(resets, now)}
		if m[1] == "session" {
			l.Window = "5h"
		}
		if scope := m[2]; scope != "" && scope != "all models" {
			l.Scope = scope
		}
		out = append(out, l)
	}
	return sortedLimitsSlice(out)
}

var resetZone = regexp.MustCompile(`\s*\(([^)]+)\)\s*$`)

// parseResetText reads "Jan 9 at 9am (Asia/Seoul)" or "3:30pm (UTC)";
// zero if it can't.
func parseResetText(s string, now time.Time) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	loc := now.Location()
	if m := resetZone.FindStringSubmatch(s); m != nil {
		if l, err := time.LoadLocation(m[1]); err == nil {
			loc = l
		}
		s = strings.TrimSpace(s[:len(s)-len(m[0])])
	}
	local := now.In(loc)
	for _, layout := range []string{"Jan 2 at 3pm", "Jan 2 at 3:04pm", "Jan 2, 2006 at 3pm", "Jan 2, 2006 at 3:04pm"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			if t.Year() == 0 {
				t = t.AddDate(local.Year(), 0, 0)
				if t.Before(local.Add(-24 * time.Hour)) {
					t = t.AddDate(1, 0, 0)
				}
			}
			return t
		}
	}
	for _, layout := range []string{"3pm", "3:04pm"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			t = time.Date(local.Year(), local.Month(), local.Day(), t.Hour(), t.Minute(), 0, 0, loc)
			if t.Before(local) {
				t = t.AddDate(0, 0, 1)
			}
			return t
		}
	}
	return time.Time{}
}

// Usage reads the rate limits Codex recorded in its newest session file —
// Codex reports them with every turn, from any client.
func (c *CodexCLI) Usage(ctx context.Context) ([]RateLimit, error) {
	home, _ := os.UserHomeDir()
	files, err := filepath.Glob(filepath.Join(home, ".codex", "sessions", "*", "*", "*", "rollout-*.jsonl"))
	if err != nil {
		return nil, err
	}
	for i, f := range newestFirst(files) {
		if i >= 20 || ctx.Err() != nil {
			break
		}
		head, tail, err := readHeadTail(f.path)
		if err != nil {
			continue
		}
		if tail == nil {
			tail = head
		}
		if limits := parseCodexLimits(tail); len(limits) > 0 {
			return pastResets(limits, time.Now()), nil
		}
	}
	return nil, fmt.Errorf("no Codex usage recorded yet")
}

// pastResets zeroes windows that have reset since they were recorded.
func pastResets(limits []RateLimit, now time.Time) []RateLimit {
	out := make([]RateLimit, len(limits))
	for i, l := range limits {
		if !l.ResetsAt.IsZero() && l.ResetsAt.Before(now) {
			l.UsedPercent, l.ResetsAt = 0, time.Time{}
		}
		out[i] = l
	}
	return out
}
