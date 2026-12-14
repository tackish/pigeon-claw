package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// CodexCLI runs OpenAI's Codex CLI (`codex exec`) as an agent. Like the
// claude-cli provider it keeps the conversation in Codex's own session
// store and resumes it each turn with `codex exec resume <thread id>`.
type CodexCLI struct {
	modelSetting
	models modelCache

	srvOnce sync.Once
	srv     *codexServer
}

// appServer is the long-lived Codex server runs go through (codex_server.go).
func (c *CodexCLI) appServer() *codexServer {
	c.srvOnce.Do(func() { c.srv = newCodexServer() })
	return c.srv
}

// Steer hands a message to the run working on sessionID, if one is live.
func (c *CodexCLI) Steer(sessionID, message string) bool {
	if sessionID == "" {
		return false
	}
	r := c.appServer().run(sessionID)
	return r != nil && r.steer(message)
}

// NewCodexCLI builds the provider. An empty model passes no -m flag, so
// Codex runs whatever ~/.codex/config.toml selects.
func NewCodexCLI(model string) *CodexCLI {
	return &CodexCLI{modelSetting: newModelSetting(model)}
}

func (c *CodexCLI) Name() string         { return "codex-cli" }
func (c *CodexCLI) SupportsImages() bool { return true }

// FindCodexBin locates the codex binary.
func FindCodexBin() string {
	home, _ := os.UserHomeDir()
	return findBin("codex",
		home+"/.local/bin/codex",
		"/opt/homebrew/bin/codex",
		"/usr/local/bin/codex",
	)
}

// CodexInstalled reports whether the codex CLI can be run.
func CodexInstalled() bool { return binInstalled(FindCodexBin()) }

func (c *CodexCLI) Send(ctx context.Context, systemPrompt string, messages []Message, tools []Tool) (*Response, error) {
	return c.SendWithStatus(ctx, systemPrompt, messages, tools, nil)
}

// SendWithStatus runs a one-off session holding the whole history. Only
// reached if the router ever treats codex as a plain provider.
func (c *CodexCLI) SendWithStatus(ctx context.Context, systemPrompt string, messages []Message, tools []Tool, onStatus StatusCallback) (*Response, error) {
	var sb strings.Builder
	for _, m := range messages {
		switch m.Role {
		case RoleUser:
			sb.WriteString("User: " + m.Content + "\n")
		case RoleAssistant:
			sb.WriteString("Assistant: " + m.Content + "\n")
		}
	}
	return c.SendWithSession(ctx, SessionRequest{SystemPrompt: systemPrompt, Message: sb.String(), OnStatus: onStatus})
}

// SendWithSession runs the request on pigeon-claw's Codex app server,
// falling back to a one-off `codex exec` when the server is unavailable.
// PIGEON_CODEX_EXEC=1 forces exec.
func (c *CodexCLI) SendWithSession(ctx context.Context, req SessionRequest) (*Response, error) {
	if os.Getenv("PIGEON_CODEX_EXEC") != "1" {
		resp, err := c.sendViaServer(ctx, req)
		if !errors.Is(err, errNoCodexServer) {
			return resp, err
		}
		slog.Warn("codex app server unavailable, running codex exec", "error", err)
	}
	return c.sendViaExec(ctx, req)
}

// sendViaExec runs one turn as `codex exec`. Its sub-agents end with it.
func (c *CodexCLI) sendViaExec(ctx context.Context, req SessionRequest) (*Response, error) {
	images, cleanup := writeTempImages(req.Images)
	defer cleanup()

	message := req.Message
	if req.SessionID == "" {
		message = withInstructions(req.SystemPrompt, message)
	}

	model := req.Model
	if model == "" {
		model = c.Model()
	}
	args := codexArgs(req.SessionID, model, images)

	cmd := exec.CommandContext(ctx, FindCodexBin(), args...)
	cmd.Dir = workDir(req.Dir)
	cmd.Env = agentEnv(req.Env...)

	p := &codexStream{onStatus: req.OnStatus, threadID: req.SessionID}
	if req.OnStatus != nil {
		req.OnStatus("💭 codex 시작...")
	}
	stderr, waitErr := runJSONLines(ctx, cmd, message, p.handle)

	if strings.Contains(stderr, "already has an active writer") {
		return nil, fmt.Errorf("%w: %s", ErrSessionBusy, firstLine(stderr))
	}
	if strings.Contains(stderr, "no rollout found") || strings.Contains(p.fatal, "no rollout found") {
		return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, firstLine(stderr))
	}

	resp := p.response()
	if resp.Model == "" {
		resp.Model = model
	}
	resp.Limits = codexLimits(resp.SessionID)

	if ctx.Err() == context.DeadlineExceeded {
		return resp, fmt.Errorf("codex cli timed out")
	}
	if p.fatal != "" && resp.Content == "" {
		return resp, fmt.Errorf("%w: %s", ErrRunFailed, p.fatal)
	}
	if waitErr != nil && resp.Content == "" {
		if stderr != "" {
			return resp, fmt.Errorf("codex cli error: %w, stderr: %s", waitErr, lastLines(stderr, 5))
		}
		return resp, fmt.Errorf("codex cli error: %w", waitErr)
	}
	if resp.Content == "" {
		return resp, fmt.Errorf("codex cli produced no answer")
	}
	return resp, nil
}

// codexArgs builds the exec command line. The prompt goes in via stdin
// ("-") so a long handover message never hits the argv limit.
//
// Approvals and the sandbox are bypassed for the same reason claude-cli
// runs with --dangerously-skip-permissions: nobody is at the terminal to
// approve anything, and pigeon-claw exists to give the agent the machine.
func codexArgs(sessionID, model string, images []string) []string {
	args := []string{"exec"}
	if sessionID != "" {
		args = append(args, "resume")
	}
	args = append(args,
		"--json",
		"--skip-git-repo-check",
		"--dangerously-bypass-approvals-and-sandbox",
	)
	if model != "" {
		args = append(args, "-m", model)
	}
	for _, img := range images {
		args = append(args, "-i", img)
	}
	if sessionID != "" {
		args = append(args, sessionID)
	}
	return append(args, "-")
}

// codexStream folds `codex exec --json` events into a Response.
type codexStream struct {
	onStatus StatusCallback
	threadID string
	answer   string   // last agent message — Codex's final reply
	said     []string // every agent message, each posted as it arrives
	usage    TokenUsage
	tools    toolCounter
	fatal    string
	tasks    *taskTracker // sub-agents (spawn_agent), shown while they run
}

type codexEvent struct {
	Type     string `json:"type"`
	ThreadID string `json:"thread_id"`
	Message  string `json:"message"`
	Item     struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Command string `json:"command"`
		Server  string `json:"server"`
		Tool    string `json:"tool"`
		Query   string `json:"query"`
		Message string `json:"message"`
		Changes []struct {
			Path string `json:"path"`
		} `json:"changes"`
	} `json:"item"`
	Usage struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (p *codexStream) status(s string) {
	if p.onStatus != nil {
		p.onStatus(s)
	}
}

func (p *codexStream) handle(line []byte) {
	var ev codexEvent
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	if ev.Item.Type == "collab_tool_call" && (ev.Type == "item.started" || ev.Type == "item.completed") {
		var raw struct {
			Item json.RawMessage `json:"item"`
		}
		json.Unmarshal(line, &raw)
		if p.tasks == nil {
			p.tasks = newTaskTracker(p.onStatus)
		}
		p.tasks.handleCodex(raw.Item, ev.Type == "item.completed")
		if ev.Type == "item.completed" {
			p.tools.add("sub-agent")
		}
		return
	}
	if ev.Item.Type == "todo_list" {
		var raw struct {
			Item json.RawMessage `json:"item"`
		}
		json.Unmarshal(line, &raw)
		emitTodos(p.onStatus, codexTodos(raw.Item))
		return
	}
	switch ev.Type {
	case "thread.started":
		if ev.ThreadID != "" {
			p.threadID = ev.ThreadID
		}
	case "item.started":
		switch ev.Item.Type {
		case "command_execution":
			emitStep(p.onStatus, codexCommandStep(ev.Item.Command, nil))
		case "mcp_tool_call":
			emitStep(p.onStatus, Step{Icon: "🔌", Target: ev.Item.Tool})
		case "web_search":
			emitStep(p.onStatus, Step{Icon: "🌐", Target: "'" + ev.Item.Query + "'", Verb: "검색"})
		case "reasoning":
			p.status("💭 thinking...")
		}
	case "item.completed":
		switch ev.Item.Type {
		case "agent_message":
			if strings.TrimSpace(ev.Item.Text) != "" {
				p.answer = ev.Item.Text
				p.said = append(p.said, ev.Item.Text)
				// Codex talks mid-turn (progress, answers to questions)
				// while it keeps working — often for many minutes on
				// sub-agents. Post each message now, not at turn end.
				p.status("TURN_RESULT:" + ev.Item.Text)
			}
			p.status("✍ writing...")
		case "command_execution":
			p.tools.add("shell")
			p.status("TOOL_END:⚙ tool 완료, 다음 단계...")
		case "file_change":
			p.tools.add("edit")
			var paths []string
			for _, c := range ev.Item.Changes {
				paths = append(paths, c.Path)
			}
			emitStep(p.onStatus, fileChangeStep(paths))
			p.status("TOOL_END:⚙ 파일 수정 완료")
		case "mcp_tool_call":
			p.tools.add(ev.Item.Server + "." + ev.Item.Tool)
			p.status("TOOL_END:⚙ tool 완료, 다음 단계...")
		case "web_search":
			p.tools.add("web_search")
		case "error":
			// Codex reports warnings (e.g. config notices) as error items
			// and carries on — not a failure of the run.
		}
	case "turn.completed":
		p.usage.PromptTokens += ev.Usage.InputTokens
		p.usage.OutputTokens += ev.Usage.OutputTokens
		p.usage.TotalTokens = p.usage.PromptTokens + p.usage.OutputTokens
	case "turn.failed":
		p.fatal = ev.Error.Message
	case "error":
		if ev.Message != "" {
			p.fatal = ev.Message
		}
	}
}

func (p *codexStream) response() *Response {
	content := p.answer
	if p.onStatus != nil {
		// Every message was posted; the record keeps all of them.
		content = strings.Join(p.said, "\n\n")
	}
	return &Response{
		Content:   content,
		Usage:     p.usage,
		ToolsRun:  p.tools.list,
		SessionID: p.threadID,
	}
}

// ListModels asks the installed Codex which models it offers. Hidden
// models (internal reviewers, legacy entries) are left out, as Codex's
// own picker does.
func (c *CodexCLI) ListModels(ctx context.Context) ([]ModelInfo, error) {
	return c.models.get(codexModelStamp(), func() ([]ModelInfo, error) { return c.fetchModels(ctx) })
}

// RefreshModels asks Codex for its models again.
func (c *CodexCLI) RefreshModels(ctx context.Context) error {
	return c.models.refresh(codexModelStamp(), func() ([]ModelInfo, error) { return c.fetchModels(ctx) })
}

// codexModelStamp changes with a new login (a plan upgrade), which changes
// the models there are. Codex's own models_cache.json is left out: listing
// rewrites it, so every listing would look out of date at once.
func codexModelStamp() string {
	return fileStamp(filepath.Join(codexDir(), "auth.json"))
}

func (c *CodexCLI) fetchModels(ctx context.Context) ([]ModelInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, FindCodexBin(), "debug", "models").Output()
	if err != nil {
		return nil, fmt.Errorf("codex debug models: %w", err)
	}
	return parseCodexModels(out)
}

func parseCodexModels(out []byte) ([]ModelInfo, error) {
	var doc struct {
		Models []struct {
			Slug        string `json:"slug"`
			Description string `json:"description"`
			Visibility  string `json:"visibility"`
		} `json:"models"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("parse codex models: %w", err)
	}
	var models []ModelInfo
	for _, m := range doc.Models {
		if m.Slug == "" || m.Visibility == "hide" {
			continue
		}
		models = append(models, ModelInfo{ID: m.Slug, Desc: m.Description})
	}
	return models, nil
}

// modelCache remembers a lister's result: listing shells out to the CLI,
// and menus should open at once. The menus ask for a refresh whenever they
// are opened, so what is remembered does not expire by itself.
//
// stamp names the state the list depends on (see fileStamp); a different
// stamp lists again at once.
type modelCache struct {
	mu     sync.Mutex
	models []ModelInfo
	stamp  string
}

func (m *modelCache) get(stamp string, fetch func() ([]ModelInfo, error)) ([]ModelInfo, error) {
	m.mu.Lock()
	known, same := m.models, stamp == m.stamp
	m.mu.Unlock()
	if known != nil && same {
		return known, nil
	}
	if err := m.refresh(stamp, fetch); err != nil {
		if known != nil {
			return known, nil // stale beats nothing
		}
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.models, nil
}

// refresh lists again. What is known stays when that fails or comes back
// empty.
func (m *modelCache) refresh(stamp string, fetch func() ([]ModelInfo, error)) error {
	models, err := fetch()
	if err != nil {
		return err
	}
	if len(models) == 0 {
		return errors.New("no models listed")
	}
	m.mu.Lock()
	m.models, m.stamp = models, stamp
	m.mu.Unlock()
	return nil
}

// fileStamp sums up when the files last changed, for modelCache.
func fileStamp(paths ...string) string {
	var sb strings.Builder
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil {
			sb.WriteString(st.ModTime().String())
		}
		sb.WriteByte('|')
	}
	return sb.String()
}

// Plan reads the ChatGPT plan Codex is signed in with, from its login's ID
// token ("plus", "pro", ...). Codex keeps that token until it refreshes or
// you sign in again, so after an upgrade this shows whether Codex has
// noticed. Empty when unknown; nothing secret is read out.
func (c *CodexCLI) Plan() string {
	data, err := os.ReadFile(filepath.Join(codexDir(), "auth.json"))
	if err != nil {
		return ""
	}
	var auth struct {
		Tokens struct {
			IDToken json.RawMessage `json:"id_token"`
		} `json:"tokens"`
	}
	if json.Unmarshal(data, &auth) != nil {
		return ""
	}
	var jwt string
	if json.Unmarshal(auth.Tokens.IDToken, &jwt) != nil {
		var wrapped struct {
			Raw string `json:"raw_jwt"`
		}
		json.Unmarshal(auth.Tokens.IDToken, &wrapped)
		jwt = wrapped.Raw
	}
	parts := strings.Split(jwt, ".")
	if len(parts) < 2 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var claims struct {
		Auth struct {
			Plan string `json:"chatgpt_plan_type"`
		} `json:"https://api.openai.com/auth"`
	}
	json.Unmarshal(payload, &claims)
	return claims.Auth.Plan
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func lastLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
