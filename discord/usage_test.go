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

// The bot's one status says which machine's usage it shows, and fits the
// member list: tighter forms, then fewer agents, when the roomy one
// doesn't.
func TestStatusFitsTheMemberList(t *testing.T) {
	parts := func(used ...float64) []statusPart {
		var out []statusPart
		for i, a := range []string{"claude-cli", "codex-cli", "antigravity-cli"}[:len(used)] {
			out = append(out, statusPart{a, used[i]})
		}
		return out
	}
	for _, c := range []struct {
		mark  string
		parts []statusPart
		want  string
	}{
		{"🍎", parts(54, 0), "🍎 Claude 54% Codex 0%"},
		{"🍎", parts(54, 0, 0), "🍎 Claude54% Codex0% Agy0%"},
		{"🪟", parts(54, 12, 45), "🪟 Claude54% Codex12% Agy45%"},
		{"🪟", parts(100, 100, 100), "🪟 Cl100% Cx100% Ag100%"},
		{"🍎", parts(7), "🍎 Claude 7%"},
		{"", parts(54, 12, 45), "Claude 54% Codex 12% Agy 45%"},
		{"🍎", nil, ""},
	} {
		got := fitStatus(c.mark, c.parts)
		if got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
		if cells(got) > statusWidth {
			t.Errorf("%q takes %d cells", got, cells(got))
		}
	}
	if hostMark("darwin") != "🍎" || hostMark("windows") != "🪟" || hostMark("plan9") != "" {
		t.Error("marks")
	}
}
