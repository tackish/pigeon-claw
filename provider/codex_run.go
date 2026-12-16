package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/tackish/pigeon-claw/i18n"
)

// codexRun is one pigeon-claw request on a Codex thread in the app server.
//
// It lasts as long as the work: the agent's turn, and after it the
// sub-agents (workers) the turn started. When a worker finishes while the
// agent is idle, the run starts a turn for it to report — Codex does not do
// that by itself. Messages sent meanwhile join the run (steer).
type codexRun struct {
	srv      *codexServer
	call     func(ctx context.Context, method string, params any) (json.RawMessage, error)
	thread   string
	q        *noteQueue
	onStatus StatusCallback

	mu       sync.Mutex
	begun    bool   // the request itself is in; steered messages follow it
	turn     string // active turn, "" while idle
	closed   bool   // the run has ended; steering must not start turns
	said     []string
	usage    TokenUsage
	tools    toolCounter
	tasks    *taskTracker
	workers  map[string]*codexWorker // worker thread id → worker
	finished []string                // workers done, not yet reported
	fatal    string
	prompts  map[string]string // worker thread id → the task it was given
}

type codexWorker struct {
	path    string
	running bool
}

func (r *codexRun) status(s string) {
	if r.onStatus != nil {
		r.onStatus(s)
	}
}

func textInput(text string, images []string) []map[string]any {
	in := []map[string]any{{"type": "text", "text": text, "text_elements": []any{}}}
	for _, p := range images {
		in = append(in, map[string]any{"type": "localImage", "path": p})
	}
	return in
}

// sendViaServer runs a request on the app server. errNoCodexServer means
// the server is unavailable and nothing was sent.
func (c *CodexCLI) sendViaServer(ctx context.Context, req SessionRequest) (*Response, error) {
	srv := c.appServer()
	if err := srv.ensure(ctx); err != nil {
		return nil, err
	}
	images, cleanup := writeTempImages(req.Images)
	defer cleanup()

	model := req.Model
	if model == "" {
		model = c.Model()
	}
	effort := c.effortFor(req.Effort, model)
	// The server is shared by every channel; a channel's environment
	// (PIGEON_OUTBOX) goes in as a per-thread config override.
	cfg := map[string]any{}
	for _, kv := range req.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			cfg["shell_environment_policy.set."+k] = v
		}
	}
	params := map[string]any{
		"cwd":            workDir(req.Dir),
		"approvalPolicy": "never",
		"sandbox":        "danger-full-access",
		"config":         cfg,
	}
	if model != "" {
		params["model"] = model
	}

	if req.OnStatus != nil {
		req.OnStatus(i18n.T("💭 codex starting..."))
	}
	var raw json.RawMessage
	var err error
	if req.SessionID == "" {
		if req.SystemPrompt != "" && !req.KeepPrompt {
			params["developerInstructions"] = req.SystemPrompt
		}
		raw, err = srv.call(ctx, "thread/start", params)
	} else {
		params["threadId"] = req.SessionID
		params["excludeTurns"] = true
		raw, err = srv.call(ctx, "thread/resume", params)
	}
	if err != nil {
		msg := err.Error()
		switch {
		case strings.Contains(msg, "no rollout found"), strings.Contains(msg, "not found"):
			return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, msg)
		case strings.Contains(msg, "active writer"):
			return nil, fmt.Errorf("%w: %s", ErrSessionBusy, msg)
		case errors.Is(err, errNoCodexServer):
			return nil, err
		}
		return nil, fmt.Errorf("codex app server: %w", err)
	}
	var started struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model string `json:"model"`
	}
	json.Unmarshal(raw, &started)
	if started.Thread.ID == "" {
		return nil, fmt.Errorf("codex app server: no thread in reply")
	}
	if req.SessionID == "" && req.Name != "" {
		// The name the Codex app and its session list show.
		if _, err := srv.call(ctx, "thread/name/set", map[string]any{"threadId": started.Thread.ID, "name": req.Name}); err != nil {
			slog.Warn("could not name the codex session", "thread", started.Thread.ID, "error", err)
		}
	}

	r := &codexRun{
		srv:      srv,
		call:     srv.call,
		thread:   started.Thread.ID,
		q:        newNoteQueue(),
		onStatus: req.OnStatus,
		tasks:    newTaskTracker(req.OnStatus),
		workers:  map[string]*codexWorker{},
		prompts:  map[string]string{},
	}
	srv.watch(r.thread, r.q)
	srv.setRun(r.thread, r)
	defer func() {
		srv.setRun(r.thread, nil)
		threads := []string{r.thread}
		running := false
		for id, w := range r.workers {
			threads = append(threads, id)
			running = running || w.running
		}
		srv.unwatch(threads...)
		// Let go of an idle thread, so the session can be opened elsewhere
		// (a terminal, the Codex app) — a loaded thread holds its writer.
		// One with workers still running stays loaded: they live in it.
		if !running {
			uctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			srv.call(uctx, "thread/unsubscribe", map[string]any{"threadId": r.thread})
			cancel()
		}
	}()
	if req.SessionID != "" {
		r.adoptRunningWorkers(ctx)
	}

	slog.Info("codex turn", "thread", r.thread, "model", started.Model, "effort", effort)
	r.mu.Lock()
	err = r.startTurnLocked(ctx, textInput(req.Message, images), model, effort)
	r.begun = err == nil
	r.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("codex app server: turn/start: %w", err)
	}
	if req.OnLive != nil {
		req.OnLive(r.thread)
	}

	resp, err := r.loop(ctx)
	if resp != nil {
		resp.Model = started.Model
		if resp.Model == "" {
			resp.Model = model
		}
		resp.Limits = codexLimits(r.thread)
	}
	return resp, err
}

// adoptRunningWorkers picks up sub-agents of this thread still running in
// the server — started by an earlier run (before a restart, or one that
// was cancelled) — so this run waits for them and reports them too.
func (r *codexRun) adoptRunningWorkers(ctx context.Context) {
	raw, err := r.call(ctx, "thread/loaded/list", map[string]any{})
	if err != nil {
		return
	}
	var list struct {
		Data []string `json:"data"`
	}
	json.Unmarshal(raw, &list)
	for _, id := range list.Data {
		if id == r.thread {
			continue
		}
		raw, err := r.call(ctx, "thread/read", map[string]any{"threadId": id, "includeTurns": false})
		if err != nil {
			continue
		}
		var t struct {
			Thread struct {
				ParentThreadID string `json:"parentThreadId"`
				AgentNickname  string `json:"agentNickname"`
				Preview        string `json:"preview"`
				Status         struct {
					Type string `json:"type"`
				} `json:"status"`
			} `json:"thread"`
		}
		json.Unmarshal(raw, &t)
		if t.Thread.ParentThreadID != r.thread || t.Thread.Status.Type != "active" {
			continue
		}
		r.mu.Lock()
		r.addWorkerLocked(id, t.Thread.AgentNickname, t.Thread.Preview)
		r.mu.Unlock()
	}
}

func (r *codexRun) startTurnLocked(ctx context.Context, input []map[string]any, model, effort string) error {
	params := map[string]any{"threadId": r.thread, "input": input}
	if model != "" {
		params["model"] = model
	}
	if effort != "" {
		params["effort"] = effort // holds for the turns after it, too
	}
	raw, err := r.call(ctx, "turn/start", params)
	if err != nil {
		return err
	}
	var t struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	json.Unmarshal(raw, &t)
	r.turn = t.Turn.ID
	return nil
}

// steer hands a message to the run: into the active turn, or as a new
// turn while the agent is idle waiting on its workers. False once the
// run has ended — the caller queues the message instead.
func (r *codexRun) steer(text string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || !r.begun {
		return false
	}
	if r.turn != "" {
		_, err := r.call(ctx, "turn/steer", map[string]any{
			"threadId": r.thread, "expectedTurnId": r.turn, "input": textInput(text, nil),
		})
		if err == nil {
			return true
		}
	}
	return r.startTurnLocked(ctx, textInput(text, nil), "", "") == nil
}

func (r *codexRun) loop(ctx context.Context) (*Response, error) {
	for {
		select {
		case <-ctx.Done():
			r.mu.Lock()
			r.closed = true
			turn := r.turn
			r.mu.Unlock()
			if turn != "" {
				ictx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				r.call(ictx, "turn/interrupt", map[string]any{"threadId": r.thread, "turnId": turn})
				cancel()
			}
			return r.response(), ctx.Err()
		case <-r.q.ready:
		}
		for _, n := range r.q.drain() {
			done, err := r.handle(ctx, n)
			if err != nil {
				return r.response(), err
			}
			if done {
				return r.response(), nil
			}
		}
	}
}

// codexItem is the part of a ThreadItem the run reads.
type codexItem struct {
	Type             string                     `json:"type"`
	ID               string                     `json:"id"`
	Text             string                     `json:"text"`
	Command          string                     `json:"command"`
	Server           string                     `json:"server"`
	Tool             string                     `json:"tool"`
	Query            string                     `json:"query"`
	Kind             string                     `json:"kind"`
	AgentThreadID    string                     `json:"agentThreadId"`
	AgentPath        string                     `json:"agentPath"`
	Prompt           string                     `json:"prompt"`
	ReceiverThreadID []string                   `json:"receiverThreadIds"`
	AgentsStates     map[string]json.RawMessage `json:"agentsStates"`
	CommandActions   []codexAction              `json:"commandActions"`
	Changes          []fileChange               `json:"changes"`
	Path             string                     `json:"path"`      // imageView: the picture looked at
	SavedPath        string                     `json:"savedPath"` // imageGeneration: the picture made
}

// step says what a started item does, for the progress view.
func (it codexItem) step() (Step, bool) {
	switch it.Type {
	case "commandExecution":
		return codexCommandStep(it.Command, it.CommandActions), true
	case "fileChange":
		return fileChangeStep(it.Changes), true
	case "mcpToolCall":
		return Step{Icon: "🔌", Target: it.Tool}, true
	case "webSearch":
		if it.Query == "" {
			return Step{Icon: "🌐", Target: i18n.T("web"), Verb: VerbSearch}, true
		}
		return Step{Icon: "🌐", Target: "'" + it.Query + "'", Verb: VerbSearch}, true
	}
	return Step{}, false
}

// handle applies one notification. done means the run is over.
func (r *codexRun) handle(ctx context.Context, n codexNote) (bool, error) {
	if n.Method == "pigeon/disconnected" {
		return false, fmt.Errorf("%w: codex app server connection lost", ErrRunFailed)
	}
	var p struct {
		Item   codexItem `json:"item"`
		TurnID string    `json:"turnId"`
		Turn   struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"turn"`
		Plan []struct {
			Step   string `json:"step"`
			Status string `json:"status"`
		} `json:"plan"`
		TokenUsage struct {
			Last struct {
				InputTokens  int `json:"inputTokens"`
				OutputTokens int `json:"outputTokens"`
			} `json:"last"`
		} `json:"tokenUsage"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		WillRetry bool `json:"willRetry"`
	}
	json.Unmarshal(n.Params, &p)

	r.mu.Lock()
	defer r.mu.Unlock()

	if n.thread != r.thread {
		r.workerNoteLocked(n.thread, n.Method, p.Item)
		return false, nil
	}

	switch n.Method {
	case "item/started":
		if step, ok := p.Item.step(); ok {
			emitStep(r.onStatus, step)
		} else if p.Item.Type == "reasoning" {
			r.status("💭 thinking...")
		}
	case "item/completed":
		r.itemDoneLocked(ctx, p.Item)
	case "turn/plan/updated":
		todos := make([]Todo, 0, len(p.Plan))
		for _, s := range p.Plan {
			status := s.Status
			if status == "inProgress" {
				status = "in_progress"
			}
			todos = append(todos, Todo{Text: s.Step, Status: status})
		}
		emitTodos(r.onStatus, todos)
	case "thread/tokenUsage/updated":
		r.usage.PromptTokens += p.TokenUsage.Last.InputTokens
		r.usage.OutputTokens += p.TokenUsage.Last.OutputTokens
		r.usage.TotalTokens = r.usage.PromptTokens + r.usage.OutputTokens
	case "error":
		if !p.WillRetry && p.Error.Message != "" {
			r.fatal = p.Error.Message
		}
	case "turn/completed":
		if r.turn == p.Turn.ID {
			r.turn = ""
		}
		if p.Turn.Status == "failed" && p.Turn.Error != nil && p.Turn.Error.Message != "" {
			r.fatal = p.Turn.Error.Message
		}
		return r.afterTurnLocked(ctx)
	}
	return false, nil
}

// itemDoneLocked records a finished item of the agent's own thread.
func (r *codexRun) itemDoneLocked(ctx context.Context, it codexItem) {
	switch it.Type {
	case "imageView":
		emitImage(r.onStatus, it.Path)
	case "imageGeneration":
		emitImage(r.onStatus, it.SavedPath)
	case "agentMessage":
		if strings.TrimSpace(it.Text) != "" {
			r.said = append(r.said, it.Text)
			r.status("TURN_RESULT:" + it.Text)
		}
	case "commandExecution":
		r.tools.add("shell")
		r.status("TOOL_END:" + i18n.T("⚙ Tool done, next step..."))
	case "fileChange":
		r.tools.add("edit")
		r.status("TOOL_END:" + i18n.T("⚙ File edit done"))
	case "mcpToolCall":
		r.tools.add(it.Server + "." + it.Tool)
		r.status("TOOL_END:" + i18n.T("⚙ Tool done, next step..."))
	case "webSearch":
		r.tools.add("web_search")
	case "collabAgentToolCall":
		r.tools.add("sub-agent")
		if it.Prompt != "" {
			for _, id := range it.ReceiverThreadID {
				r.prompts[id] = it.Prompt
				if t, ok := r.tasks.tasks[id]; ok && t.Description == "" {
					t.Description = firstLine(it.Prompt)
					r.tasks.emit()
				}
			}
		}
	case "subAgentActivity":
		switch it.Kind {
		case "started":
			r.addWorkerLocked(it.AgentThreadID, it.AgentPath, r.prompts[it.AgentThreadID])
		case "completed", "interrupted":
			r.workerDoneLocked(ctx, it.AgentThreadID, it.AgentPath)
		}
	}
}

func (r *codexRun) addWorkerLocked(id, agentPath, task string) {
	if id == "" {
		return
	}
	if w, ok := r.workers[id]; ok && w.running {
		return
	}
	r.workers[id] = &codexWorker{path: agentPath, running: true}
	if r.srv != nil {
		r.srv.watch(id, r.q)
	}
	t := r.tasks.upsert(id)
	t.Kind, t.Background = "agent", true
	t.Agent = path.Base(agentPath)
	if t.Agent == "." || t.Agent == "/" || t.Agent == "" {
		t.Agent = "worker"
	}
	if task != "" {
		t.Description = firstLine(task)
	}
	r.tasks.emit()
}

// workerDoneLocked marks a worker finished. With the agent idle, it is
// asked to report straight away.
func (r *codexRun) workerDoneLocked(ctx context.Context, id, agentPath string) {
	w, ok := r.workers[id]
	if ok && !w.running {
		return
	}
	if !ok {
		w = &codexWorker{path: agentPath}
		r.workers[id] = w
	}
	w.running = false
	r.finished = append(r.finished, w.path)
	r.tasks.remove(id)
	r.tasks.emit()
	if r.turn == "" && !r.closed {
		r.reportLocked(ctx)
	}
}

// workerNoteLocked shows what a worker is doing, from its own thread.
func (r *codexRun) workerNoteLocked(thread, method string, it codexItem) {
	t, ok := r.tasks.tasks[thread]
	if !ok {
		return
	}
	switch {
	case method == "item/started" && it.Type != "agentMessage" && it.Type != "reasoning":
		step, ok := it.step()
		if !ok {
			return
		}
		t.Activity = step.Text(0)
	case method == "item/completed" && it.Type == "agentMessage" && strings.TrimSpace(it.Text) != "":
		t.Activity = truncateRunes(firstLine(it.Text), 60)
	case method == "item/completed" && (it.Type == "commandExecution" || it.Type == "fileChange" || it.Type == "mcpToolCall"):
		t.Tools++
	default:
		return
	}
	r.tasks.emit()
}

// afterTurnLocked decides what follows the agent's turn: wait for
// workers, have it report finished ones, or end the run.
func (r *codexRun) afterTurnLocked(ctx context.Context) (bool, error) {
	if r.turn != "" {
		return false, nil // a steered message already started the next turn
	}
	running := 0
	for _, w := range r.workers {
		if w.running {
			running++
		}
	}
	if len(r.finished) > 0 && !r.closed {
		r.reportLocked(ctx)
		return false, nil
	}
	if running > 0 {
		r.status(i18n.F("⏳ %d workers running — the agent reports when they finish", running))
		return false, nil
	}
	r.closed = true
	if r.fatal != "" && len(r.said) == 0 {
		return true, fmt.Errorf("%w: %s", ErrRunFailed, r.fatal)
	}
	if len(r.said) == 0 {
		return true, fmt.Errorf("codex produced no answer")
	}
	return true, nil
}

// reportLocked starts a turn for the agent to report finished workers.
func (r *codexRun) reportLocked(ctx context.Context) {
	names := make([]string, 0, len(r.finished))
	for _, p := range r.finished {
		names = append(names, path.Base(p))
	}
	r.finished = nil
	running := 0
	for _, w := range r.workers {
		if w.running {
			running++
		}
	}
	msg := fmt.Sprintf("[pigeon-claw] Sub-agent work finished: %s. Check the results and report them to the user.", strings.Join(names, ", "))
	if running > 0 {
		msg += fmt.Sprintf(" %d more are still running; don't wait for them — report what is done so far. You will be told when they finish.", running)
	}
	r.status(i18n.T("📨 Asked the agent to report on workers: ") + strings.Join(names, ", "))
	if err := r.startTurnLocked(ctx, textInput(msg, nil), "", ""); err != nil {
		slog.Warn("codex report turn failed", "thread", r.thread, "error", err)
	}
}

func (r *codexRun) response() *Response {
	r.mu.Lock()
	defer r.mu.Unlock()
	return &Response{
		Content:   strings.Join(r.said, "\n\n"),
		Usage:     r.usage,
		ToolsRun:  r.tools.list,
		SessionID: r.thread,
	}
}

func truncateRunes(s string, n int) string {
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return string(rs[:n]) + "…"
}

// StopWorkers interrupts every sub-agent of sessionID still working in the
// server — what `!cancel all` adds to cancelling the turn. It returns how
// many it stopped.
func (c *CodexCLI) StopWorkers(ctx context.Context, sessionID string) (int, error) {
	srv := c.appServer()
	if err := srv.ensure(ctx); err != nil {
		return 0, err
	}
	raw, err := srv.call(ctx, "thread/loaded/list", map[string]any{})
	if err != nil {
		return 0, err
	}
	var list struct {
		Data []string `json:"data"`
	}
	json.Unmarshal(raw, &list)
	stopped := 0
	for _, id := range list.Data {
		raw, err := srv.call(ctx, "thread/read", map[string]any{"threadId": id, "includeTurns": true})
		if err != nil {
			continue
		}
		var t struct {
			Thread struct {
				ParentThreadID string `json:"parentThreadId"`
				Turns          []struct {
					ID     string `json:"id"`
					Status string `json:"status"`
				} `json:"turns"`
			} `json:"thread"`
		}
		json.Unmarshal(raw, &t)
		if t.Thread.ParentThreadID != sessionID {
			continue
		}
		for _, turn := range t.Thread.Turns {
			if turn.Status != "inProgress" {
				continue
			}
			if _, err := srv.call(ctx, "turn/interrupt", map[string]any{"threadId": id, "turnId": turn.ID}); err == nil {
				stopped++
			}
		}
	}
	return stopped, nil
}
