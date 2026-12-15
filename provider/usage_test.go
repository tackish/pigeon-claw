package provider

import (
	"testing"
	"time"
)

func TestParseClaudeUsage(t *testing.T) {
	seoul, _ := time.LoadLocation("Asia/Seoul")
	now := time.Date(2030, 12, 8, 18, 0, 0, 0, seoul)
	text := "You are currently using your subscription to power your Claude Code usage\n\n" +
		"Current session: 12% used · resets 11pm (Asia/Seoul)\n" +
		"Current week (all models): 84% used · resets Jan 9 at 9am (Asia/Seoul)\n" +
		"Current week (Fable): 5% used · resets Jan 9 at 9:30am (Asia/Seoul)\n\n" +
		"Last 24h · 10 requests · 1 sessions\n"
	got := parseClaudeUsage(text, now)
	if len(got) != 3 {
		t.Fatalf("got %d windows: %+v", len(got), got)
	}
	if got[0].Window != "5h" || got[0].UsedPercent != 12 || !got[0].ResetsAt.Equal(time.Date(2030, 12, 8, 23, 0, 0, 0, seoul)) {
		t.Errorf("session window: %+v", got[0])
	}
	var week, fable RateLimit
	for _, l := range got[1:] {
		if l.Scope == "" {
			week = l
		} else {
			fable = l
		}
	}
	if week.Window != "7d" || week.UsedPercent != 84 || !week.ResetsAt.Equal(time.Date(2031, 1, 9, 9, 0, 0, 0, seoul)) {
		t.Errorf("week window: %+v", week)
	}
	if fable.Scope != "Fable" || fable.UsedPercent != 5 || fable.ResetsAt.Minute() != 30 {
		t.Errorf("Fable window: %+v", fable)
	}
}

// Newer CLIs put more between "used" and "resets" ("day 4 of 7"), and the
// session line may be missing.
func TestParseClaudeUsageWithExtraParts(t *testing.T) {
	seoul, _ := time.LoadLocation("Asia/Seoul")
	now := time.Date(2030, 12, 14, 18, 0, 0, 0, seoul)
	text := "Current week (all models): 61% used · day 4 of 7 · resets Dec 18 at 9am (Asia/Seoul)\n" +
		"Current week (Fable): 0% used · resets Dec 18 at 9am (Asia/Seoul)\n"
	got := parseClaudeUsage(text, now)
	if len(got) != 2 {
		t.Fatalf("got %d windows: %+v", len(got), got)
	}
	for _, l := range got {
		if l.Scope == "" && (l.UsedPercent != 61 || !l.ResetsAt.Equal(time.Date(2030, 12, 18, 9, 0, 0, 0, seoul))) {
			t.Errorf("week window: %+v", l)
		}
	}
}

func TestResetTextRollsIntoNextYear(t *testing.T) {
	now := time.Date(2030, 12, 30, 12, 0, 0, 0, time.UTC)
	if got := parseResetText("Jan 2 at 9am (UTC)", now); got.Year() != 2031 {
		t.Fatalf("got %v", got)
	}
}

func TestPastResetsAreZeroed(t *testing.T) {
	now := time.Unix(1800000000, 0)
	got := pastResets([]RateLimit{
		{Window: "5h", UsedPercent: 80, ResetsAt: now.Add(-time.Minute)},
		{Window: "7d", UsedPercent: 40, ResetsAt: now.Add(time.Hour)},
	}, now)
	if got[0].UsedPercent != 0 || got[1].UsedPercent != 40 {
		t.Fatalf("got %+v", got)
	}
}

func TestTomlTopLevelModel(t *testing.T) {
	data := "# comment\nmodel = \"gpt-test\"\nmodel_reasoning_effort = \"high\"\n\n[profiles.fast]\nmodel = \"other\"\n"
	if got := tomlTopLevel(data, "model"); got != "gpt-test" {
		t.Fatalf("got %q", got)
	}
	if got := tomlTopLevel("[profiles.x]\nmodel = \"other\"\n", "model"); got != "" {
		t.Fatalf("a table's model is not the default: %q", got)
	}
}
