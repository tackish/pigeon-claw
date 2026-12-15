package router

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/tackish/pigeon-claw/executor"
	"github.com/tackish/pigeon-claw/prompt"
	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/session"
	"github.com/tackish/pigeon-claw/tools"
)

// ToolUse re-exports the provider's per-tool call count so callers of the
// router don't have to import the provider package for it.
type ToolUse = provider.ToolUse

type HandleResult struct {
	Text        string
	ImageData   []byte
	TotalTokens int
	Provider    string
	ToolsUsed   int
	// ToolsRun names the tools the provider ran, so the reply can say what
	// the request actually did rather than only that it finished.
	ToolsRun []ToolUse
	// Model that answered — reported by the provider when it knows, else
	// the provider's configured model.
	Model      string
	IsFallback bool
	// Limits is the answering agent's subscription usage, if reported.
	Limits []provider.RateLimit
	// Files to post with the reply: what the agent put in the channel's
	// outbox, and images its reply names that the run created.
	Files []string
	// NeedsSession names the failover agent the request stopped at: the
	// channel hasn't chosen its session yet, and the user is asked first.
	NeedsSession string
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
	// providers holds every usable provider: the PROVIDER_PRIORITY chain
	// first, then agents that are only offered for switching.
	providers []provider.Provider
	// failover names the providers tried, in order, for a channel that has
	// not picked an agent. A channel that has picked one gets only that one.
	failover []string

	sessions      *session.Store
	promptBuilder *prompt.Builder
	executor      *executor.Executor
	maxIterations int
	timeout       time.Duration

	debugMu   sync.Mutex
	debugInfo map[string]*DebugInfo // per channel
}

func New(
	providers []provider.Provider,
	failover []string,
	sessions *session.Store,
	promptBuilder *prompt.Builder,
	exec *executor.Executor,
	maxIterations int,
	timeout time.Duration,
) *Router {
	return &Router{
		providers:     providers,
		failover:      failover,
		sessions:      sessions,
		promptBuilder: promptBuilder,
		executor:      exec,
		maxIterations: maxIterations,
		timeout:       timeout,
		debugInfo:     make(map[string]*DebugInfo),
	}
}

func (r *Router) HandleWithAttachments(ctx context.Context, channelID, content string, attachments []provider.ContentPart, onStatus provider.StatusCallback) *HandleResult {
	sess := r.sessions.GetOrCreate(channelID)

	msg := provider.Message{Role: provider.RoleUser, Content: content}
	if len(attachments) > 0 {
		// Build multimodal message: text + images
		parts := []provider.ContentPart{}
		if content != "" {
			parts = append(parts, provider.ContentPart{Type: provider.ContentText, Text: content})
		}
		parts = append(parts, attachments...)
		msg.Parts = parts
	}
	sess.Append(msg)
	logText := content
	if n := countImages(attachments); n > 0 {
		logText = fmt.Sprintf("%s\n[이미지 %d장 첨부]", content, n)
	}
	userSeq := sess.Record(provider.RoleUser, "", "", logText)

	r.trackRequest(channelID, content)

	var failures []Failure
	for i, p := range r.orderFor(sess) {
		if i > 0 && r.picked(sess) {
			break // the user picked an agent while this was running
		}
		if i > 0 && r.needsSessionChoice(sess, p) {
			slog.Info("failover waits for a session choice", "channel", channelID, "agent", p.Name())
			return &HandleResult{Error: true, NeedsSession: p.Name()}
		}
		slog.Info("trying provider", "provider", p.Name(), "attempt", i+1)

		var result *HandleResult
		var err error
		if sa, ok := p.(provider.SessionAware); ok {
			result, err = r.runAgent(ctx, sa, p, sess, userSeq, content, attachments, onStatus)
		} else {
			result, err = r.tryProvider(ctx, channelID, p, r.promptBuilder.BuildFor(false), tools.Definitions(), sess, i > 0, onStatus)
		}
		if err != nil {
			slog.Warn("provider failed", "provider", p.Name(), "error", err)
			r.setDebug(channelID, p.Name(), err)
			if ctx.Err() != nil {
				// Cancelled by the user: don't hand the request on.
				break
			}
			if errors.Is(err, provider.ErrSessionBusy) {
				// Not the agent failing: the user has the session open
				// elsewhere. Say so instead of answering from another agent.
				return &HandleResult{Error: true, BusySession: p.Name()}
			}
			failures = append(failures, Failure{Agent: p.Name(), Err: err})
			continue
		}

		seq := sess.LastSeq()
		if result.Text != "" {
			seq = sess.Record(provider.RoleAssistant, p.Name(), result.Model, result.Text)
		}
		if _, ok := p.(provider.SessionAware); ok {
			// The agent has now seen everything up to its own answer,
			// including messages steered into the run.
			if n, ok := sess.NativeSession(p.Name()); ok {
				sess.SetNativeSession(p.Name(), n.ID, seq)
			}
		}

		result.IsFallback = i > 0
		sess.SetActiveProvider(p.Name())
		r.trackComplete(channelID, result.TotalTokens)
		return result
	}

	return &HandleResult{Error: true, Failures: failures}
}

// needsSessionChoice: failing over to an agent that has saved sessions but
// none chosen for this channel waits for the user to pick one (or a new
// session) instead of silently starting fresh.
func (r *Router) needsSessionChoice(sess *session.Session, p provider.Provider) bool {
	_, agent := p.(provider.SessionAware)
	_, lister := p.(provider.SessionLister)
	return agent && lister && !sess.HasSlot(p.Name())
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
		n, ok := sess.NativeSession(p.Name())
		if !ok {
			continue
		}
		if st.Steer(n.ID, content) {
			sess.Append(provider.Message{Role: provider.RoleUser, Content: content})
			sess.Record(provider.RoleUser, "", "", content)
			slog.Info("steered message into running session", "channel", channelID, "agent", p.Name(), "session_id", n.ID)
			return true
		}
	}
	return false
}

// StopWorkers stops the sub-agents of the channel's agent sessions that
// keep running between turns (Codex's), returning how many it stopped.
func (r *Router) StopWorkers(ctx context.Context, channelID string) int {
	sess := r.sessions.GetOrCreate(channelID)
	stopped := 0
	for _, p := range r.providers {
		ws, ok := p.(provider.WorkerStopper)
		if !ok {
			continue
		}
		n, ok := sess.NativeSession(p.Name())
		if !ok || n.ID == "" {
			continue
		}
		count, err := ws.StopWorkers(ctx, n.ID)
		if err != nil {
			slog.Warn("stopping workers failed", "channel", channelID, "agent", p.Name(), "error", err)
		}
		stopped += count
	}
	return stopped
}

func (r *Router) tryProvider(
	ctx context.Context,
	channelID string,
	p provider.Provider,
	systemPrompt string,
	toolDefs []provider.Tool,
	sess *session.Session,
	isFallback bool,
	onStatus provider.StatusCallback,
) (*HandleResult, error) {
	var messages []provider.Message

	if isFallback {
		// Inject context summary for fallback providers
		contextSummary := sess.ExportContext()
		messages = []provider.Message{
			{Role: provider.RoleUser, Content: contextSummary},
		}
	} else {
		messages = sess.History()
	}

	var lastImageData []byte
	totalTokens := 0
	toolsUsed := 0

	for iteration := 0; iteration < r.maxIterations; iteration++ {
		ctx, cancel := r.withTimeout(ctx)
		resp, err := p.SendWithStatus(ctx, systemPrompt, messages, toolDefs, onStatus)
		cancel()

		if err != nil {
			return nil, fmt.Errorf("send failed: %w", err)
		}

		totalTokens += resp.Usage.TotalTokens
		slog.Debug("token usage", "provider", p.Name(), "iteration", iteration,
			"prompt", resp.Usage.PromptTokens, "output", resp.Usage.OutputTokens,
			"total_this_call", resp.Usage.TotalTokens, "total_cumulative", totalTokens)

		// No tool calls — final text response
		if len(resp.ToolCalls) == 0 {
			if resp.Content != "" {
				sess.Append(provider.Message{Role: provider.RoleAssistant, Content: resp.Content})
			}
			model := modelUsed(resp, p)
			slog.Info("request complete", "provider", p.Name(), "model", model,
				"total_tokens", totalTokens, "tools_used", toolsUsed)
			return &HandleResult{
				Text:        resp.Content,
				ImageData:   lastImageData,
				TotalTokens: totalTokens,
				Provider:    p.Name(),
				ToolsUsed:   toolsUsed,
				Model:       model,
			}, nil
		}

		// Process tool calls
		toolsUsed += len(resp.ToolCalls)

		// First append the assistant message with tool calls info
		toolCallSummary := resp.Content
		if toolCallSummary == "" {
			toolCallSummary = "[tool calls]"
		}
		sess.Append(provider.Message{Role: provider.RoleAssistant, Content: toolCallSummary})

		// Add assistant message with tool calls to conversation
		messages = append(messages, provider.Message{Role: provider.RoleAssistant, Content: toolCallSummary})

		for _, tc := range resp.ToolCalls {
			slog.Info("executing tool", "tool", tc.Name, "args", tc.Arguments)

			result := r.executor.Execute(tc)

			// Track screenshots for Discord upload
			if tc.Name == "screenshot" && result.ImageData != nil {
				lastImageData = result.ImageData

				// For providers that support images, add as image content
				if p.SupportsImages() {
					sess.Append(provider.Message{
						Role:       provider.RoleTool,
						Content:    result.Output,
						ToolCallID: tc.ID,
						Parts: []provider.ContentPart{
							{Type: provider.ContentImage, ImageData: result.ImageData, MimeType: "image/png"},
						},
					})
					messages = append(messages, provider.Message{
						Role:       provider.RoleTool,
						Content:    result.Output,
						ToolCallID: tc.ID,
						Parts: []provider.ContentPart{
							{Type: provider.ContentImage, ImageData: result.ImageData, MimeType: "image/png"},
						},
					})
				} else {
					sess.Append(provider.Message{
						Role:       provider.RoleTool,
						Content:    "[Screenshot taken and sent to Discord]",
						ToolCallID: tc.ID,
					})
					messages = append(messages, provider.Message{
						Role:       provider.RoleTool,
						Content:    "[Screenshot taken and sent to Discord]",
						ToolCallID: tc.ID,
					})
				}
			} else {
				sess.Append(provider.Message{
					Role:       provider.RoleTool,
					Content:    result.Output,
					ToolCallID: tc.ID,
				})
				messages = append(messages, provider.Message{
					Role:       provider.RoleTool,
					Content:    result.Output,
					ToolCallID: tc.ID,
				})
			}
		}
	}

	return nil, fmt.Errorf("max tool iterations (%d) reached", r.maxIterations)
}

// orderFor returns the providers to try for a channel. A channel that has
// picked its agent gets that agent and no other, whatever state it is in —
// out of usage included: moving on is the user's call (!model, !handoff).
// The PROVIDER_PRIORITY chain is for channels that never picked one.
func (r *Router) orderFor(sess *session.Session) []provider.Provider {
	byName := make(map[string]provider.Provider, len(r.providers))
	for _, p := range r.providers {
		byName[p.Name()] = p
	}

	var out []provider.Provider
	seen := map[string]bool{}
	add := func(name string) {
		if p, ok := byName[name]; ok && !seen[name] {
			seen[name] = true
			out = append(out, p)
		}
	}
	if add(sess.GetAgent()); len(out) > 0 {
		return out
	}
	for _, name := range r.failover {
		add(name)
	}
	if len(out) == 0 && len(r.providers) > 0 {
		// No chain configured that is also built — use the first usable.
		out = append(out, r.providers[0])
	}
	return out
}

// DefaultAgent is the provider a channel uses before it picks one.
func (r *Router) DefaultAgent() string {
	for _, name := range r.failover {
		for _, p := range r.providers {
			if p.Name() == name {
				return name
			}
		}
	}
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

// Picked reports whether the user chose channelID's agent.
func (r *Router) Picked(channelID string) bool {
	return r.picked(r.sessions.GetOrCreate(channelID))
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

// InFailover reports whether name is part of the PROVIDER_PRIORITY chain.
func (r *Router) InFailover(name string) bool {
	for _, n := range r.failover {
		if n == name {
			return true
		}
	}
	return false
}

// withTimeout wraps context with REQUEST_TIMEOUT, for API providers. Agent
// runs have no time limit (see runAgent). 0 means no timeout.
func (r *Router) withTimeout(parent context.Context) (context.Context, context.CancelFunc) {
	if r.timeout <= 0 {
		return context.WithCancel(parent)
	}
	return context.WithTimeout(parent, r.timeout)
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
	d.LastCompleteAt = time.Time{} // Reset so debug shows "처리 중" until complete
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
// that never picked an agent and runs on the PROVIDER_PRIORITY chain, where
// the next in line has to know what it is taking over.) The session is
// replaced only when the agent reports it no longer exists; cancels,
// timeouts and failed runs keep it, so the next message continues the same
// conversation.
func (r *Router) runAgent(
	parentCtx context.Context,
	sa provider.SessionAware,
	p provider.Provider,
	sess *session.Session,
	userSeq int,
	content string,
	attachments []provider.ContentPart,
	onStatus provider.StatusCallback,
) (*HandleResult, error) {
	name := p.Name()
	req := provider.SessionRequest{
		SystemPrompt: r.promptBuilder.BuildFor(true),
		Images:       imageParts(attachments),
		Model:        sess.ModelFor(name),
		OnStatus:     onStatus,
	}

	native, resume := sess.NativeSession(name)
	runDir := sessionDir(sa, sess, native, resume)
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

	slog.Info("agent call", "agent", name, "model", req.Model, "session_id", req.SessionID,
		"resume", resume, "images", len(req.Images))

	// No time limit: an agent's run lasts as long as its work does —
	// sub-agents and background jobs included. Only !cancel stops it.
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()
	resp, err := sa.SendWithSession(ctx, req)
	// A run killed by a restart keeps the session for a few seconds while
	// it shuts down; wait that out. Held for longer, it is open in
	// another program and the caller says so.
	for try := 0; errors.Is(err, provider.ErrSessionBusy) && try < busyRetries; try++ {
		if onStatus != nil {
			onStatus("⏳ 세션이 아직 다른 프로세스에 열려 있어 기다리는 중...")
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%s: %w", name, ctx.Err())
		case <-time.After(busyRetryDelay):
		}
		resp, err = sa.SendWithSession(ctx, req)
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
		resp, err = sa.SendWithSession(ctx2, req)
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

	if resp.Content != "" {
		sess.Append(provider.Message{Role: provider.RoleAssistant, Content: resp.Content})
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

	return &HandleResult{
		Text:        resp.Content,
		TotalTokens: resp.Usage.TotalTokens,
		Provider:    name,
		ToolsUsed:   toolsUsed,
		ToolsRun:    resp.ToolsRun,
		Model:       model,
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
