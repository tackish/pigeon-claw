package discord

import (
	"context"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/prompt"
	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/router"
	"github.com/tackish/pigeon-claw/session"
)

// stubAgent is an agent provider that is never run.
type stubAgent struct{ name string }

func (a stubAgent) Name() string    { return a.name }
func (a stubAgent) Model() string   { return "" }
func (a stubAgent) SetModel(string) {}
func (a stubAgent) SendWithSession(context.Context, provider.SessionRequest) (*provider.Response, error) {
	return nil, nil
}

// thinkingAgent is an agent whose models have thinking levels.
type thinkingAgent struct {
	stubAgent
	levels map[string][]string
}

func (a thinkingAgent) Efforts(_ context.Context, model string) ([]string, bool) {
	l, ok := a.levels[model]
	return l, ok
}
func (a thinkingAgent) DefaultEffort(string) string { return "medium" }

func pickerMenu(t *testing.T, m *discordgo.MessageSend, id string) (discordgo.SelectMenu, bool) {
	t.Helper()
	for _, row := range m.Components {
		if menu, ok := row.(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu); ok && menu.CustomID == id {
			return menu, true
		}
	}
	return discordgo.SelectMenu{}, false
}

func selected(menu discordgo.SelectMenu) (values []string) {
	for _, o := range menu.Options {
		if o.Default {
			values = append(values, o.Value)
		}
	}
	return values
}

func TestModelPickerShowsOnlyTheAgentInUse(t *testing.T) {
	h := sessionMenuHandler(t, stubAgent{"claude-cli"}, stubAgent{"codex-cli"})
	sess := h.router.GetSessions().GetOrCreate("ch")
	sess.SetAgentModel("codex-cli", "gpt-test", true)
	sess.SetAgentModel("claude-cli", "claude-sonnet-5-5", true) // last change: back on Claude
	h.usage.record("codex-cli", []provider.RateLimit{{Window: "7d", UsedPercent: 12}}, true)

	m := h.modelPicker("ch")
	for _, want := range []string{"✅ 이 채널은 Claude Code가 답합니다", "🤖 `claude-sonnet-5-5`", "🟢 대기 중", "다른 에이전트: Codex 7d 12%"} {
		if !strings.Contains(m.Content, want) {
			t.Errorf("picker text lacks %q:\n%s", want, m.Content)
		}
	}
	// One button is lit: the agent in use.
	buttons := m.Components[0].(discordgo.ActionsRow).Components
	if len(buttons) != 2 {
		t.Fatalf("%d agent buttons, want 2", len(buttons))
	}
	for _, c := range buttons {
		b := c.(discordgo.Button)
		if lit := b.Style == discordgo.SuccessButton; lit != (b.CustomID == "agent:claude-cli") {
			t.Errorf("button %s: lit = %v", b.CustomID, lit)
		}
	}
	menu, ok := pickerMenu(t, m, "model:claude-cli")
	if got := selected(menu); !ok || len(got) != 1 || got[0] != "claude-sonnet-5-5" {
		t.Errorf("model menu selects %v", got)
	}
	if _, ok := pickerMenu(t, m, "model:codex-cli"); ok {
		t.Error("the other agent's model menu is still there")
	}
	if got := effortRows(t, m); got != "" {
		t.Errorf("an agent without thinking levels offers %s", got)
	}
}

// effortRows sketches the thinking-level toggle, a line per row: the lit
// step in brackets, "*" marking it as the default rather than a pick.
func effortRows(t *testing.T, m *discordgo.MessageSend) string {
	t.Helper()
	if len(m.Components) > 5 {
		t.Fatalf("%d rows, Discord takes at most 5", len(m.Components))
	}
	var lines []string
	for _, row := range m.Components {
		var steps []string
		for _, c := range row.(discordgo.ActionsRow).Components {
			b, ok := c.(discordgo.Button)
			if !ok || !strings.HasPrefix(b.CustomID, effortButtonPrefix) {
				continue
			}
			step := b.CustomID[strings.LastIndex(b.CustomID, ":")+1:]
			switch b.Style {
			case discordgo.SuccessButton:
				step = "[" + step + "]"
			case discordgo.PrimaryButton:
				step = "[" + step + "*]"
			}
			steps = append(steps, step)
		}
		if len(steps) > 0 {
			lines = append(lines, strings.Join(steps, " "))
		}
	}
	return strings.Join(lines, "\n")
}

func TestEffortToggle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h := sessionMenuHandler(t, thinkingAgent{stubAgent{"codex-cli"}, map[string][]string{
		"big": {"low", "medium", "high", "xhigh", "max", "ultra"}, "small": {"low", "medium", "high"}, "plain": nil,
	}})
	sess := h.router.GetSessions().GetOrCreate("ch")
	sw := func(model string) string {
		t.Helper()
		text, err := h.switchModel("ch", "codex-cli", model, true)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	press := func(level string) {
		t.Helper()
		if problem := h.toggleEffort("ch", "codex-cli", level); problem != "" {
			t.Fatal(problem)
		}
	}
	shows := func(rows, text string) {
		t.Helper()
		m := h.modelPicker("ch")
		if got := effortRows(t, m); got != rows {
			t.Errorf("toggle:\n%s\nwant:\n%s", got, rows)
		}
		if !strings.Contains(m.Content, text) {
			t.Errorf("text lacks %q:\n%s", text, m.Content)
		}
	}

	sw("big")
	shows("low [medium*] high\nxhigh max ultra", "생각 강도 `CLI 기본값 (medium)` ▰▰▱▱▱▱")
	press("ultra")
	shows("low medium high\nxhigh max [ultra]", "생각 강도 `ultra` ▰▰▰▰▰▰")
	press("ultra") // again: back to the default
	shows("low [medium*] high\nxhigh max ultra", "CLI 기본값 (medium)")

	// A model without that level falls back to its default, and says so.
	press("ultra")
	if text := sw("small"); !strings.Contains(text, "`ultra`") {
		t.Errorf("the switch doesn't say the level was dropped: %q", text)
	}
	shows("low [medium*] high", "▰▰▱")
	if problem := h.toggleEffort("ch", "codex-cli", "ultra"); problem == "" || sess.EffortFor("codex-cli") != "" {
		t.Error("a level the model doesn't have was accepted")
	}
	// One it has stays, also when the model could not be looked up.
	press("high")
	sw("big")
	shows("low medium [high]\nxhigh max ultra", "▰▰▰▱▱▱")
	if sw("unlisted"); sess.EffortFor("codex-cli") != "high" {
		t.Error("the level was dropped without knowing the model")
	}
	sw("plain")
	shows("", "🤖 `plain`")
}

// Codex's persistent mode is a level of the models that have it.
func TestPersistentModeIsALevel(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h := sessionMenuHandler(t, thinkingAgent{stubAgent{"codex-cli"}, map[string][]string{
		"astra": {"low", "medium", "high", "xhigh", "max", "ultra", "persistent"},
	}})
	if _, err := h.switchModel("ch", "codex-cli", "astra", true); err != nil {
		t.Fatal(err)
	}
	if problem := h.toggleEffort("ch", "codex-cli", "persistent"); problem != "" {
		t.Fatal(problem)
	}
	m := h.modelPicker("ch")
	if got, want := effortRows(t, m), "low medium high xhigh\nmax ultra [persistent]"; got != want {
		t.Errorf("steps:\n%s\nwant:\n%s", got, want)
	}
	// It is not a step of depth: no gauge, its own mark.
	if !strings.Contains(m.Content, "⏳ persistent 모드 · 더 깊게 생각하는 단계가 아님") || strings.Contains(m.Content, "▰") {
		t.Errorf("persistent mode shown as depth:\n%s", m.Content)
	}
	if got := setupText("astra", "persistent"); got != "`astra` · ⏳ persistent 모드" {
		t.Errorf("footer: %s", got)
	}
	// The steps of depth gauge without it.
	h.toggleEffort("ch", "codex-cli", "ultra")
	if c := h.modelPicker("ch").Content; !strings.Contains(c, "`ultra` ▰▰▰▰▰▰ ·") {
		t.Errorf("ultra is the deepest step:\n%s", c)
	}
}

// blockingAgent runs until released.
type blockingAgent struct {
	thinkingAgent
	started, release chan struct{}
}

func (a blockingAgent) SendWithSession(_ context.Context, req provider.SessionRequest) (*provider.Response, error) {
	close(a.started)
	<-a.release
	return &provider.Response{Content: "ran on " + req.Effort, SessionID: "s1"}, nil
}

func TestEffortAppliesFromTheNextRequest(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	levels := map[string][]string{"big": {"low", "medium", "high"}}
	a := blockingAgent{thinkingAgent{stubAgent{"codex-cli"}, levels}, make(chan struct{}), make(chan struct{})}
	h := sessionMenuHandler(t, a, stubAgent{"claude-cli"})
	h.switchModel("ch", "codex-cli", "big", true)
	h.toggleEffort("ch", "codex-cli", "low")

	done := make(chan *router.HandleResult)
	go func() { done <- h.router.HandleWithAttachments(context.Background(), "ch", "hi", nil, nil) }()
	<-a.started
	if c := h.modelPicker("ch").Content; !strings.Contains(c, "⏳ 지금 이 설정으로") {
		t.Errorf("running on the current setup:\n%s", c)
	}
	h.toggleEffort("ch", "codex-cli", "high")
	if c := h.modelPicker("ch").Content; !strings.Contains(c, "⏳ 지금 도는 요청은 **Codex** · `big` · 🧠 생각 강도 `low`") {
		t.Errorf("changed while running:\n%s", c)
	}
	close(a.release)
	if res := <-done; res.Text != "ran on low" || res.Effort != "low" {
		t.Errorf("%q, footer says %q", res.Text, res.Effort)
	}
	if c := h.modelPicker("ch").Content; !strings.Contains(c, "🟢") || !strings.Contains(c, "생각 강도 `high`") {
		t.Errorf("after the run:\n%s", c)
	}
}

func TestEffortIsOfferedWhereverTheAgentChanges(t *testing.T) {
	h := sessionMenuHandler(t, stubAgent{"claude-cli"}, thinkingAgent{stubAgent{"codex-cli"}, map[string][]string{"big": {"low", "medium"}}})
	h.switchModel("ch", "codex-cli", "big", true)
	rows := h.effortOnly("ch", "codex-cli")
	if len(rows) != 1 {
		t.Fatalf("%d rows", len(rows))
	}
	if b := rows[0].(discordgo.ActionsRow).Components[0].(discordgo.Button); b.CustomID != "effortonly:codex-cli:low" {
		t.Errorf("button %q", b.CustomID)
	}
	if rows := h.effortOnly("ch", "claude-cli"); len(rows) != 0 {
		t.Errorf("an agent without levels: %v", rows)
	}
}

func TestFooterSeparatesModelFromFolderAndSession(t *testing.T) {
	store := session.NewStore(t.TempDir())
	r := router.New([]provider.Provider{stubAgent{"claude-cli"}, stubAgent{"codex-cli"}},
		store, prompt.NewBuilder(""))
	h := NewHandler(r, nil, nil)
	sess := store.GetOrCreate("c1")
	sess.SetAgentModel("claude-cli", "claude-opus-5-5[1m]", true)
	sess.SetLastDir("/work/a")
	sess.SetNativeSession("claude-cli", "11111111-2222", 0)

	// The CLI reports the base name; the footer shows what the channel set.
	who := h.whoLine("c1", &router.HandleResult{Provider: "claude-cli", Model: "claude-opus-5-5"})
	if who != "🤖 Claude Code · claude-opus-5-5[1m]" {
		t.Errorf("who line: %q", who)
	}
	// A model the channel didn't set is shown as reported.
	if who := h.whoLine("c1", &router.HandleResult{Provider: "codex-cli", Model: "gpt-test"}); who != "🤖 Codex · gpt-test" {
		t.Errorf("who line: %q", who)
	}
	where := h.whereLine("c1", "claude-cli")
	if where != "🧵 세션 11111111… · 📁 /work/a" {
		t.Errorf("where line: %q", where)
	}
	if strings.Contains(where, "claude-opus") || strings.Contains(who, "/work") {
		t.Error("model and folder must stay on their own lines")
	}
}

func TestAlternativePrefersKnownUsage(t *testing.T) {
	store := session.NewStore(t.TempDir())
	r := router.New([]provider.Provider{stubAgent{"claude-cli"}, stubAgent{"codex-cli"}, stubAgent{"antigravity-cli"}},
		store, prompt.NewBuilder(""))
	h := NewHandler(r, nil, nil)
	h.usage.record("claude-cli", []provider.RateLimit{{Window: "7d", UsedPercent: 84}}, true)

	// Nothing known about the others: either is a guess, but offer one.
	if alt := h.alternativeAgent("claude-cli"); alt == "" {
		t.Fatal("no alternative offered")
	}
	h.usage.record("codex-cli", []provider.RateLimit{{Window: "30d", UsedPercent: 25}}, true)
	if alt := h.alternativeAgent("claude-cli"); alt != "codex-cli" {
		t.Fatalf("Codex at 25%% should beat Antigravity with no usage reported, got %q", alt)
	}
	h.usage.record("codex-cli", []provider.RateLimit{{Window: "30d", UsedPercent: 95}}, true)
	if alt := h.alternativeAgent("claude-cli"); alt != "antigravity-cli" {
		t.Fatalf("Codex is nearly out too; fall back to the unknown one, got %q", alt)
	}
}
