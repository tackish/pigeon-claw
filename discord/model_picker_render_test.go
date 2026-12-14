package discord

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/executor"
	"github.com/tackish/pigeon-claw/prompt"
	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/router"
	"github.com/tackish/pigeon-claw/session"
)

// stubAgent is an agent provider that is never run.
type stubAgent struct{ name string }

func (a stubAgent) Name() string         { return a.name }
func (a stubAgent) Model() string        { return "" }
func (a stubAgent) SetModel(string)      {}
func (a stubAgent) SupportsImages() bool { return false }
func (a stubAgent) Send(context.Context, string, []provider.Message, []provider.Tool) (*provider.Response, error) {
	return nil, nil
}
func (a stubAgent) SendWithStatus(context.Context, string, []provider.Message, []provider.Tool, provider.StatusCallback) (*provider.Response, error) {
	return nil, nil
}
func (a stubAgent) SendWithSession(context.Context, provider.SessionRequest) (*provider.Response, error) {
	return nil, nil
}

func TestModelPickerShowsEachAgentsMapping(t *testing.T) {
	store := session.NewStore(50, t.TempDir())
	r := router.New([]provider.Provider{stubAgent{"claude-cli"}, stubAgent{"codex-cli"}}, []string{"claude-cli"},
		store, prompt.NewBuilder("", ""), executor.New(time.Second, 1000), 5, 0)
	h := NewHandler(r, nil, nil, "")

	sess := store.GetOrCreate("c1")
	sess.SetAgentModel("codex-cli", "gpt-test", true)
	sess.SetAgentModel("claude-cli", "claude-sonnet-5-5", true) // last change: back on Claude

	m := h.modelPicker("c1")
	for _, want := range []string{
		"**지금**: **Claude Code** · `claude-sonnet-5-5`",
		"- ▶ Claude Code: `claude-sonnet-5-5`",
		"- Codex: `gpt-test`",
	} {
		if !strings.Contains(m.Content, want) {
			t.Errorf("picker text lacks %q:\n%s", want, m.Content)
		}
	}
	codexMenu := m.Components[1].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if !strings.Contains(codexMenu.Placeholder, "gpt-test") {
		t.Errorf("Codex menu placeholder %q does not show its mapped model", codexMenu.Placeholder)
	}
	for _, o := range codexMenu.Options {
		if o.Default {
			t.Errorf("Codex menu preselects %q although Claude is in use", o.Value)
		}
	}
}

func TestFooterSeparatesModelFromFolderAndSession(t *testing.T) {
	store := session.NewStore(50, t.TempDir())
	r := router.New([]provider.Provider{stubAgent{"claude-cli"}, stubAgent{"codex-cli"}}, []string{"claude-cli"},
		store, prompt.NewBuilder("", ""), executor.New(time.Second, 1000), 5, 0)
	h := NewHandler(r, nil, nil, "")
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
	store := session.NewStore(50, t.TempDir())
	r := router.New([]provider.Provider{stubAgent{"claude-cli"}, stubAgent{"codex-cli"}, stubAgent{"antigravity-cli"}},
		[]string{"claude-cli"}, store, prompt.NewBuilder("", ""), executor.New(time.Second, 1000), 5, 0)
	h := NewHandler(r, nil, nil, "")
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
