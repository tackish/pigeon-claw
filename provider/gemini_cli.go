package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// GeminiCLI runs Google's Gemini CLI headless (`gemini -p`) as an agent,
// resuming its own session each turn.
//
// Not to be confused with the `gemini` provider, which calls the Gemini
// HTTP API with pigeon-claw's tools.
type GeminiCLI struct {
	modelSetting
	models modelCache
}

// NewGeminiCLI builds the provider. An empty model passes no -m flag, so
// the CLI picks for itself ("auto").
func NewGeminiCLI(model string) *GeminiCLI {
	return &GeminiCLI{modelSetting: newModelSetting(model)}
}

func (g *GeminiCLI) Name() string         { return "gemini-cli" }
func (g *GeminiCLI) SupportsImages() bool { return true }

// FindGeminiBin locates the gemini binary.
func FindGeminiBin() string {
	home, _ := os.UserHomeDir()
	return findBin("gemini",
		"/opt/homebrew/bin/gemini",
		"/usr/local/bin/gemini",
		home+"/.local/bin/gemini",
	)
}

// GeminiInstalled reports whether the gemini CLI can be run.
func GeminiInstalled() bool { return binInstalled(FindGeminiBin()) }

func (g *GeminiCLI) Send(ctx context.Context, systemPrompt string, messages []Message, tools []Tool) (*Response, error) {
	return g.SendWithStatus(ctx, systemPrompt, messages, tools, nil)
}

func (g *GeminiCLI) SendWithStatus(ctx context.Context, systemPrompt string, messages []Message, tools []Tool, onStatus StatusCallback) (*Response, error) {
	var sb strings.Builder
	for _, m := range messages {
		switch m.Role {
		case RoleUser:
			sb.WriteString("User: " + m.Content + "\n")
		case RoleAssistant:
			sb.WriteString("Assistant: " + m.Content + "\n")
		}
	}
	return g.SendWithSession(ctx, SessionRequest{SystemPrompt: systemPrompt, Message: sb.String(), OnStatus: onStatus})
}

func (g *GeminiCLI) SendWithSession(ctx context.Context, req SessionRequest) (*Response, error) {
	images, cleanup := writeTempImages(req.Images)
	defer cleanup()

	message := withImageNote(req.Message, images)
	sessionID := req.SessionID
	if sessionID == "" {
		sessionID = NewSessionID()
		message = withInstructions(req.SystemPrompt, message)
	}

	model := req.Model
	if model == "" {
		model = g.Model()
	}
	args := geminiArgs(message, sessionID, req.SessionID != "", model)

	cmd := exec.CommandContext(ctx, FindGeminiBin(), args...)
	cmd.Dir = workDir(req.Dir)
	// Headless runs refuse an untrusted folder. The env var rather than
	// --skip-trust, which older CLI versions reject as unknown.
	cmd.Env = agentEnv(append(req.Env, "GEMINI_CLI_TRUST_WORKSPACE=true")...)

	p := &geminiStream{onStatus: req.OnStatus, sessionID: sessionID}
	if req.OnStatus != nil {
		req.OnStatus("💭 gemini 시작...")
	}
	stderr, waitErr := runJSONLines(ctx, cmd, "", p.handle)

	if strings.Contains(stderr, "Error resuming session") || strings.Contains(p.fatal, "Error resuming session") {
		return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, firstLine(stderr))
	}

	resp := p.response()
	if resp.Model == "" {
		resp.Model = model
	}
	if ctx.Err() == context.DeadlineExceeded {
		return resp, fmt.Errorf("gemini cli timed out")
	}
	if p.fatal != "" && resp.Content == "" {
		return resp, fmt.Errorf("%w: %s", ErrRunFailed, p.fatal)
	}
	if waitErr != nil && resp.Content == "" {
		if stderr != "" {
			return resp, fmt.Errorf("gemini cli error: %w, stderr: %s", waitErr, lastLines(stderr, 5))
		}
		return resp, fmt.Errorf("gemini cli error: %w", waitErr)
	}
	if resp.Content == "" {
		return resp, fmt.Errorf("gemini cli produced no answer")
	}
	return resp, nil
}

// geminiArgs builds the headless command line. The prompt rides in -p:
// with an empty -p the CLI may fall back to interactive mode, and the
// router caps handover text well below the argv limit. --yolo for the same
// reason the other agents skip approvals: no one is at the terminal.
func geminiArgs(message, sessionID string, resume bool, model string) []string {
	args := []string{"-p", message, "-o", "stream-json", "--yolo"}
	if model != "" {
		args = append(args, "-m", model)
	}
	if resume {
		args = append(args, "--resume", sessionID)
	} else {
		args = append(args, "--session-id", sessionID)
	}
	return args
}

// geminiStream folds `gemini -o stream-json` events into a Response.
type geminiStream struct {
	onStatus  StatusCallback
	sessionID string
	model     string
	// Text since the last tool call. The reply is what the model says
	// after its last tool, matching what claude's result carries; earlier
	// text is narration of the steps.
	segment strings.Builder
	last    string // previous non-empty segment, if the final one is empty
	usage   TokenUsage
	tools   toolCounter
	fatal   string
}

type geminiEvent struct {
	Type      string          `json:"type"`
	SessionID string          `json:"session_id"`
	Model     string          `json:"model"`
	Role      string          `json:"role"`
	Content   string          `json:"content"`
	ToolName  string          `json:"tool_name"`
	Params    json.RawMessage `json:"parameters"`
	Status    string          `json:"status"`
	Message   string          `json:"message"`
	Error     struct {
		Message string `json:"message"`
	} `json:"error"`
	Stats struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
		TotalTokens  int `json:"total_tokens"`
	} `json:"stats"`
}

func (p *geminiStream) status(s string) {
	if p.onStatus != nil {
		p.onStatus(s)
	}
}

func (p *geminiStream) handle(line []byte) {
	var ev geminiEvent
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	switch ev.Type {
	case "init":
		if ev.SessionID != "" {
			p.sessionID = ev.SessionID
		}
		if ev.Model != "" && ev.Model != "auto" {
			p.model = ev.Model
		}
	case "message":
		if ev.Role == "assistant" && ev.Content != "" {
			p.segment.WriteString(ev.Content)
			p.status("✍ writing...")
		}
	case "tool_use":
		if s := strings.TrimSpace(p.segment.String()); s != "" {
			p.last = s
		}
		p.segment.Reset()
		p.tools.add(ev.ToolName)
		var params map[string]any
		_ = json.Unmarshal(ev.Params, &params)
		detail := ""
		for _, k := range []string{"command", "file_path", "absolute_path", "pattern", "query", "url"} {
			if v, ok := params[k].(string); ok {
				detail = v
				break
			}
		}
		p.status(toolStatus(ev.ToolName, detail))
	case "tool_result":
		p.status("TOOL_END:⚙ tool 완료, 다음 단계...")
	case "result":
		p.usage = TokenUsage{
			PromptTokens: ev.Stats.InputTokens,
			OutputTokens: ev.Stats.OutputTokens,
			TotalTokens:  ev.Stats.TotalTokens,
		}
		if p.usage.TotalTokens == 0 {
			p.usage.TotalTokens = p.usage.PromptTokens + p.usage.OutputTokens
		}
		if ev.Status == "error" {
			p.fatal = ev.Error.Message
			if p.fatal == "" {
				p.fatal = "gemini run failed"
			}
		}
	case "error":
		// Non-fatal unless the result says so; remember it in case the
		// run ends without an answer.
		if p.fatal == "" && ev.Message != "" {
			p.fatal = ev.Message
		}
	}
}

func (p *geminiStream) response() *Response {
	answer := strings.TrimSpace(p.segment.String())
	if answer == "" {
		answer = p.last
	}
	return &Response{
		Content:   answer,
		Usage:     p.usage,
		ToolsRun:  p.tools.list,
		Model:     p.model,
		SessionID: p.sessionID,
	}
}

// ListModels asks the installed Gemini CLI for its models.
func (g *GeminiCLI) ListModels(ctx context.Context) ([]ModelInfo, error) {
	return g.models.get("", func() ([]ModelInfo, error) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, FindGeminiBin(), "--list-models")
		cmd.Dir = agentWorkDir()
		cmd.Env = append(os.Environ(), "GEMINI_CLI_TRUST_WORKSPACE=true")
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("gemini --list-models: %w", err)
		}
		return parseGeminiModels(out), nil
	})
}

// parseGeminiModels reads `gemini --list-models` output: each model is an
// unindented "<id> (<name>)" line followed by indented details.
func parseGeminiModels(out []byte) []ModelInfo {
	var models []ModelInfo
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if line == "" || line[0] == ' ' || line[0] == '\t' || strings.HasSuffix(line, ":") {
			continue
		}
		id, rest, _ := strings.Cut(line, " ")
		if id == "" || id == "auto" {
			// "auto" is what an unset model already means.
			continue
		}
		desc := strings.Trim(strings.TrimSpace(rest), "()")
		if desc == id {
			desc = ""
		}
		models = append(models, ModelInfo{ID: id, Desc: desc})
	}
	return models
}
