package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type ClaudeCLI struct {
	modelSetting
	models   modelCache
	fallback string

	steerMu  sync.Mutex
	steering map[string]*steerSession // sessionID → live run accepting stdin input
}

// NewClaudeCLI builds the provider. An empty model means "whatever the CLI
// is configured to run" — no --model flag is passed, so the choice follows
// the user's Claude Code settings instead of being pinned here.
func NewClaudeCLI(model, fallback string) *ClaudeCLI {
	return &ClaudeCLI{modelSetting: newModelSetting(model), fallback: fallback, steering: make(map[string]*steerSession)}
}

// steerSession tracks a live CLI run started with --input-format
// stream-json, whose stdin stays open so additional user messages can
// be injected while it works.
//
// stdin closes once a result event arrives and no background work is
// left: a response means the request is complete. The CLI never exits on
// its own while stdin is open, and idle-stream events keep arriving after
// a result, so "wait for quiet" never ends — what decides is the list of
// background tasks the CLI reports. While sub-agents or jobs it sent to
// the background still run, stdin stays open: when one finishes the CLI
// starts a turn by itself to take in the result, and that turn's answer
// is delivered like any other. Closing is safe for messages steered
// before the result: they were either merged into the running turn and
// answered by it, or are still buffered in the pipe — the CLI drains and
// answers them before exiting on EOF (verified against claude CLI
// 2.1.172). Messages arriving after the close start a fresh request via
// --resume.
type steerSession struct {
	mu     sync.Mutex
	stdin  io.WriteCloser
	closed bool
}

// writeUserMessage writes one stream-json user message line. Callers
// must hold ss.mu.
func (ss *steerSession) writeUserMessage(text string) error {
	payload := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": []map[string]any{{"type": "text", "text": text}},
		},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = ss.stdin.Write(append(b, '\n'))
	return err
}

// steer injects an extra user message into the running CLI. Returns
// false if the run already finished or is shutting down.
func (ss *steerSession) steer(text string) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.closed {
		return false
	}
	if err := ss.writeUserMessage(text); err != nil {
		return false
	}
	return true
}

// shutdown closes stdin so the CLI exits once it has drained any
// remaining buffered input. Idempotent.
func (ss *steerSession) shutdown() {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.closed {
		return
	}
	ss.closed = true
	ss.stdin.Close()
}

func (c *ClaudeCLI) registerSteer(sessionID string, ss *steerSession) {
	c.steerMu.Lock()
	c.steering[sessionID] = ss
	c.steerMu.Unlock()
}

func (c *ClaudeCLI) unregisterSteer(sessionID string, ss *steerSession) {
	c.steerMu.Lock()
	if c.steering[sessionID] == ss {
		delete(c.steering, sessionID)
	}
	c.steerMu.Unlock()
	ss.shutdown()
}

// Steer implements provider.Steerable: delivers an additional user
// message to the live run for sessionID, if one exists.
func (c *ClaudeCLI) Steer(sessionID, message string) bool {
	c.steerMu.Lock()
	ss := c.steering[sessionID]
	c.steerMu.Unlock()
	if ss == nil {
		return false
	}
	return ss.steer(message)
}

// modelArgs returns the model flags for a run. Both are omitted when unset:
// passing no --model is what lets the CLI run its own configured model, and
// pinning a fallback here would override that choice on the retry too.
func (c *ClaudeCLI) modelArgs(model string) []string {
	var args []string
	if model == "" {
		model = c.Model()
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if c.fallback != "" {
		args = append(args, "--fallback-model", c.fallback)
	}
	return args
}

func (c *ClaudeCLI) Name() string         { return "claude-cli" }
func (c *ClaudeCLI) SupportsImages() bool { return true }

func (c *ClaudeCLI) Send(ctx context.Context, systemPrompt string, messages []Message, tools []Tool) (*Response, error) {
	return c.SendWithStatus(ctx, systemPrompt, messages, tools, nil)
}

func (c *ClaudeCLI) SendWithSession(ctx context.Context, req SessionRequest) (*Response, error) {
	claudeBin := findClaudeBin()

	// Claude reads attached images with its Read tool, so hand it paths.
	tmpFiles, cleanup := writeTempImages(req.Images)
	defer cleanup()
	finalMessage := withImageNote(req.Message, tmpFiles)

	sessionID := req.SessionID
	resume := sessionID != ""
	if !resume {
		sessionID = NewSessionID()
	}

	// stream-json input mode: the prompt goes through stdin instead of
	// argv, and stdin stays open so follow-up messages can be steered
	// into the run while it works (see Steer).
	args := []string{
		"-p",
		"--dangerously-skip-permissions",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
	}
	args = append(args, c.modelArgs(req.Model)...)
	if resume {
		args = append(args, "--resume", sessionID)
	} else {
		args = append(args, "--session-id", sessionID)
		if req.Name != "" {
			args = append(args, "--name", req.Name)
		}
	}
	// Passed on every turn, not just the first. The CLI snapshots the
	// first one and reuses it, but drops the snapshot when it compacts the
	// conversation — a resumed long session would otherwise fall back to
	// the stock prompt and lose pigeon-claw's instructions.
	if req.SystemPrompt != "" && !req.KeepPrompt {
		args = append(args, "--system-prompt", req.SystemPrompt)
	}

	cmd := exec.CommandContext(ctx, claudeBin, args...)
	// A fixed working directory keeps every session under the same
	// project path (~/.claude/projects/-Users-{user}/), where --resume
	// looks for it.
	cmd.Dir = workDir(req.Dir)
	cmd.Env = agentEnv(req.Env...)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	ss := &steerSession{stdin: stdin}
	c.registerSteer(sessionID, ss)
	defer c.unregisterSteer(sessionID, ss)

	// Write the first message asynchronously — a large message (e.g. a
	// conversation handed over from another agent) could exceed the pipe
	// buffer and block until the CLI starts reading.
	go func() {
		ss.mu.Lock()
		defer ss.mu.Unlock()
		ss.writeUserMessage(finalMessage)
	}()

	resp, err := c.executeCmd(ctx, cmd, req.OnStatus, ss)
	if errors.Is(err, ErrSessionNotFound) {
		return nil, err
	}
	// The session exists from here on even if the run failed: report it
	// so a cancelled or failed turn doesn't throw the conversation away.
	if resp == nil {
		resp = &Response{}
		if err == nil {
			return resp, nil
		}
	}
	resp.SessionID = sessionID
	return resp, err
}

func (c *ClaudeCLI) SendWithStatus(ctx context.Context, systemPrompt string, messages []Message, tools []Tool, onStatus StatusCallback) (*Response, error) {
	prompt := c.buildPrompt(systemPrompt, messages)
	claudeBin := findClaudeBin()

	args := []string{
		"-p", prompt,
		"--dangerously-skip-permissions",
		"--output-format", "stream-json",
		"--verbose",
	}
	args = append(args, c.modelArgs("")...)

	cmd := exec.CommandContext(ctx, claudeBin, args...)

	return c.executeCmd(ctx, cmd, onStatus, nil)
}

// executeCmd runs the CLI and streams its stream-json output. When ss
// is non-nil the run accepts steered messages: each result event is
// pushed to the caller immediately via a TURN_RESULT status, and the
// first result closes stdin so the CLI exits after draining any
// buffered steered messages.
// pendingCheckEvery is how often a run waiting on background work checks
// whether it is really still going; pendingKillAfter is how long the CLI
// then gets to exit on its own.
var (
	pendingCheckEvery = time.Minute
	pendingKillAfter  = 2 * time.Minute
)

func (c *ClaudeCLI) executeCmd(ctx context.Context, cmd *exec.Cmd, onStatus StatusCallback, ss *steerSession) (*Response, error) {
	// Put claude-cli in its own process group so a cancel signals JUST
	// it, not the processes it spawned. Claude itself still stops the
	// background commands it started when it exits on SIGTERM, so a
	// restart ends them too; only what the agent detached (nohup, setsid)
	// keeps running.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}

	var stderrBuf strings.Builder
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start claude cli: %w", err)
	}

	cliPID := cmd.Process.Pid

	// When ctx is cancelled, send SIGTERM to ONLY the claude-cli process
	// (not the whole process group); it winds down what it started.
	ctxDone := make(chan struct{})
	defer close(ctxDone)
	go func() {
		select {
		case <-ctx.Done():
			_ = syscall.Kill(cliPID, syscall.SIGTERM)
		case <-ctxDone:
		}
	}()

	if onStatus != nil {
		onStatus(fmt.Sprintf("🚀 CLI started (PID %d)", cliPID))
	}

	var finalText strings.Builder
	// post sends the agent's words to the channel the moment they are
	// written. Claude talks between tool calls ("checking X first", an
	// answer to a steered question) while the turn goes on, sometimes for
	// a long time; holding that until the turn's result loses it.
	var lastPosted string
	post := func(text string) {
		if finalText.Len() > 0 {
			finalText.WriteString("\n\n")
		}
		finalText.WriteString(text)
		lastPosted = text
		onStatus("TURN_RESULT:" + text)
	}
	var totalInput, totalOutput int
	var errSubtype string // set by a result event that failed without text
	var runModel string   // model reported by the CLI for this run
	var sessionMissing bool
	limits := map[string]RateLimit{}

	// Tool usage, in first-use order — the caller reports it so the user
	// can see what the run actually did.
	var toolsRun []ToolUse
	toolIdx := map[string]int{}
	countTool := func(name string) {
		if i, ok := toolIdx[name]; ok {
			toolsRun[i].Count++
			return
		}
		toolIdx[name] = len(toolsRun)
		toolsRun = append(toolsRun, ToolUse{Name: name, Count: 1})
	}

	// Lines have no length limit: when the agent opens an image, the whole
	// picture comes on one line. A 1MB cap used to stop reading right
	// there — every answer after it was lost and the run never ended.
	reader := bufio.NewReaderSize(stdout, 1<<20)
	var readErr error

	// Sub-agents and background jobs, shown to the user and deciding when
	// the run may end (see steerSession).
	tasks := newTaskTracker(onStatus)
	var turns atomic.Int64 // turns started; a pending close checks it
	waiting := false       // a result is out, background work is not
	// While the run waits on background work, check now and then whether
	// it is really still going (see agentsFinishedOnDisk). The tracker
	// belongs to this loop; the check reads a copy.
	var pendingMu sync.Mutex
	var pending []Task
	var runSession string
	setPending := func() {
		pendingMu.Lock()
		pending = tasks.pendingList()
		pendingMu.Unlock()
	}
	watchDone := make(chan struct{})
	defer close(watchDone)
	watching := false
	checkEvery, killAfter := pendingCheckEvery, pendingKillAfter
	watchPending := func() {
		if watching || ss == nil {
			return
		}
		watching = true
		go func() {
			tick := time.NewTicker(checkEvery)
			defer tick.Stop()
			for {
				select {
				case <-watchDone:
					return
				case <-tick.C:
				}
				pendingMu.Lock()
				snap, sid := append([]Task(nil), pending...), runSession
				pendingMu.Unlock()
				if len(snap) == 0 || !agentsFinishedOnDisk(sid, snap) {
					continue
				}
				slog.Warn("claude run waited on sub-agents that had already finished; ending it",
					"session_id", sid, "tasks", taskIDs(snap))
				ss.shutdown()
				// If the CLI still waits on them itself, stop it.
				select {
				case <-watchDone:
				case <-time.After(killAfter):
					if cmd.Process != nil {
						cmd.Process.Kill()
					}
				}
				return
			}
		}()
	}
	closeIfIdle := func() {
		// The last background job finished: the CLI should start a turn
		// to report it. If none starts, end the run anyway.
		gen := turns.Load()
		time.AfterFunc(2*time.Minute, func() {
			if turns.Load() == gen {
				ss.shutdown()
			}
		})
	}

	for readErr == nil {
		raw, err := reader.ReadBytes('\n')
		readErr = err
		line := strings.TrimRight(string(raw), "\r\n")
		if line == "" {
			continue
		}

		var event struct {
			Type      string `json:"type"`
			SessionID string `json:"session_id"`
			// Set on events from inside a sub-agent.
			ParentToolUseID string `json:"parent_tool_use_id"`
			Content         string `json:"content"`
			Message         struct {
				Model   string `json:"model"`
				Content []struct {
					Type  string          `json:"type"`
					Text  string          `json:"text"`
					Name  string          `json:"name"`
					Input json.RawMessage `json:"input"`
				} `json:"content"`
				StopReason *string `json:"stop_reason"`
			} `json:"message"`
			ToolUseResult struct {
				Content string `json:"content"`
			} `json:"tool_use_result"`
			Usage struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
			ResultText    string          `json:"result"`
			NumTurns      *int            `json:"num_turns"`
			Subtype       string          `json:"subtype"`
			IsError       bool            `json:"is_error"`
			RateLimitInfo json.RawMessage `json:"rate_limit_info"`
			// Set when the run never started; "resume_target_not_found"
			// means --resume named a session that does not exist.
			StartupFailure string `json:"startup_failure_reason"`
		}

		if err := json.Unmarshal([]byte(line), &event); err != nil {
			continue
		}

		if event.SessionID != "" {
			pendingMu.Lock()
			runSession = event.SessionID
			pendingMu.Unlock()
		}
		switch event.Type {
		case "system":
			if tasks.handleClaude([]byte(line)) && waiting {
				setPending()
			}
			if ss != nil && waiting && tasks.pendingBackground() == 0 {
				waiting = false
				closeIfIdle()
			}
		case "rate_limit_event":
			for _, l := range parseClaudeRateLimit(event.RateLimitInfo) {
				limits[l.Window] = l
			}
		case "assistant":
			// The model that actually answered — which is not necessarily
			// the configured one, since the CLI picks its own default when
			// none is pinned and may switch to the fallback mid-run.
			if event.Message.Model != "" && event.ParentToolUseID == "" {
				runModel = event.Message.Model
			}
			if event.ParentToolUseID == "" {
				turns.Add(1)
			}
			sub := ""
			if event.ParentToolUseID != "" {
				sub = "🧵 "
			}

			// Parse tool_use from message.content array
			reported := false
			for _, block := range event.Message.Content {
				if block.Type == "tool_use" && block.Name != "" {
					countTool(block.Name)
					if block.Name == "TaskStop" || block.Name == "KillShell" || block.Name == "KillBash" {
						var in struct {
							TaskID  string `json:"task_id"`
							ShellID string `json:"shell_id"`
						}
						json.Unmarshal(block.Input, &in)
						tasks.stop(firstOf(in.TaskID, in.ShellID))
					}
					if block.Name == "TodoWrite" && event.ParentToolUseID == "" {
						emitTodos(onStatus, claudeTodos(block.Input))
					}
					if onStatus == nil {
						continue
					}
					var input map[string]any
					json.Unmarshal(block.Input, &input)
					if step, ok := claudeStep(block.Name, input); ok {
						step.Sub = event.ParentToolUseID != ""
						emitStep(onStatus, step)
					} else {
						onStatus("TOOL_START:" + sub + "🔧 " + block.Name)
					}
					// A picture the agent itself opens goes to the chat too.
					// Sub-agents open pictures by the hundred; theirs stay out.
					if block.Name == "Read" && event.ParentToolUseID == "" {
						if path, ok := input["file_path"].(string); ok {
							emitImage(onStatus, path)
						}
					}
					reported = true
				} else if block.Type == "text" && block.Text != "" && onStatus != nil {
					if ss != nil && event.ParentToolUseID == "" && strings.TrimSpace(block.Text) != "" {
						post(block.Text)
					}
					onStatus("✍ writing...")
					reported = true
				}
			}
			if !reported && onStatus != nil {
				onStatus("💭 thinking...")
			}
		case "user":
			// Tool result returned — signal handler to resume idle checks.
			if onStatus != nil {
				onStatus("TOOL_END:⚙ tool 완료, 다음 단계...")
			}
		case "result":
			// One user turn completed. Multiple result events arrive
			// when messages were steered into the run.
			//
			// A failed run (error_max_turns, error_during_execution, ...)
			// omits the result field entirely, so an empty text here means
			// there is no answer to deliver — remember why, and never
			// report it as a completed turn.
			// Resuming a session whose last run was cut off, the CLI first
			// settles what that run left behind (a stopped background
			// job's notice) and reports an empty result for it — no model
			// turn, before it reads our message. That is not our answer:
			// taking it for one closed the run to further messages.
			if ss != nil && !event.IsError && event.ResultText == "" && event.NumTurns != nil && *event.NumTurns == 0 {
				continue
			}
			totalInput += event.Usage.InputTokens
			totalOutput += event.Usage.OutputTokens
			if event.StartupFailure == "resume_target_not_found" {
				sessionMissing = true
			}
			if event.ResultText == "" {
				if event.IsError && errSubtype == "" {
					errSubtype = event.Subtype
					if errSubtype == "" {
						errSubtype = "unknown error"
					}
				}
			} else if ss != nil && onStatus != nil {
				// The result repeats the turn's last message, which
				// went out as it was written.
				if strings.TrimSpace(event.ResultText) != strings.TrimSpace(lastPosted) {
					post(event.ResultText)
				}
			} else {
				if finalText.Len() > 0 {
					finalText.WriteString("\n\n")
				}
				finalText.WriteString(event.ResultText)
			}
			lastPosted = ""
			tasks.endTurn()
			if ss != nil {
				if n := tasks.pendingBackground(); n > 0 {
					// The agent is waiting on background work: keep
					// the run open so it hears back and reports.
					waiting = true
					setPending()
					watchPending()
					slog.Info("claude run waiting on background work", "tasks", taskIDs(tasks.pendingList()))
					if onStatus != nil {
						onStatus(fmt.Sprintf("⏳ 백그라운드 작업 %d개 진행 중 — 끝나면 에이전트가 이어서 보고합니다", n))
					}
				} else {
					// A response is out — the request is complete.
					// Close stdin now; buffered steered messages still
					// drain and stream their own results before exit.
					ss.shutdown()
				}
			}
		default:
			if event.Content != "" {
				finalText.WriteString(event.Content)
			}
		}
	}

	if readErr != nil && readErr != io.EOF {
		slog.Warn("reading claude output failed", "error", readErr)
	}
	// Drain what is left so the CLI never blocks on a full pipe.
	io.Copy(io.Discard, stdout)
	waitErr := cmd.Wait()
	if sessionMissing || strings.Contains(stderrBuf.String(), "No conversation found") {
		return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, strings.TrimSpace(stderrBuf.String()))
	}
	if err := waitErr; err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("claude cli timed out")
		}
		text := finalText.String()
		if text != "" {
			return &Response{Content: text, ToolsRun: toolsRun, Model: runModel, Limits: sortedLimits(limits)}, nil
		}
		stderr := strings.TrimSpace(stderrBuf.String())
		if stderr != "" {
			return nil, fmt.Errorf("claude cli error: %w, stderr: %s", err, stderr)
		}
		return nil, fmt.Errorf("claude cli error: %w", err)
	}

	// Exited cleanly but produced no answer: report the failure instead
	// of returning an empty response the caller would silently drop.
	if finalText.Len() == 0 {
		if errSubtype != "" {
			return nil, fmt.Errorf("%w: %s", ErrRunFailed, errSubtype)
		}
		if stderr := strings.TrimSpace(stderrBuf.String()); stderr != "" {
			return nil, fmt.Errorf("claude cli produced no result, stderr: %s", stderr)
		}
		return nil, fmt.Errorf("claude cli produced no result")
	}

	return &Response{
		Content: finalText.String(),
		Usage: TokenUsage{
			PromptTokens: totalInput,
			OutputTokens: totalOutput,
			TotalTokens:  totalInput + totalOutput,
		},
		ToolsRun: toolsRun,
		Model:    runModel,
		Limits:   sortedLimits(limits),
	}, nil
}

// ClaudeInstalled reports whether the claude CLI can be run.
func ClaudeInstalled() bool { return binInstalled(findClaudeBin()) }

// FindClaudeBin returns the path to the claude CLI binary, checking common
// install locations before falling back to PATH lookup. Exported so other
// packages can locate the same binary this provider runs.
func FindClaudeBin() string { return findClaudeBin() }

func findClaudeBin() string {
	home, _ := os.UserHomeDir()
	paths := []string{
		home + "/.local/bin/claude",
		"/usr/local/bin/claude",
		"/opt/homebrew/bin/claude",
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "claude"
}

func (c *ClaudeCLI) buildPrompt(systemPrompt string, messages []Message) string {
	var sb strings.Builder

	sb.WriteString(systemPrompt)
	sb.WriteString("\n\n---\n\n")

	for _, msg := range messages {
		switch msg.Role {
		case RoleUser:
			sb.WriteString(fmt.Sprintf("User: %s\n", msg.Content))
		case RoleAssistant:
			sb.WriteString(fmt.Sprintf("Assistant: %s\n", msg.Content))
		}
	}

	return sb.String()
}
