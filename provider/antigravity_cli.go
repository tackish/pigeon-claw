package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// AntigravityCLI runs Google's Antigravity CLI (`agy`) headless as an
// agent, resuming its own conversation each turn. It took over from Gemini
// CLI, which Google closed to personal accounts in June 2026.
//
// Not to be confused with the `gemini` provider, which calls the Gemini
// HTTP API with pigeon-claw's tools.
type AntigravityCLI struct {
	modelSetting
	models modelCache

	defMu    sync.Mutex
	defModel string
	defStamp string
	defAt    time.Time
}

// NewAntigravityCLI builds the provider. An empty model passes no --model,
// so the CLI runs the one picked in it.
func NewAntigravityCLI(model string) *AntigravityCLI {
	return &AntigravityCLI{modelSetting: newModelSetting(model)}
}

func (a *AntigravityCLI) Name() string         { return "antigravity-cli" }
func (a *AntigravityCLI) SupportsImages() bool { return true }

// FindAntigravityBin locates the agy binary.
func FindAntigravityBin() string {
	home, _ := os.UserHomeDir()
	return findBin("agy",
		home+"/.local/bin/agy",
		"/opt/homebrew/bin/agy",
		"/usr/local/bin/agy",
	)
}

// AntigravityInstalled reports whether the agy CLI can be run.
func AntigravityInstalled() bool { return binInstalled(FindAntigravityBin()) }

// antigravityDir is where agy keeps its settings and conversations.
func antigravityDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

func (a *AntigravityCLI) Send(ctx context.Context, systemPrompt string, messages []Message, tools []Tool) (*Response, error) {
	return a.SendWithStatus(ctx, systemPrompt, messages, tools, nil)
}

func (a *AntigravityCLI) SendWithStatus(ctx context.Context, systemPrompt string, messages []Message, tools []Tool, onStatus StatusCallback) (*Response, error) {
	var sb strings.Builder
	for _, m := range messages {
		switch m.Role {
		case RoleUser:
			sb.WriteString("User: " + m.Content + "\n")
		case RoleAssistant:
			sb.WriteString("Assistant: " + m.Content + "\n")
		}
	}
	return a.SendWithSession(ctx, SessionRequest{SystemPrompt: systemPrompt, Message: sb.String(), OnStatus: onStatus})
}

func (a *AntigravityCLI) SendWithSession(ctx context.Context, req SessionRequest) (*Response, error) {
	images, cleanup := writeTempImages(req.Images)
	defer cleanup()

	message := withImageNote(req.Message, images)
	if req.SessionID == "" {
		message = withInstructions(req.SystemPrompt, message)
	}
	input, err := antigravityInput(message)
	if err != nil {
		return nil, err
	}
	model := req.Model
	if model == "" {
		model = a.Model()
	}

	cmd := exec.CommandContext(ctx, FindAntigravityBin(), antigravityArgs(req.SessionID, model)...)
	cmd.Dir = workDir(req.Dir)
	cmd.Env = agentEnv(req.Env...)

	p := &antigravityStream{onStatus: req.OnStatus, sessionID: req.SessionID}
	if req.OnStatus != nil {
		req.OnStatus("💭 antigravity 시작...")
	}
	stderr, waitErr := runJSONLines(ctx, cmd, input, p.handle)

	resp := p.response()
	if resp.Model == "" {
		resp.Model = model
	}
	if resp.Model == "" {
		resp.Model = a.DefaultModel()
	}
	return resp, p.outcome(ctx, req.SessionID, stderr, waitErr)
}

// antigravityArgs builds the headless command line. The prompt goes in on
// stdin: there is no argv limit to mind, and a message starting with "-" or
// "/" stays a message. Permissions are skipped for the same reason the other
// agents skip approvals: no one is at the terminal.
func antigravityArgs(sessionID, model string) []string {
	args := []string{
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--dangerously-skip-permissions",
		"--disable-slash-commands",
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if sessionID != "" {
		args = append(args, "--conversation", sessionID)
	}
	return args
}

// antigravityInput is one user message as agy reads it from stdin.
func antigravityInput(message string) (string, error) {
	b, err := json.Marshal(map[string]any{
		"event":   "user",
		"message": map[string]string{"content": message},
	})
	if err != nil {
		return "", err
	}
	return string(b) + "\n", nil
}

// antigravityStream folds agy's stream-json events into a Response.
type antigravityStream struct {
	onStatus  StatusCallback
	sessionID string
	model     string
	// Text since the last tool call. The reply is what the model says
	// after its last tool, matching what claude's result carries; earlier
	// text is narration of the steps.
	segment  strings.Builder
	last     string // previous non-empty segment, if the final one is empty
	textStep int    // step the segment's latest text came from
	started  map[string]bool
	usage    TokenUsage
	tools    toolCounter
	status   string // how the run ended ("" = no result event)
	failure  string
}

type antigravityEvent struct {
	Event          string `json:"event"`
	ConversationID string `json:"conversation_id"`
	Init           struct {
		Model string `json:"model"`
	} `json:"init"`
	Step struct {
		ConversationID string `json:"conversation_id"`
		Index          int    `json:"step_index"`
		State          string `json:"state"` // ACTIVE, DONE
		Type           string `json:"step_type"`
		ToolName       string `json:"tool_name"`
		Text           string `json:"text_delta"`
		Usage          struct {
			Input  int `json:"input_tokens"`
			Output int `json:"output_tokens"`
			Total  int `json:"total_tokens"`
		} `json:"usage"`
		Tool struct {
			Name       string         `json:"name"`
			Parameters map[string]any `json:"parameters"`
		} `json:"tool_info"`
		Subagents struct {
			List []struct {
				Type string `json:"type_name"`
				Role string `json:"role"`
			} `json:"subagents"`
		} `json:"subagent_info"`
	} `json:"step_update"`
	Result struct {
		ConversationID string `json:"conversation_id"`
		Status         string `json:"status"`
		Error          string `json:"error"`
	} `json:"result"`
}

func (p *antigravityStream) say(s string) {
	if p.onStatus != nil {
		p.onStatus(s)
	}
}

func (p *antigravityStream) handle(line []byte) {
	var ev antigravityEvent
	if err := json.Unmarshal(line, &ev); err != nil {
		slog.Debug("unreadable agy event", "error", err)
		return
	}
	switch ev.Event {
	case "init":
		if ev.ConversationID != "" {
			p.sessionID = ev.ConversationID
		}
		p.model = ev.Init.Model
	case "step_update":
		p.step(&ev)
	case "result":
		// The result's own response and usage are not used: the first
		// repeats the narration, the second counts the whole conversation.
		p.status, p.failure = ev.Result.Status, ev.Result.Error
	}
}

func (p *antigravityStream) step(ev *antigravityEvent) {
	s := &ev.Step
	if s.State == "DONE" {
		p.usage.PromptTokens += s.Usage.Input
		p.usage.OutputTokens += s.Usage.Output
		p.usage.TotalTokens += s.Usage.Total
	}
	// A sub-agent works in a conversation of its own; its words are for the
	// agent, not the chat.
	sub := p.sessionID != "" && s.ConversationID != "" && s.ConversationID != p.sessionID

	switch {
	case s.Type == "agent_response" && s.Text != "" && !sub:
		if p.segment.Len() > 0 && s.Index != p.textStep {
			p.segment.WriteString("\n")
		}
		p.textStep = s.Index
		p.segment.WriteString(s.Text)
		p.say("✍ writing...")
	case s.Type == "tool" || len(s.Subagents.List) > 0:
		p.tool(ev, sub)
		if s.State == "DONE" {
			p.say("TOOL_END:⚙ tool 완료, 다음 단계...")
		}
	}
}

// tool reports a tool step once, when it is first seen.
func (p *antigravityStream) tool(ev *antigravityEvent, sub bool) {
	s := &ev.Step
	key := fmt.Sprintf("%s#%d", s.ConversationID, s.Index)
	if p.started[key] {
		return
	}
	if p.started == nil {
		p.started = map[string]bool{}
	}
	p.started[key] = true

	name := firstOf(s.ToolName, s.Tool.Name)
	if !sub {
		if text := strings.TrimSpace(p.segment.String()); text != "" {
			p.last = text
		}
		p.segment.Reset()
	}
	p.tools.add(firstOf(name, "invoke_subagent"))

	if len(s.Subagents.List) > 0 {
		for _, a := range s.Subagents.List {
			emitStep(p.onStatus, Step{Icon: "🧵", Target: "서브에이전트: " + firstOf(a.Role, a.Type), Sub: sub})
		}
		return
	}
	step := antigravityStep(name, s.Tool.Parameters)
	step.Sub = sub
	emitStep(p.onStatus, step)
	if name == "read_file" && !sub {
		path, _ := s.Tool.Parameters["Path"].(string)
		emitImage(p.onStatus, path)
	}
}

func (p *antigravityStream) response() *Response {
	answer := strings.TrimSpace(p.segment.String())
	if answer == "" {
		answer = p.last
	}
	return &Response{
		Content:   plainFileLinks(answer),
		Usage:     p.usage,
		ToolsRun:  p.tools.list,
		Model:     p.model,
		SessionID: p.sessionID,
	}
}

// outcome is the run's error, nil when it answered.
func (p *antigravityStream) outcome(ctx context.Context, resumed, stderr string, waitErr error) error {
	reason := firstOf(p.failure, strings.TrimPrefix(lastLines(stderr, 5), "error: "))
	if resumed != "" && strings.Contains(reason, "conversation ") && strings.Contains(reason, "not found") {
		return fmt.Errorf("%w: %s", ErrSessionNotFound, firstLine(reason))
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("antigravity cli timed out")
	}
	answered := p.segment.Len() > 0 || p.last != ""
	switch p.status {
	case "SUCCESS", "WAITING": // WAITING: it ended on a question to the user
		if !answered {
			return fmt.Errorf("antigravity cli produced no answer")
		}
		return nil
	case "":
		if waitErr != nil {
			return fmt.Errorf("antigravity cli error: %w, stderr: %s", waitErr, lastLines(stderr, 5))
		}
		return fmt.Errorf("antigravity cli ended without a result: %s", lastLines(stderr, 5))
	}
	return fmt.Errorf("%w: %s", ErrRunFailed, firstOf(reason, "agy ended with status "+p.status))
}

// fileLinkRe finds Markdown links to local files: "[a.go](file:///p/a.go#L3)".
var fileLinkRe = regexp.MustCompile(`!?\[([^\]\n]*)\]\(file://(/[^)\s]+)\)`)

// plainFileLinks rewrites links to local files, which nothing in a chat can
// open, as file names. A picture keeps its path, by which the chat finds
// and posts it.
func plainFileLinks(text string) string {
	return fileLinkRe.ReplaceAllStringFunc(text, func(link string) string {
		m := fileLinkRe.FindStringSubmatch(link)
		path, _, _ := strings.Cut(m[2], "#")
		if p, err := url.PathUnescape(path); err == nil {
			path = p
		}
		name := strings.Trim(firstOf(strings.TrimSpace(m[1]), filepath.Base(path)), "`")
		if isImagePath(path) {
			return name + " (`" + path + "`)"
		}
		return "`" + name + "`"
	})
}

// run executes a local agy query (no model turn) and returns its stdout.
func (a *AntigravityCLI) run(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, FindAntigravityBin(), args...)
	cmd.Dir = agentWorkDir()
	cmd.Env = agentEnv()
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("agy %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

// ListModels asks the installed CLI which models this account can use.
func (a *AntigravityCLI) ListModels(ctx context.Context) ([]ModelInfo, error) {
	return a.models.get("", func() ([]ModelInfo, error) { return a.fetchModels(ctx) })
}

// RefreshModels asks agy for its models again.
func (a *AntigravityCLI) RefreshModels(ctx context.Context) error {
	return a.models.refresh("", func() ([]ModelInfo, error) { return a.fetchModels(ctx) })
}

func (a *AntigravityCLI) fetchModels(ctx context.Context) ([]ModelInfo, error) {
	out, err := a.run(ctx, "models")
	if err != nil {
		return nil, err
	}
	return parseAntigravityModels(string(out)), nil
}

// parseAntigravityModels reads `agy models`: "<id>\t<name>" lines among
// progress messages.
func parseAntigravityModels(out string) []ModelInfo {
	var models []ModelInfo
	for _, line := range strings.Split(out, "\n") {
		id, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok || id == "" || strings.Contains(id, " ") {
			continue
		}
		models = append(models, ModelInfo{ID: id, Desc: strings.TrimSpace(name)})
	}
	return models
}

// Usage asks agy for the account's quota, which takes no model turn. The
// default model is re-read along the way (see DefaultModel).
func (a *AntigravityCLI) Usage(ctx context.Context) ([]RateLimit, error) {
	a.refreshDefaultModel(ctx)
	out, err := a.run(ctx, "usage", "--json")
	if err != nil {
		return nil, err
	}
	limits, err := parseAntigravityUsage(out)
	if err == nil && len(limits) == 0 {
		err = errors.New("agy usage: no limits reported")
	}
	return limits, err
}

// parseAntigravityUsage reads `agy usage --json`. Models come in groups with
// a quota each; the first group is the one shown everywhere, any others are
// named.
func parseAntigravityUsage(data []byte) ([]RateLimit, error) {
	var res struct {
		Command struct {
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						Window    string    `json:"window"`
						Remaining *float64  `json:"remaining_fraction"`
						Reset     time.Time `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, fmt.Errorf("agy usage: %w", err)
	}
	var out []RateLimit
	for i, g := range res.Command.Data.Groups {
		for _, b := range g.Buckets {
			if b.Remaining == nil {
				continue
			}
			l := RateLimit{Window: b.Window, UsedPercent: (1 - *b.Remaining) * 100, ResetsAt: b.Reset}
			switch b.Window {
			case "weekly":
				l.Window = "7d"
			case "daily":
				l.Window = "1d"
			}
			if i > 0 {
				l.Scope = strings.TrimSuffix(g.Name, " Models")
			}
			out = append(out, l)
		}
	}
	return out, nil
}

// DefaultModel is the model picked in agy itself, as last read. Asking takes
// seconds, too long for the menus that show it, so it is read along with the
// usage, which the bot polls from its start.
func (a *AntigravityCLI) DefaultModel() string {
	a.defMu.Lock()
	defer a.defMu.Unlock()
	return a.defModel
}

func (a *AntigravityCLI) refreshDefaultModel(ctx context.Context) {
	stamp := fileStamp(filepath.Join(antigravityDir(), "settings.json"))
	a.defMu.Lock()
	fresh := a.defModel != "" && a.defStamp == stamp && time.Since(a.defAt) < time.Hour
	a.defMu.Unlock()
	if fresh {
		return
	}
	out, err := a.run(ctx, "-p", "/model", "--output-format", "json")
	if err != nil {
		slog.Debug("reading agy's model failed", "error", err)
		return
	}
	var res struct {
		Command struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		} `json:"command"`
	}
	if json.Unmarshal(out, &res) != nil || res.Command.Data.ID == "" {
		return
	}
	a.defMu.Lock()
	a.defModel, a.defStamp, a.defAt = res.Command.Data.ID, stamp, time.Now()
	a.defMu.Unlock()
}
