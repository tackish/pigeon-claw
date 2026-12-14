package router

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tackish/pigeon-claw/executor"
	"github.com/tackish/pigeon-claw/prompt"
	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/session"
)

// fakeAgent is a SessionAware provider that records every request and
// answers from a script.
type fakeAgent struct {
	name string
	mu   sync.Mutex
	reqs []provider.SessionRequest
	// sessions that exist on the agent's side
	known  map[string]bool
	minted int
	// next result, consumed once
	failNext error
	// calls that find the session held by another program
	busyFor int
}

func newFakeAgent(name string) *fakeAgent {
	return &fakeAgent{name: name, known: map[string]bool{}}
}

func (f *fakeAgent) Name() string         { return f.name }
func (f *fakeAgent) Model() string        { return "" }
func (f *fakeAgent) SetModel(string)      {}
func (f *fakeAgent) SupportsImages() bool { return true }
func (f *fakeAgent) Send(context.Context, string, []provider.Message, []provider.Tool) (*provider.Response, error) {
	return nil, errors.New("not used")
}
func (f *fakeAgent) SendWithStatus(context.Context, string, []provider.Message, []provider.Tool, provider.StatusCallback) (*provider.Response, error) {
	return nil, errors.New("not used")
}

func (f *fakeAgent) SendWithSession(ctx context.Context, req provider.SessionRequest) (*provider.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, req)

	id := req.SessionID
	if id != "" && !f.known[id] {
		return nil, provider.ErrSessionNotFound
	}
	if id == "" {
		f.minted++
		id = f.name + "-session-" + string(rune('A'+f.minted-1))
		f.known[id] = true
	}
	if f.busyFor > 0 {
		f.busyFor--
		return nil, provider.ErrSessionBusy
	}
	if err := f.failNext; err != nil {
		f.failNext = nil
		// The run reached the agent: the session exists and is reported.
		return &provider.Response{SessionID: id}, err
	}
	return &provider.Response{
		Content:   f.name + " answer",
		SessionID: id,
		Model:     req.Model,
	}, nil
}

func (f *fakeAgent) last() provider.SessionRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reqs[len(f.reqs)-1]
}

func (f *fakeAgent) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

func newTestRouter(t *testing.T, agents ...*fakeAgent) (*Router, *session.Store) {
	t.Helper()
	store := session.NewStore(50, t.TempDir())
	var ps []provider.Provider
	for _, a := range agents {
		ps = append(ps, a)
	}
	r := New(ps, []string{agents[0].name}, store,
		prompt.NewBuilder("", ""), executor.New(time.Second, 1000), 5, 0)
	return r, store
}

// The bug this replaces: any failure — a !cancel, a timeout — cleared the
// session ID, and the next message started a fresh session holding only
// itself.
func TestFailedRunKeepsTheSession(t *testing.T) {
	claude := newFakeAgent("claude-cli")
	r, store := newTestRouter(t, claude)

	handle(r, "ch", "first")
	first := claude.last().SessionID // "" on the first turn
	if first != "" {
		t.Fatalf("first turn should start a session, got resume of %q", first)
	}
	n, _ := store.GetOrCreate("ch").NativeSession("claude-cli")

	claude.failNext = errors.New("cancelled")
	if res := handle(r, "ch", "second"); !res.Error {
		t.Fatal("expected the failed run to report an error")
	}
	handle(r, "ch", "third")

	if got := claude.last().SessionID; got != n.ID {
		t.Fatalf("third turn resumed %q, want the original session %q", got, n.ID)
	}
	if strings.Contains(claude.last().Message, "<conversation-context>") {
		t.Fatalf("a resumed session needs no replay, got %q", claude.last().Message)
	}
}

func TestMissingSessionIsReseededFromTheLog(t *testing.T) {
	claude := newFakeAgent("claude-cli")
	r, store := newTestRouter(t, claude)

	handle(r, "ch", "remember the number 42")
	n, _ := store.GetOrCreate("ch").NativeSession("claude-cli")
	delete(claude.known, n.ID) // the CLI lost it

	if res := handle(r, "ch", "what was the number?"); res.Error {
		t.Fatal("a lost session should be replaced, not fail the request")
	}
	req := claude.last()
	if req.SessionID != "" {
		t.Fatalf("retry should start a new session, got %q", req.SessionID)
	}
	for _, want := range []string{"remember the number 42", "claude-cli answer", "what was the number?"} {
		if !strings.Contains(req.Message, want) {
			t.Fatalf("reseeded message missing %q:\n%s", want, req.Message)
		}
	}
	n2, _ := store.GetOrCreate("ch").NativeSession("claude-cli")
	if n2.ID == n.ID || n2.ID == "" {
		t.Fatalf("expected a new session ID, got %q", n2.ID)
	}
}

// switchTo does what the Discord switch commands do.
func switchTo(sess *session.Session, agent string) {
	sess.SetAgentModel(agent, "", false)
	sess.MarkSwitched(agent)
}

// A plain switch changes the agent and nothing else: each agent keeps its
// own session, and no turns cross over.
func TestPlainSwitchCarriesNoContext(t *testing.T) {
	claude := newFakeAgent("claude-cli")
	codex := newFakeAgent("codex-cli")
	r, store := newTestRouter(t, claude, codex)
	sess := store.GetOrCreate("ch")

	handle(r, "ch", "turn one on claude")
	claudeSession, _ := sess.NativeSession("claude-cli")

	switchTo(sess, "codex-cli")
	sess.SetAgentModel("codex-cli", "gpt-6-luna", true)
	res := handle(r, "ch", "turn two on codex")
	if res.Provider != "codex-cli" || res.IsFallback {
		t.Fatalf("channel picked codex, but %s answered (fallback=%v)", res.Provider, res.IsFallback)
	}
	if req := codex.last(); req.SessionID != "" || req.Model != "gpt-6-luna" || req.Message != "turn two on codex" {
		t.Fatalf("codex should start a bare session on the channel's model, got %+v", req)
	}

	switchTo(sess, "claude-cli")
	handle(r, "ch", "turn three back on claude")
	req := claude.last()
	if req.SessionID != claudeSession.ID {
		t.Fatalf("claude should resume its own session %q, got %q", claudeSession.ID, req.SessionID)
	}
	if req.Message != "turn three back on claude" {
		t.Fatalf("a plain switch hands nothing over, got:\n%s", req.Message)
	}
}

// !handoff: the agent being left writes a note, which the next agent gets
// once, with the user's next message.
func TestHandoffDeliversTheNoteOnce(t *testing.T) {
	claude := newFakeAgent("claude-cli")
	codex := newFakeAgent("codex-cli")
	r, store := newTestRouter(t, claude, codex)
	sess := store.GetOrCreate("ch")

	handle(r, "ch", "build the thing")
	res, err := r.WriteHandoff(context.Background(), "ch", "codex-cli", nil)
	if err != nil || res.FellBack || res.From != "claude-cli" {
		t.Fatalf("handoff = %+v, %v", res, err)
	}
	if !strings.Contains(claude.last().Message, "handoff note") {
		t.Fatalf("claude should be asked for a note, got:\n%s", claude.last().Message)
	}
	switchTo(sess, "codex-cli")
	sess.SetHandoff("codex-cli", res.Note)

	handle(r, "ch", "carry on")
	msg := codex.last().Message
	if !strings.Contains(msg, "<handoff-note>") || !strings.Contains(msg, res.Note) || !strings.HasSuffix(msg, "carry on") {
		t.Fatalf("codex should get the note with the message:\n%s", msg)
	}
	handle(r, "ch", "and then")
	if got := codex.last().Message; got != "and then" {
		t.Fatalf("the note is delivered once, got:\n%s", got)
	}
}

// An agent out of usage can't write the note: the conversation log
// stands in for it.
func TestHandoffFallsBackToTheLog(t *testing.T) {
	claude := newFakeAgent("claude-cli")
	codex := newFakeAgent("codex-cli")
	r, _ := newTestRouter(t, claude, codex)

	handle(r, "ch", "remember the plan")
	claude.failNext = errors.New("usage limit reached")
	res, err := r.WriteHandoff(context.Background(), "ch", "codex-cli", nil)
	if err != nil || !res.FellBack {
		t.Fatalf("expected a fallback note, got %+v, %v", res, err)
	}
	if !strings.Contains(res.Note, "remember the plan") || !strings.Contains(res.Note, "claude-cli answer") {
		t.Fatalf("fallback note should hold the log:\n%s", res.Note)
	}
}

func TestChannelsHaveTheirOwnAgentAndModel(t *testing.T) {
	claude := newFakeAgent("claude-cli")
	codex := newFakeAgent("codex-cli")
	r, store := newTestRouter(t, claude, codex)

	store.GetOrCreate("a").SetAgentModel("claude-cli", "claude-haiku-5-5", true)
	store.GetOrCreate("b").SetAgentModel("codex-cli", "", true)

	handle(r, "a", "hi")
	handle(r, "b", "hi")
	if claude.calls() != 1 || codex.calls() != 1 {
		t.Fatalf("each channel should reach its own agent: claude=%d codex=%d", claude.calls(), codex.calls())
	}
	if claude.last().Model != "claude-haiku-5-5" {
		t.Fatalf("channel a's model not passed, got %q", claude.last().Model)
	}
	if codex.last().Model != "" {
		t.Fatalf("channel b uses codex's default, got %q", codex.last().Model)
	}
}

// Once the user picks an agent, only that one answers. It failing — out of
// usage, say — is reported with the reason; no other agent steps in, even
// one in PROVIDER_PRIORITY, and nothing is added to the next message.
func TestAPickedAgentIsTheOnlyOneTried(t *testing.T) {
	claude := newFakeAgent("claude-cli")
	codex := newFakeAgent("codex-cli")
	r, store := newTestRouter(t, claude, codex)
	r.failover = []string{"claude-cli", "codex-cli"}

	handle(r, "ch", "on claude")
	switchTo(store.GetOrCreate("ch"), "codex-cli")
	handle(r, "ch", "on codex")
	before := claude.calls()

	codex.failNext = errors.New("You've hit your usage limit")
	res := handle(r, "ch", "do it")
	if !res.Error || claude.calls() != before {
		t.Fatalf("codex failed and the request should stop there, got %+v (claude calls %d)", res, claude.calls()-before)
	}
	if len(res.Failures) != 1 || res.Failures[0].Agent != "codex-cli" ||
		!strings.Contains(res.Failures[0].Err.Error(), "usage limit") {
		t.Fatalf("the reason should be reported, got %+v", res.Failures)
	}

	handle(r, "ch", "next")
	if got := codex.last().Message; got != "next" {
		t.Fatalf("codex should get the message as typed, got:\n%s", got)
	}
}

// An answer the old agent finishes after the switch stays with it.
func TestALateAnswerIsNotHandedToTheNewAgent(t *testing.T) {
	claude := newFakeAgent("claude-cli")
	codex := newFakeAgent("codex-cli")
	r, store := newTestRouter(t, claude, codex)
	sess := store.GetOrCreate("ch")
	switchTo(sess, "codex-cli")
	sess.Record(provider.RoleAssistant, "claude-cli", "", "claude's late answer")

	handle(r, "ch", "hello codex")
	if got := codex.last().Message; got != "hello codex" {
		t.Fatalf("codex got another agent's answer:\n%s", got)
	}
}

// steerableAgent takes messages into a live run.
type steerableAgent struct {
	*fakeAgent
	steered []string
}

func (a *steerableAgent) Steer(_, message string) bool {
	a.steered = append(a.steered, message)
	return true
}

// The old agent may still be working when the user switches. What they type
// next is for the new agent, not for that run.
func TestMessagesAfterASwitchDoNotReachTheOldRun(t *testing.T) {
	claude := &steerableAgent{fakeAgent: newFakeAgent("claude-cli")}
	codex := &steerableAgent{fakeAgent: newFakeAgent("codex-cli")}
	store := session.NewStore(50, t.TempDir())
	r := New([]provider.Provider{claude, codex}, []string{"claude-cli"}, store,
		prompt.NewBuilder("", ""), executor.New(time.Second, 1000), 5, 0)
	handle(r, "ch", "long job")
	if !r.Steer("ch", "also this") || len(claude.steered) != 1 {
		t.Fatal("the running agent should take a follow-up")
	}

	switchTo(store.GetOrCreate("ch"), "codex-cli")
	if r.Steer("ch", "for codex") || len(claude.steered) != 1 {
		t.Fatalf("a message after the switch went into the old run: %v", claude.steered)
	}
}

// A lost session is rebuilt from the agent's own turns only.
func TestRebuildLeavesOutOtherAgentsTurns(t *testing.T) {
	claude := newFakeAgent("claude-cli")
	codex := newFakeAgent("codex-cli")
	r, store := newTestRouter(t, claude, codex)
	sess := store.GetOrCreate("ch")

	handle(r, "ch", "claude question")
	switchTo(sess, "codex-cli")
	handle(r, "ch", "codex question")
	switchTo(sess, "claude-cli")
	n, _ := sess.NativeSession("claude-cli")
	delete(claude.known, n.ID)

	handle(r, "ch", "go on")
	got := claude.last().Message
	if !strings.Contains(got, "claude question") || strings.Contains(got, "codex") || !strings.HasSuffix(got, "go on") {
		t.Fatalf("want claude's own turns and nothing of codex's, got:\n%s", got)
	}
}

func TestHandoffKeepsTheNewestTurnsWithinBudget(t *testing.T) {
	var entries []session.Entry
	for i := 0; i < 50; i++ {
		entries = append(entries, session.Entry{Seq: i + 1, Role: provider.RoleUser, Text: strings.Repeat("x", 2000) + "#" + string(rune('A'+i%26))})
	}
	entries[49].Text = "the newest"

	out := withHandoff(entries, "msg", false)
	if len(out) > maxHandoffChars+2000 {
		t.Fatalf("handoff is %d chars, budget %d", len(out), maxHandoffChars)
	}
	if !strings.Contains(out, "the newest") || !strings.HasSuffix(out, "msg") {
		t.Fatal("newest turn and the message itself must survive the budget")
	}
	if !strings.Contains(out, "earlier turns omitted") {
		t.Fatal("dropped turns should be noted")
	}
}

// The scenario the feature exists for: a Claude session working in folder
// a is taken over; when Claude nears its limit the channel hands over to
// Codex, which keeps working in folder a. Back on Claude, the user's own
// session continues as-is — same ID, its own system prompt.
func TestAttachedSessionAndFolderCarryAcrossAgents(t *testing.T) {
	claude := newFakeAgent("claude-cli")
	codex := newFakeAgent("codex-cli")
	r, store := newTestRouter(t, claude, codex)
	claude.known["users-own-session"] = true
	sess := store.GetOrCreate("ch")

	sess.AttachSession("claude-cli", "users-own-session", "/work/a")
	if sess.GetAgent() != "" {
		t.Fatal("attaching fills the slot; switching is the caller's choice")
	}
	handle(r, "ch", "keep going")
	req := claude.last()
	if req.SessionID != "users-own-session" || req.Dir != "/work/a" || !req.KeepPrompt || req.Message != "keep going" {
		t.Fatalf("attached session should resume as-is in its folder, got %+v", req)
	}

	res, _ := r.WriteHandoff(context.Background(), "ch", "codex-cli", nil)
	switchTo(sess, "codex-cli")
	sess.SetHandoff("codex-cli", res.Note)
	handle(r, "ch", "continue on codex")
	if got := codex.last(); got.Dir != "/work/a" || got.KeepPrompt || !strings.Contains(got.Message, "<handoff-note>") {
		t.Fatalf("codex should start in folder a with the note, got %+v", got)
	}

	switchTo(sess, "claude-cli")
	handle(r, "ch", "back on claude")
	req = claude.last()
	if req.SessionID != "users-own-session" || !req.KeepPrompt || req.Dir != "/work/a" || req.Message != "back on claude" {
		t.Fatalf("claude should continue the user's own session untouched, got %+v", req)
	}
}

func handle(r *Router, channelID, content string) *HandleResult {
	return r.HandleWithAttachments(context.Background(), channelID, content, nil, nil)
}

// listingAgent is a fakeAgent whose saved sessions can be listed, so the
// router must not fail over to it before the channel picks one.
type listingAgent struct{ *fakeAgent }

func (listingAgent) ListSessions(int) ([]provider.SessionInfo, error) { return nil, nil }

func TestFailoverWaitsForASessionChoice(t *testing.T) {
	claude := newFakeAgent("claude-cli")
	codex := listingAgent{newFakeAgent("codex-cli")}
	store := session.NewStore(50, t.TempDir())
	r := New([]provider.Provider{claude, codex}, []string{"claude-cli", "codex-cli"}, store,
		prompt.NewBuilder("", ""), executor.New(time.Second, 1000), 5, 0)

	handle(r, "ch", "first")
	claude.failNext = errors.New("rate limited")
	res := handle(r, "ch", "second")
	if !res.Error || res.NeedsSession != "codex-cli" || codex.calls() != 0 {
		t.Fatalf("failover should stop and ask about codex, got %+v (codex calls %d)", res, codex.calls())
	}

	// The user picks "new session" for the failover: the slot is settled
	// and the whole conversation goes with the retried message.
	sess := store.GetOrCreate("ch")
	sess.MarkSwitched("codex-cli")
	sess.SetSynced("codex-cli", 0)
	claude.failNext = errors.New("rate limited")
	res = handle(r, "ch", "second")
	if res.Provider != "codex-cli" || !res.IsFallback {
		t.Fatalf("expected codex to take over, got %+v", res)
	}
	if msg := codex.last().Message; !strings.Contains(msg, "first") || !strings.Contains(msg, "claude-cli answer") {
		t.Fatalf("codex should get the conversation:\n%s", msg)
	}
}

// locatingAgent reads a session's folder from its own file, like the real
// CLIs do.
type locatingAgent struct {
	*fakeAgent
	dirs map[string]string
}

func (a locatingAgent) SessionDir(id string) string { return a.dirs[id] }

// pigeon-claw never picks a folder: a resumed session runs where its own
// file says it was started; a new one starts where the channel last ran.
func TestSessionsRunInTheirOwnFolder(t *testing.T) {
	claude := locatingAgent{newFakeAgent("claude-cli"), map[string]string{"users-own": "/repo/a"}}
	codex := newFakeAgent("codex-cli")
	store := session.NewStore(50, t.TempDir())
	r := New([]provider.Provider{claude, codex}, []string{"claude-cli"}, store,
		prompt.NewBuilder("", ""), executor.New(time.Second, 1000), 5, 0)
	claude.known["users-own"] = true
	sess := store.GetOrCreate("ch")

	// Recorded as having run in /repo/b — what an older pigeon-claw did
	// when it moved a channel's folder. The session's own folder wins, and
	// the agent is told once.
	sess.AttachSession("claude-cli", "users-own", "/repo/b")
	handle(r, "ch", "first")
	got := claude.last()
	if got.Dir != "/repo/a" || !strings.Contains(got.Message, "Working folder for this turn: /repo/a") ||
		!strings.Contains(got.Message, "/repo/b") {
		t.Fatalf("session should run in its own folder and be told it moved, got %+v", got)
	}
	handle(r, "ch", "second")
	if got := claude.last(); got.Dir != "/repo/a" || got.Message != "second" {
		t.Fatalf("told once; then untouched in its own folder, got %+v", got)
	}

	// A new Codex session takes over on the same repo.
	switchTo(sess, "codex-cli")
	handle(r, "ch", "on codex")
	if got := codex.last(); got.Dir != "/repo/a" || strings.Contains(got.Message, "pigeon-claw-context") {
		t.Fatalf("new session should start where the channel last ran, got %+v", got)
	}
}

// A session another program holds open is not the agent failing: the
// request stops and says so, instead of quietly going to another agent.
func TestBusySessionDoesNotFailOver(t *testing.T) {
	claude := newFakeAgent("claude-cli")
	codex := newFakeAgent("codex-cli")
	r, store := newTestRouter(t, claude, codex)
	r.failover = []string{"claude-cli", "codex-cli"}
	switchTo(store.GetOrCreate("ch"), "codex-cli")
	handle(r, "ch", "first")

	busyRetryDelay = time.Millisecond
	codex.busyFor = busyRetries + 1 // held for good
	before := claude.calls()
	res := handle(r, "ch", "second")
	if !res.Error || res.BusySession != "codex-cli" {
		t.Fatalf("want a busy-session error for codex, got %+v", res)
	}
	if claude.calls() != before {
		t.Fatal("must not fail over to claude when codex's session is open elsewhere")
	}
	if n, ok := store.GetOrCreate("ch").NativeSession("codex-cli"); !ok || n.ID == "" {
		t.Fatal("the busy session must be kept for the retry")
	}
}

// Right after a restart the killed run can still hold the session for a
// few seconds while it shuts down. The request waits it out instead of
// failing.
func TestBusySessionIsWaitedOut(t *testing.T) {
	busyRetryDelay = time.Millisecond
	codex := newFakeAgent("codex-cli")
	r, store := newTestRouter(t, codex)
	switchTo(store.GetOrCreate("ch"), "codex-cli")
	handle(r, "ch", "first")

	codex.busyFor = 2
	if res := handle(r, "ch", "second"); res.Error || res.Text != "codex-cli answer" {
		t.Fatalf("want the answer once the session is free, got %+v", res)
	}
}
