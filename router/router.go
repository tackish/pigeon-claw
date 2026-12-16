package router

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/tackish/pigeon-claw/i18n"
	"github.com/tackish/pigeon-claw/prompt"
	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/session"
)

// ToolUse re-exports the provider's per-tool call count so callers of the
// router don't have to import the provider package for it.
type ToolUse = provider.ToolUse

type HandleResult struct {
	Text        string
	TotalTokens int
	Provider    string
	ToolsUsed   int
	// ToolsRun names the tools the provider ran, so the reply can say what
	// the request actually did rather than only that it finished.
	ToolsRun []ToolUse
	// Model that answered — reported by the provider when it knows, else
	// the provider's configured model.
	Model string
	// Effort is how hard it was told to think, "" if the agent has no such
	// setting or its default isn't known.
	Effort string
	// Limits is the answering agent's subscription usage, if reported.
	Limits []provider.RateLimit
	// Files to post with the reply: what the agent put in the channel's
	// outbox, and images its reply names that the run created.
	Files []string
	// BusySession names the agent whose session another program has open;
	// the request stops there rather than quietly going to another agent.
	BusySession string
	Error       bool
	// Failures says, for a failed request, which agents were tried and why
	// each one did not answer.
	Failures []Failure
}

// Failure is one agent that could not answer a request.
type Failure struct {
	Agent string
	Err   error
}

// DebugInfo holds diagnostic info for the !status command.
type DebugInfo struct {
	LastError      string
	LastErrorAt    time.Time
	LastProvider   string
	ChannelID      string
	LastRequestAt  time.Time
	LastRequestMsg string
	LastCompleteAt time.Time
	LastTokens     int
}

type Router struct {
	// providers holds every installed agent; the first is the default.
	providers []provider.Provider

	sessions      *session.Store
	promptBuilder *prompt.Builder

	debugMu   sync.Mutex
	debugInfo map[string]*DebugInfo // per channel

	runMu   sync.Mutex
	running map[string]Run // by channel ID
}

// Run is what a request in progress runs on. The channel's settings can
// change meanwhile; they apply from the next request.
type Run struct {
	Agent, Model, Effort string
	// session is the one it runs in, set once messages can be steered into
	// it. The channel's own record gets a new session only when the run ends.
	session string
}

// Running returns what channelID's request in progress runs on.
func (r *Router) Running(channelID string) (Run, bool) {
	r.runMu.Lock()
	defer r.runMu.Unlock()
	run, ok := r.running[channelID]
	return run, ok
}

// liveSession is agent's session in channelID: the one the request in
// progress runs in, else the one on record. "" when there is none.
func (r *Router) liveSession(channelID, agent string) string {
	if run, ok := r.Running(channelID); ok && run.Agent == agent && run.session != "" {
		return run.session
	}
	n, _ := r.sessions.GetOrCreate(channelID).NativeSession(agent)
	return n.ID
}

func New(
	providers []provider.Provider,
	sessions *session.Store,
	promptBuilder *prompt.Builder,
) *Router {
	return &Router{
		providers:     providers,
		sessions:      sessions,
		promptBuilder: promptBuilder,
		debugInfo:     make(map[string]*DebugInfo),
		running:       make(map[string]Run),
	}
}

func (r *Router) HandleWithAttachments(ctx context.Context, channelID, content string, attachments []provider.ContentPart, onStatus provider.StatusCallback) *HandleResult {
	sess := r.sessions.GetOrCreate(channelID)

	logText := content
	if n := countImages(attachments); n > 0 {
		logText = fmt.Sprintf("%s\n[%d image(s) attached]", content, n)
	}
	userSeq := sess.Record(provider.RoleUser, "", "", logText)

	r.trackRequest(channelID, content)

	p := r.agent(sess)
	if p == nil {
		return &HandleResult{Error: true}
	}
	slog.Info("agent request", "agent", p.Name())

	result, err := r.runAgent(ctx, p, sess, userSeq, content, attachments, onStatus)
	if err != nil {
		slog.Warn("agent failed", "agent", p.Name(), "error", err)
		r.setDebug(channelID, p.Name(), err)
		if ctx.Err() != nil {
			return &HandleResult{Error: true} // cancelled by the user
		}
		if errors.Is(err, provider.ErrSessionBusy) {
			// Not the agent failing: the user has the session open
			// elsewhere. Say so.
			return &HandleResult{Error: true, BusySession: p.Name()}
		}
		return &HandleResult{Error: true, Failures: []Failure{{Agent: p.Name(), Err: err}}}
	}

	seq := sess.LastSeq()
	if result.Text != "" {
		seq = sess.Record(provider.RoleAssistant, p.Name(), result.Model, result.Text)
	}
	// The agent has now seen everything up to its own answer, including
	// messages steered into the run.
	if n, ok := sess.NativeSession(p.Name()); ok {
		sess.SetNativeSession(p.Name(), n.ID, seq)
	}

	sess.SetActiveProvider(p.Name())
	r.trackComplete(channelID, result.TotalTokens)
	return result
}

func countImages(parts []provider.ContentPart) int {
	n := 0
	for _, p := range parts {
		if p.Type == provider.ContentImage {
			n++
		}
	}
	return n
}

// Steer delivers an additional user message to a request already
// running on this channel's agent session (like typing to Claude Code
// mid-task). Returns false when there is no live steerable run —
// the caller should fall back to its busy handling.
//
// Only the channel's current agent is steered. After a switch, the agent
// left behind may still be finishing its last request; a message typed now
// is for the new agent and must not end up in the old one's run.
func (r *Router) Steer(channelID, content string) bool {
	sess := r.sessions.GetOrCreate(channelID)
	agent := r.AgentFor(channelID)
	for _, p := range r.providers {
		st, ok := p.(provider.Steerable)
		if !ok || p.Name() != agent {
			continue
		}
		id := r.liveSession(channelID, agent)
		if id == "" {
			continue
		}
		if st.Steer(id, content) {
			sess.Record(provider.RoleUser, "", "", content)
			slog.Info("steered message into running session", "channel", channelID, "agent", p.Name(), "session_id", id)
			return true
		}
	}
	return false
}

// StopWorkers stops the sub-agents of the channel's agent sessions that
// keep running between turns (Codex's), returning how many it stopped.
func (r *Router) StopWorkers(ctx context.Context, channelID string) int {
	stopped := 0
	for _, p := range r.providers {
		ws, ok := p.(provider.WorkerStopper)
		if !ok {
			continue
		}
		id := r.liveSession(channelID, p.Name())
		if id == "" {
			continue
		}
		count, err := ws.StopWorkers(ctx, id)
		if err != nil {
			slog.Warn("stopping workers failed", "channel", channelID, "agent", p.Name(), "error", err)
		}
		stopped += count
	}
	return stopped
}

// agent is the provider a channel's request goes to: the agent the channel
// picked, whatever state it is in — out of usage included: moving on is the
// user's call (!model, !handoff) — or the default for a channel that never
// picked one.
func (r *Router) agent(sess *session.Session) provider.Provider {
	name := sess.GetAgent()
	for _, p := range r.providers {
		if p.Name() == name {
			return p
		}
	}
	if len(r.providers) > 0 {
		return r.providers[0]
	}
	return nil
}

// DefaultAgent is the provider a channel uses before it picks one: the
// first installed of Claude Code, Codex and Antigravity.
func (r *Router) DefaultAgent() string {
	if len(r.providers) > 0 {
		return r.providers[0].Name()
	}
	return ""
}

// picked reports whether the channel's agent was chosen by the user and is
// available, rather than being the default.
func (r *Router) picked(sess *session.Session) bool {
	agent := sess.GetAgent()
	for _, p := range r.providers {
		if agent != "" && p.Name() == agent {
			return true
		}
	}
	return false
}

// AgentFor is the provider the channel's next request goes to first.
func (r *Router) AgentFor(channelID string) string {
	if a := r.sessions.GetOrCreate(channelID).GetAgent(); a != "" {
		for _, p := range r.providers {
			if p.Name() == a {
				return a
			}
		}
	}
	return r.DefaultAgent()
}

func (r *Router) GetProviders() []provider.Provider {
	return r.providers
}

func (r *Router) GetSessions() *session.Store {
	return r.sessions
}

func (r *Router) setDebug(channelID, providerName string, err error) {
	r.debugMu.Lock()
	defer r.debugMu.Unlock()
	if d, ok := r.debugInfo[channelID]; ok {
		d.LastError = err.Error()
		d.LastErrorAt = time.Now()
		d.LastProvider = providerName
	} else {
		r.debugInfo[channelID] = &DebugInfo{
			LastError:    err.Error(),
			LastErrorAt:  time.Now(),
			LastProvider: providerName,
			ChannelID:    channelID,
		}
	}
}

func (r *Router) trackRequest(channelID, content string) {
	r.debugMu.Lock()
	defer r.debugMu.Unlock()
	d, ok := r.debugInfo[channelID]
	if !ok {
		d = &DebugInfo{ChannelID: channelID}
		r.debugInfo[channelID] = d
	}
	d.LastRequestAt = time.Now()
	d.LastCompleteAt = time.Time{} // Reset so !status shows it running until complete
	d.LastTokens = 0
	d.LastRequestMsg = content
	if len(d.LastRequestMsg) > 100 {
		d.LastRequestMsg = d.LastRequestMsg[:100] + "..."
	}
}

func (r *Router) trackComplete(channelID string, tokens int) {
	r.debugMu.Lock()
	defer r.debugMu.Unlock()
	if d, ok := r.debugInfo[channelID]; ok {
		d.LastCompleteAt = time.Now()
		d.LastTokens = tokens
	}
}

func (r *Router) GetDebug(channelID string) *DebugInfo {
	r.debugMu.Lock()
	defer r.debugMu.Unlock()
	return r.debugInfo[channelID]
}

// How long a request waits for a session another process still holds:
// busyRetries tries, busyRetryDelay apart (about 40s).
var (
	busyRetries    = 8
	busyRetryDelay = 5 * time.Second
)

// runAgent sends one turn to an agent that keeps its own session.
//
// The agent resumes its native session for this channel and gets the
// user's message as typed. What other agents said is never added on its
// own: a !handoff note is the one way across. (The exception is a channel
// that never picked an agent: when its default changes, the new default
// has to know what it is taking over.) The session is
// replaced only when the agent reports it no longer exists; cancels,
// timeouts and failed runs keep it, so the next message continues the same
// conversation.
func (r *Router) runAgent(
	parentCtx context.Context,
	p provider.Provider,
	sess *session.Session,
	userSeq int,
	content string,
	attachments []provider.ContentPart,
	onStatus provider.StatusCallback,
) (*HandleResult, error) {
	name := p.Name()
	req := provider.SessionRequest{
		SystemPrompt: r.promptBuilder.Build(),
		Images:       imageParts(attachments),
		Model:        sess.ModelFor(name),
		Effort:       sess.EffortFor(name),
		OnStatus:     onStatus,
	}

	native, resume := sess.NativeSession(name)
	runDir := sessionDir(p, sess, native, resume)
	req.Dir = runDir
	req.SessionID = native.ID
	if !resume {
		req.Name = native.Name
	}
	req.KeepPrompt = native.Attached
	req.Message = content
	if !r.picked(sess) {
		req.Message = withHandoff(sess.Between(native.Synced, userSeq), content, !resume)
	}
	note := sess.PendingHandoff(name)
	req.Message = withHandoffNote(note, req.Message)
	// A session that last ran somewhere else (an older pigeon-claw moved
	// channels between folders) is told where it runs now, once.
	if resume && native.Dir != "" && native.Dir != runDir {
		req.Message = withFolderNote(native.Dir, runDir, req.Message)
	}
	outbox := r.OutboxDir(sess.ChannelID)
	if err := os.MkdirAll(outbox, 0755); err == nil {
		req.Env = append(req.Env, "PIGEON_OUTBOX="+outbox)
	}
	started := time.Now()
	run := Run{Agent: name, Model: req.Model, Effort: provider.EffortOf(p, req.Effort, req.Model)}
	if run.Model == "" {
		run.Model = p.Model()
	}
	r.runMu.Lock()
	r.running[sess.ChannelID] = run
	r.runMu.Unlock()
	defer func() {
		r.runMu.Lock()
		delete(r.running, sess.ChannelID)
		r.runMu.Unlock()
	}()
	req.OnLive = func(id string) {
		r.runMu.Lock()
		defer r.runMu.Unlock()
		run := r.running[sess.ChannelID]
		run.session = id
		r.running[sess.ChannelID] = run
	}
	if run.Effort == "" {
		// Have the CLI's default looked up by the time the reply names it.
		go provider.EffortsOf(p, req.Model)
	}

	slog.Info("agent call", "agent", name, "model", req.Model, "effort", run.Effort, "session_id", req.SessionID,
		"resume", resume, "images", len(req.Images))

	// No time limit: an agent's run lasts as long as its work does —
	// sub-agents and background jobs included. Only !cancel stops it.
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()
	resp, err := p.SendWithSession(ctx, req)
	// A run killed by a restart keeps the session for a few seconds while
	// it shuts down; wait that out. Held for longer, it is open in
	// another program and the caller says so.
	for try := 0; errors.Is(err, provider.ErrSessionBusy) && try < busyRetries; try++ {
		if onStatus != nil {
			onStatus(i18n.T("⏳ The session is still open in another process, waiting..."))
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%s: %w", name, ctx.Err())
		case <-time.After(busyRetryDelay):
		}
		resp, err = p.SendWithSession(ctx, req)
	}

	if errors.Is(err, provider.ErrSessionNotFound) {
		// The agent lost the session (deleted, or the first run died
		// before saving it). Start a new one carrying its own part of the
		// log — not what the user discussed with other agents.
		slog.Warn("agent session missing, starting a new one from the log",
			"agent", name, "session_id", req.SessionID, "error", err)
		sess.LoseNativeSession(name)
		req.SessionID = ""
		req.KeepPrompt = false
		req.Message = withHandoffNote(note, withHandoff(turnsWith(name, sess.Between(native.Start, userSeq)), content, true))

		ctx2, cancel2 := context.WithCancel(parentCtx)
		defer cancel2()
		resp, err = p.SendWithSession(ctx2, req)
	}

	// Keep whatever session the run used, failed or not: the message was
	// delivered to it, and dropping it is what used to throw away the
	// conversation on every cancel or timeout.
	if resp != nil && resp.SessionID != "" {
		sess.SetNativeSession(name, resp.SessionID, userSeq)
		sess.SetSessionDir(name, runDir)
		sess.SetLastDir(runDir)
		if note != "" {
			sess.ClearHandoff(name)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}

	toolsUsed := 0
	for _, t := range resp.ToolsRun {
		toolsUsed += t.Count
	}
	model := modelUsed(resp, p)
	if model == "" {
		model = req.Model
	}
	slog.Info("request complete", "provider", name, "model", model,
		"total_tokens", resp.Usage.TotalTokens, "tools_used", toolsUsed)

	if run.Effort == "" {
		run.Effort = provider.EffortOf(p, req.Effort, req.Model)
	}
	return &HandleResult{
		Text:        resp.Content,
		TotalTokens: resp.Usage.TotalTokens,
		Provider:    name,
		ToolsUsed:   toolsUsed,
		ToolsRun:    resp.ToolsRun,
		Model:       model,
		Effort:      run.Effort,
		Limits:      resp.Limits,
		Files:       collectFiles(outbox, resp.Content, started),
	}, nil
}

func imageParts(parts []provider.ContentPart) []provider.ContentPart {
	var out []provider.ContentPart
	for _, part := range parts {
		if part.Type == provider.ContentImage && len(part.ImageData) > 0 {
			out = append(out, part)
		}
	}
	return out
}

// modelUsed prefers what the provider reports over what it was configured
// with — with nothing pinned, the configured value is empty and only the
// response knows which model ran.
func modelUsed(resp *provider.Response, p provider.Provider) string {
	if resp != nil && resp.Model != "" {
		return resp.Model
	}
	return p.Model()
}
