package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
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

// Usage asks Codex for the account's current rate limits, without a model
// turn. When it can't be asked, what its newest session file recorded is
// used — that is as old as the last turn, and misses an early reset.
func (c *CodexCLI) Usage(ctx context.Context) ([]RateLimit, error) {
	limits, err := askCodexLimits(ctx, FindCodexBin())
	if err == nil {
		return limits, nil
	}
	slog.Warn("asking codex for its usage failed, using its last recorded one", "error", err)
	return recordedCodexLimits(ctx)
}

// askCodexLimits reads the rate limits through a one-off `codex app-server`
// on stdio. The long-lived server is left alone: it may not be running, and
// it can hold an older login.
func askCodexLimits(ctx context.Context, bin string) ([]RateLimit, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "app-server")
	cmd.Dir = agentWorkDir()
	cmd.Env = agentEnv()
	cmd.WaitDelay = 2 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("codex app-server: %w", err)
	}
	defer func() {
		cancel() // it serves until it is stopped
		cmd.Wait()
	}()

	const initID, limitsID = 1, 2
	send := json.NewEncoder(stdin)
	if err := send.Encode(map[string]any{"id": initID, "method": "initialize", "params": map[string]any{
		"clientInfo": map[string]any{"name": "pigeon-claw", "title": "pigeon-claw", "version": "1"},
	}}); err != nil {
		return nil, fmt.Errorf("codex app-server: %w", err)
	}
	replies := json.NewDecoder(stdout)
	for {
		var m struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := replies.Decode(&m); err != nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return nil, fmt.Errorf("codex app-server: %w", err)
		}
		if m.Method != "" {
			continue // a notification or a request of its own
		}
		if m.Error != nil {
			return nil, fmt.Errorf("codex app-server: %s", m.Error.Message)
		}
		switch m.ID {
		case initID:
			if err := send.Encode(map[string]any{"method": "initialized"}); err != nil {
				return nil, fmt.Errorf("codex app-server: %w", err)
			}
			if err := send.Encode(map[string]any{"id": limitsID, "method": "account/rateLimits/read"}); err != nil {
				return nil, fmt.Errorf("codex app-server: %w", err)
			}
		case limitsID:
			limits, err := parseCodexAccountLimits(m.Result)
			if err != nil {
				return nil, err
			}
			return limits, nil
		}
	}
}

// parseCodexAccountLimits reads an account/rateLimits/read result.
func parseCodexAccountLimits(raw json.RawMessage) ([]RateLimit, error) {
	type window struct {
		UsedPercent   float64 `json:"usedPercent"`
		WindowMinutes int     `json:"windowDurationMins"`
		ResetsAt      int64   `json:"resetsAt"`
	}
	var res struct {
		RateLimits struct {
			Primary   *window `json:"primary"`
			Secondary *window `json:"secondary"`
		} `json:"rateLimits"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("codex rate limits: %w", err)
	}
	var out []RateLimit
	for _, w := range []*window{res.RateLimits.Primary, res.RateLimits.Secondary} {
		if w == nil {
			continue
		}
		l := RateLimit{Window: windowLabel(w.WindowMinutes), UsedPercent: w.UsedPercent}
		if w.ResetsAt > 0 {
			l.ResetsAt = time.Unix(w.ResetsAt, 0)
		}
		out = append(out, l)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("codex rate limits: none reported")
	}
	return sortedLimitsSlice(out), nil
}

// recordedCodexLimits reads the rate limits in Codex's newest session file;
// Codex records them with every turn, from any client.
func recordedCodexLimits(ctx context.Context) ([]RateLimit, error) {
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
