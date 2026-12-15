package router

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The channel's agent starts over on a new session in its own folder under
// ~/pigeon-claw-sessions, and another agent there gets its own.
func TestNewSessionStartsInTheAgentsFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	claude, codex := newFakeAgent("claude-cli"), newFakeAgent("codex-cli")
	r, store := newTestRouter(t, claude, codex)

	handle(r, "ch", "old conversation")
	old, _ := store.GetOrCreate("ch").NativeSession("claude-cli")

	want := filepath.Join(home, "pigeon-claw-sessions", "claude")
	if got := r.AgentFolder("claude-cli"); got != want {
		t.Fatalf("agent folder = %s", got)
	}
	if err := r.NewSession("ch", "claude-cli", want); err != nil {
		t.Fatal(err)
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

	if err := r.NewSession("ch", "nope-cli", want); err == nil {
		t.Fatal("an unknown agent was accepted")
	}
}

// Starting one agent over leaves the other agent's session alone, and what
// was said before does not come back: not when the new session is lost, nor
// in a handoff that has to fall back to the log.
func TestNewSessionIsOnlyForThatAgent(t *testing.T) {
	claude, codex := newFakeAgent("claude-cli"), newFakeAgent("codex-cli")
	r, store := newTestRouter(t, claude, codex)
	sess := store.GetOrCreate("ch")
	handle(r, "ch", "claude topic")
	kept, _ := sess.NativeSession("claude-cli")
	switchTo(sess, "codex-cli")
	handle(r, "ch", "old topic")

	if err := r.NewSession("ch", "codex-cli", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if n, _ := sess.NativeSession("claude-cli"); n.ID != kept.ID {
		t.Fatalf("claude's session changed from %q to %q", kept.ID, n.ID)
	}
	handle(r, "ch", "new topic")
	for range 2 { // the replacement of a lost session can be lost too
		n, _ := sess.NativeSession("codex-cli")
		delete(codex.known, n.ID)
		handle(r, "ch", "go on")
		if got := codex.last().Message; strings.Contains(got, "old topic") || !strings.Contains(got, "new topic") {
			t.Fatalf("rebuilt from the wrong turns:\n%s", got)
		}
	}

	codex.failNext = errors.New("out of usage")
	res, err := r.WriteHandoff(context.Background(), "ch", "claude-cli", nil)
	if err != nil || !res.FellBack || strings.Contains(res.Note, "old topic") || !strings.Contains(res.Note, "new topic") {
		t.Fatalf("handoff = %+v, %v", res, err)
	}
}

// A named new session takes its name to the agent with its first turn, and
// not again once it exists.
func TestNewNamedSessionNamesOnlyTheFirstTurn(t *testing.T) {
	claude := newFakeAgent("claude-cli")
	r, store := newTestRouter(t, claude)
	dir := t.TempDir()
	if err := r.NewNamedSession("ch", "claude-cli", dir, "아이폰 버그 고치기"); err != nil {
		t.Fatal(err)
	}
	// Saved, so a restart before the first message keeps the name.
	if n, _ := store.GetOrCreate("ch").NativeSession("claude-cli"); n.Name != "아이폰 버그 고치기" {
		t.Fatalf("name not kept: %+v", n)
	}
	handle(r, "ch", "first")
	if req := claude.last(); req.SessionID != "" || req.Name != "아이폰 버그 고치기" || req.Dir != dir {
		t.Fatalf("first turn: %+v", req)
	}
	handle(r, "ch", "second")
	if req := claude.last(); req.SessionID == "" || req.Name != "" {
		t.Fatalf("second turn resumed %q with name %q", req.SessionID, req.Name)
	}
	if n, _ := store.GetOrCreate("ch").NativeSession("claude-cli"); n.Name != "" {
		t.Fatalf("the name stays after the session started: %+v", n)
	}
}
