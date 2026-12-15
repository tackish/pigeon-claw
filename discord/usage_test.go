package discord

import (
	"testing"

	"github.com/tackish/pigeon-claw/provider"
)

// The member list shows the bot's status up to about 33 characters: the
// short line fits three agents, by name, in that.
func TestStatusLineIsShort(t *testing.T) {
	var u usageTracker
	u.record("claude-cli", []provider.RateLimit{{Window: "5h", UsedPercent: 12}, {Window: "7d", UsedPercent: 83}, {Window: "7d", Scope: "Fable", UsedPercent: 99}}, true)
	u.record("codex-cli", []provider.RateLimit{{Window: "7d", UsedPercent: 96}}, true)
	u.record("antigravity-cli", []provider.RateLimit{{Window: "7d", UsedPercent: 18}}, true)
	got := u.statusLine("codex-cli")
	if got != "Codex 96% Agy 18% Claude 83%" {
		t.Fatalf("got %q", got)
	}
	if n := len([]rune("Claude 100% Codex 100% Agy 100%")); n > 33 {
		t.Errorf("%d characters", n)
	}
	// The footer keeps the long form.
	if long := u.line("codex-cli"); long != "Codex 7d 96% ⚠️ · Antigravity 7d 18% · Claude 5h 12% 7d 83% ⚠️" {
		t.Errorf("footer: %q", long)
	}
}
