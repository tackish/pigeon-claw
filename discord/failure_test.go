package discord

import (
	"errors"
	"fmt"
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

func TestFailureReplyGivesTheReasonAndTheWaysOn(t *testing.T) {
	r := router.New([]provider.Provider{stubAgent{"claude-cli"}, stubAgent{"codex-cli"}},
		[]string{"claude-cli"}, session.NewStore(50, t.TempDir()), prompt.NewBuilder("", ""), executor.New(time.Second, 1000), 5, 0)
	h := NewHandler(r, nil, nil, "")

	err := fmt.Errorf("codex-cli: %w", fmt.Errorf("%w: You've hit your usage limit.\nTry again at 8:55 PM", provider.ErrRunFailed))
	text, rows := h.failureReply([]router.Failure{{Agent: "codex-cli", Err: err}})
	if !strings.HasPrefix(text, "⚠️ **Codex** 응답 실패 — You've hit your usage limit. Try again at 8:55 PM\n") {
		t.Fatalf("text = %q", text)
	}
	if len(rows) != 1 {
		t.Fatalf("want one row of buttons, got %d", len(rows))
	}
	var ids []string
	for _, b := range rows[0].(discordgo.ActionsRow).Components {
		ids = append(ids, b.(discordgo.Button).CustomID)
	}
	if got := strings.Join(ids, " "); got != "switch:claude-cli handoff:claude-cli" {
		t.Fatalf("buttons = %s", got)
	}

	// A whole chain failed: every reason, and no single way on to offer.
	text, rows = h.failureReply([]router.Failure{{Agent: "claude-cli", Err: errors.New("a")}, {Agent: "ollama", Err: errors.New("b")}})
	if !strings.Contains(text, "**Claude Code** 응답 실패 — a") || !strings.Contains(text, "**Ollama** 응답 실패 — b") || rows != nil {
		t.Fatalf("text = %q, rows = %v", text, rows)
	}
}
