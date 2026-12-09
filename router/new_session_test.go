package router

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// !new: the channel starts over on a new session in the agent's folder
// under ~/pigeon-claw-sessions, and another agent there gets its own.
func TestNewSessionStartsInTheAgentsFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	claude, codex := newFakeAgent("claude-cli"), newFakeAgent("codex-cli")
	r, store := newTestRouter(t, claude, codex)

	handle(r, "ch", "old conversation")
	old, _ := store.GetOrCreate("ch").NativeSession("claude-cli")

	agent, dir, err := r.NewSession("ch", "")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, "pigeon-claw-sessions", "claude")
	if agent != "claude-cli" || dir != want {
		t.Fatalf("got %s in %s", agent, dir)
	}
	if st, err := os.Stat(want); err != nil || !st.IsDir() {
		t.Fatalf("folder not made: %v", err)
	}

	handle(r, "ch", "fresh start")
	req := claude.last()
	if req.SessionID != "" || req.Dir != want {
		t.Fatalf("resumed %q in %q, want a new session in %q", req.SessionID, req.Dir, want)
	}
	if strings.Contains(req.Message, "old conversation") {
		t.Fatalf("the new session got the old conversation: %q", req.Message)
	}
	if n, _ := store.GetOrCreate("ch").NativeSession("claude-cli"); n.ID == old.ID {
		t.Fatal("still on the old session")
	}

	// Switching to Codex there starts it in its own folder.
	sess := store.GetOrCreate("ch")
	sess.SetAgentModel("codex-cli", "", false)
	sess.MarkSwitched("codex-cli")
	handle(r, "ch", "codex turn")
	if got := codex.last().Dir; got != filepath.Join(home, "pigeon-claw-sessions", "codex") {
		t.Fatalf("codex ran in %q", got)
	}

	if _, _, err := r.NewSession("ch", "nope-cli"); err == nil {
		t.Fatal("an unknown agent was accepted")
	}
}
