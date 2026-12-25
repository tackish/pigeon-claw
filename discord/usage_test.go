package discord

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/provider"
)

// The footer and the channel topic name every agent with its windows,
// the channel's default agent first.
func TestUsageLine(t *testing.T) {
	var u usageTracker
	u.record("claude-cli", []provider.RateLimit{{Window: "5h", UsedPercent: 12}, {Window: "7d", UsedPercent: 83}, {Window: "7d", Scope: "Fable", UsedPercent: 99}}, true)
	u.record("codex-cli", []provider.RateLimit{{Window: "7d", UsedPercent: 96}}, true)
	u.record("antigravity-cli", []provider.RateLimit{{Window: "7d", UsedPercent: 18}}, true)
	if long := u.line("codex-cli"); long != "Codex 7d 96% ⚠️ · Antigravity 7d 18% · Claude 5h 12% 7d 83% ⚠️" {
		t.Errorf("footer: %q", long)
	}
}

// Each machine writes its own channels' topics, marked with which machine
// it is: one bot can run on a Mac and a Windows PC at once.
func TestTopicLine(t *testing.T) {
	at := time.Date(2026, 12, 25, 15, 4, 0, 0, time.Local)
	for _, c := range []struct {
		mark, usage string
		load        sysLoad
		want        string
	}{
		{"🍎", "Claude 5h 12% · Codex 7d 3%", sysLoad{23.4, 5}, "🍎 Claude 5h 12% · Codex 7d 3% · CPU 23% GPU 5% · 15:04 기준"},
		{"🪟", "Claude 5h 12%", sysLoad{40, -1}, "🪟 Claude 5h 12% · CPU 40% · 15:04 기준"},
		{"🪟", "", sysLoad{-1, -1}, "🪟 15:04 기준"},
		{"", "Codex 7d 3%", sysLoad{1, 2}, "Codex 7d 3% · CPU 1% GPU 2% · 15:04 기준"},
	} {
		if got := topicLine(c.mark, c.usage, c.load, at); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
	if hostMark("darwin") != "🍎" || hostMark("windows") != "🪟" || hostMark("plan9") != "" {
		t.Error("marks")
	}
}

// Only the channels this machine answers in get a topic: mention-only
// channels can be shared with the bot on another machine, and with no
// channel list it would be every channel the bot sees.
func TestTopicChannels(t *testing.T) {
	h := NewHandler(nil, []string{"b", "a"}, []string{"shared"})
	if got := strings.Join(h.topicChannels(), ","); got != "a,b" {
		t.Errorf("got %q", got)
	}
	if got := NewHandler(nil, nil, []string{"shared"}).topicChannels(); len(got) != 0 {
		t.Errorf("mention-only: %q", got)
	}
	if got := NewHandler(nil, nil, nil).topicChannels(); len(got) != 0 {
		t.Errorf("no list: %q", got)
	}
}

func TestSysLoadReadings(t *testing.T) {
	top := "Processes: 600 total\nCPU usage: 3.10% user, 6.90% sys, 90.0% idle \nProcesses: 601 total\nCPU usage: 8.73% user, 1.78% sys, 89.48% idle \n"
	if got := parseTopCPU(top); got < 10.51 || got > 10.53 {
		t.Errorf("top: %v", got)
	}
	if parseTopCPU("nothing") != -1 {
		t.Error("top without a sample")
	}
	ioreg := `"PerformanceStatistics" = {"Renderer Utilization %"=40,"Device Utilization %"=12}
"PerformanceStatistics" = {"Device Utilization %"=31}`
	if got := parseIORegGPU(ioreg); got != 31 {
		t.Errorf("ioreg: %v", got)
	}
	if parseIORegGPU("") != -1 {
		t.Error("ioreg without a GPU")
	}
	if got := cpuFromTimes(75, 100, 0); got != 25 {
		t.Errorf("windows: %v", got)
	}
	if cpuFromTimes(0, 0, 0) != -1 {
		t.Error("windows without time passing")
	}
}

// !status says how the channel's topic went, in Discord's words when it
// failed, so a missing permission shows without reading the log.
func TestTopicStatus(t *testing.T) {
	h := NewHandler(nil, []string{"a"}, nil)
	if h.topicStatus("a") != "" {
		t.Error("nothing tried yet")
	}
	denied := &discordgo.RESTError{
		Response: &http.Response{StatusCode: 403, Status: "403 Forbidden"},
		Message:  &discordgo.APIErrorMessage{Code: 50013, Message: "Missing Permissions"},
	}
	h.recordTopic("a", denied)
	if got := h.topicStatus("a"); got != "채널 주제: 못 바꿈 (방금) — 403 Missing Permissions (50013)" {
		t.Errorf("failed: %q", got)
	}
	h.recordTopic("a", nil)
	if got := h.topicStatus("a"); got != "채널 주제: 방금 갱신" {
		t.Errorf("set: %q", got)
	}
}
