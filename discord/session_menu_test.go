package discord

import (
	"strconv"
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

// savedSessions is an agent with n saved sessions, the newest age old.
type savedSessions struct {
	stubAgent
	n   int
	age time.Duration
}

func (a savedSessions) ListSessions(limit int) ([]provider.SessionInfo, error) {
	var out []provider.SessionInfo
	for i := 0; i < a.n && i < limit; i++ {
		out = append(out, provider.SessionInfo{ID: a.name + strconv.Itoa(i), Title: "t",
			Updated: time.Now().Add(-a.age - time.Duration(i)*time.Minute)})
	}
	return out, nil
}

func sessionMenuHandler(t *testing.T, ps ...provider.Provider) *Handler {
	t.Helper()
	r := router.New(ps, []string{ps[0].Name()}, session.NewStore(50, t.TempDir()),
		prompt.NewBuilder("", ""), executor.New(time.Second, 1000), 5, 0)
	return NewHandler(r, nil, nil, "")
}

// sessionRow is the picker's last menu.
func sessionRow(t *testing.T, h *Handler) discordgo.SelectMenu {
	t.Helper()
	rows := h.modelPicker("ch").Components
	if len(rows) > 5 {
		t.Fatalf("%d rows, Discord takes at most 5", len(rows))
	}
	return rows[len(rows)-1].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
}

func TestModelMenuEndsWithTheAgentsSessions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h := sessionMenuHandler(t,
		savedSessions{stubAgent{"claude-cli"}, 100, 0},
		savedSessions{stubAgent{"codex-cli"}, 100, 48 * time.Hour})

	menu := sessionRow(t, h)
	if menu.CustomID != "session:claude-cli" || len(menu.Options) != maxMenuOptions {
		t.Fatalf("%s with %d options", menu.CustomID, len(menu.Options))
	}
	if menu.Options[0].Value != newSessionValue || menu.Options[1].Value != newInFolderValue {
		t.Fatalf("new sessions come first, got %+v", menu.Options[:2])
	}

	// Picking a Codex model switches at once and turns the menu to Codex.
	if _, err := h.switchModel("ch", "codex-cli", "", false); err != nil {
		t.Fatal(err)
	}
	if h.router.AgentFor("ch") != "codex-cli" {
		t.Fatal("the switch waits for something")
	}
	menu = sessionRow(t, h)
	if menu.CustomID != "session:codex-cli" || menu.Options[2].Value != "codex-cli0" {
		t.Fatalf("menu = %s, %+v", menu.CustomID, menu.Options[2])
	}

	// An older session stays in the menu, selected, once it is in use.
	if text := h.applySession("ch", "codex-cli", "codex-cli50"); !strings.Contains(text, "이어갑니다") {
		t.Fatal(text)
	}
	menu = sessionRow(t, h)
	if o := menu.Options[2]; o.Value != "codex-cli50" || !o.Default {
		t.Fatalf("session in use = %+v", o)
	}

	h.applySession("ch", "codex-cli", newInFolderValue)
	if _, has := h.router.GetSessions().GetOrCreate("ch").NativeSession("codex-cli"); has {
		t.Fatal("a new session was picked, but the old one is still attached")
	}
	// Already in its own folder: one kind of new session is enough.
	if o := sessionRow(t, h).Options; o[1].Value == newInFolderValue {
		t.Fatalf("options = %+v", o[:2])
	}
}

func TestRemovedCommandsAreGone(t *testing.T) {
	for _, c := range slashCommands {
		if removedCommands["!"+c.Name] != "" || c.Name == "antigravity" {
			t.Errorf("/%s is still registered", c.Name)
		}
		if c.Name == "model" && len(c.Options) > 0 {
			t.Error("/model still takes an argument")
		}
	}
}
