package provider

import (
	"strings"
	"testing"
)

// Captured from `codex exec --json` (codex-cli 0.174.0). The first item is
// a config warning Codex reports as an "error" item while carrying on.
const codexExecRun = `{"type":"thread.started","thread_id":"00000000-0000-4000-8000-000000000001"}
{"type":"item.completed","item":{"id":"item_0","type":"error","message":"loading hooks from both /Users/x/.codex/hooks.json and /Users/x/.codex/config.toml; prefer a single representation for this layer"}}
{"type":"turn.started"}
{"type":"item.started","item":{"id":"item_1","type":"command_execution","command":"ls -la","status":"in_progress"}}
{"type":"item.completed","item":{"id":"item_1","type":"command_execution","command":"ls -la","exit_code":0,"status":"completed"}}
{"type":"item.completed","item":{"id":"item_2","type":"agent_message","text":"Let me check."}}
{"type":"item.completed","item":{"id":"item_3","type":"agent_message","text":"PONG"}}
{"type":"turn.completed","usage":{"input_tokens":16171,"cached_input_tokens":7168,"output_tokens":6}}`

func TestCodexStreamParsesARun(t *testing.T) {
	var statuses []string
	p := &codexStream{onStatus: func(s string) { statuses = append(statuses, s) }}
	for _, l := range strings.Split(codexExecRun, "\n") {
		p.handle([]byte(l))
	}
	resp := p.response()

	if resp.SessionID != "00000000-0000-4000-8000-000000000001" {
		t.Fatalf("SessionID = %q, want the thread id", resp.SessionID)
	}
	// Each message is posted as it arrives; the record keeps them all.
	if resp.Content != "Let me check.\n\nPONG" {
		t.Fatalf("Content = %q, want every agent message", resp.Content)
	}
	var posted []string
	for _, s := range statuses {
		if strings.HasPrefix(s, "TURN_RESULT:") {
			posted = append(posted, strings.TrimPrefix(s, "TURN_RESULT:"))
		}
	}
	if strings.Join(posted, "|") != "Let me check.|PONG" {
		t.Fatalf("posted mid-turn = %q", posted)
	}
	if (&codexStream{answer: "PONG", said: []string{"a", "PONG"}}).response().Content != "PONG" {
		t.Fatal("without a status callback only the final answer is the reply")
	}
	if p.fatal != "" {
		t.Fatalf("a warning item must not fail the run: %q", p.fatal)
	}
	if resp.Usage.TotalTokens != 16177 {
		t.Fatalf("TotalTokens = %d", resp.Usage.TotalTokens)
	}
	if len(resp.ToolsRun) != 1 || resp.ToolsRun[0].Name != "shell" {
		t.Fatalf("ToolsRun = %+v", resp.ToolsRun)
	}
	if !strings.Contains(strings.Join(statuses, "\n"), `STEP:{"i":"🔧","t":"ls -la"}`) {
		t.Fatalf("tool start not reported: %v", statuses)
	}
}

func TestCodexArgs(t *testing.T) {
	got := strings.Join(codexArgs("", "gpt-6-luna", []string{"/tmp/a.png"}), " ")
	want := "exec --json --skip-git-repo-check --dangerously-bypass-approvals-and-sandbox -m gpt-6-luna -i /tmp/a.png -"
	if got != want {
		t.Fatalf("new session args\n got %s\nwant %s", got, want)
	}
	got = strings.Join(codexArgs("thread-1", "", nil), " ")
	want = "exec resume --json --skip-git-repo-check --dangerously-bypass-approvals-and-sandbox thread-1 -"
	if got != want {
		t.Fatalf("resume args\n got %s\nwant %s", got, want)
	}
}

func TestParseCodexModelsSkipsHidden(t *testing.T) {
	out := `{"models":[{"slug":"gpt-reserve","visibility":"hide"},{"slug":"gpt-6-luna","description":"Fast","visibility":"list"},{"slug":"codex-auto-review","visibility":"hide"}]}`
	models, err := parseCodexModels([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ID != "gpt-6-luna" || models[0].Desc != "Fast" {
		t.Fatalf("models = %+v", models)
	}
}

// Captured from `gemini --list-models` (gemini-cli 0.71.1).
const geminiModelList = `Available Gemini Models:

auto (Auto)
  Description:   Let Gemini CLI decide the best model for the task: gemini-3.1-pro-preview, gemini-3.8-flash
  Context limit: 1,048,576 input tokens / 65,536 output tokens

gemini-3.1-pro-preview-customtools (gemini-3.1-pro-preview)
  Context limit: 1,048,576 input tokens / 65,536 output tokens

gemini-2.5-pro (gemini-2.5-pro)
  Context limit: 1,048,576 input tokens / 65,536 output tokens
`

func TestParseGeminiModels(t *testing.T) {
	models := parseGeminiModels([]byte(geminiModelList))
	if len(models) != 2 {
		t.Fatalf("models = %+v", models)
	}
	if models[0].ID != "gemini-3.1-pro-preview-customtools" || models[0].Desc != "gemini-3.1-pro-preview" {
		t.Fatalf("first = %+v", models[0])
	}
	if models[1].ID != "gemini-2.5-pro" || models[1].Desc != "" {
		t.Fatalf("second = %+v", models[1])
	}
}

func TestGeminiStreamKeepsTheTextAfterTheLastTool(t *testing.T) {
	lines := []string{
		`{"type":"init","session_id":"s-1","model":"gemini-3-flash-preview"}`,
		`{"type":"message","role":"user","content":"hi"}`,
		`{"type":"message","role":"assistant","content":"I'll look.","delta":true}`,
		`{"type":"tool_use","tool_name":"run_shell_command","tool_id":"t1","parameters":{"command":"ls"}}`,
		`{"type":"tool_result","tool_id":"t1","status":"success","output":"a b"}`,
		`{"type":"message","role":"assistant","content":"Found ","delta":true}`,
		`{"type":"message","role":"assistant","content":"a and b.","delta":true}`,
		`{"type":"result","status":"success","stats":{"total_tokens":120,"input_tokens":100,"output_tokens":20}}`,
	}
	p := &geminiStream{}
	for _, l := range lines {
		p.handle([]byte(l))
	}
	resp := p.response()
	if resp.Content != "Found a and b." {
		t.Fatalf("Content = %q", resp.Content)
	}
	if resp.SessionID != "s-1" || resp.Model != "gemini-3-flash-preview" {
		t.Fatalf("session/model = %q / %q", resp.SessionID, resp.Model)
	}
	if resp.Usage.TotalTokens != 120 || len(resp.ToolsRun) != 1 {
		t.Fatalf("usage/tools = %+v / %+v", resp.Usage, resp.ToolsRun)
	}
}

// A quota error from the API ends the run with status "error".
func TestGeminiStreamReportsAFailedRun(t *testing.T) {
	p := &geminiStream{}
	p.handle([]byte(`{"type":"result","status":"error","error":{"type":"Error","message":"[API Error: Quota exceeded.]"}}`))
	if !strings.Contains(p.fatal, "Quota exceeded") {
		t.Fatalf("fatal = %q", p.fatal)
	}
}

func TestGeminiArgs(t *testing.T) {
	got := strings.Join(geminiArgs("hello", "s-1", false, ""), " ")
	if got != "-p hello -o stream-json --yolo --session-id s-1" {
		t.Fatalf("new session args = %s", got)
	}
	got = strings.Join(geminiArgs("hello", "s-1", true, "gemini-2.5-pro"), " ")
	if got != "-p hello -o stream-json --yolo -m gemini-2.5-pro --resume s-1" {
		t.Fatalf("resume args = %s", got)
	}
}

// Captured from claude CLI 2.1.337 stream-json.
func TestParseClaudeRateLimit(t *testing.T) {
	raw := `{"status":"allowed_warning","resetsAt":1800000000,"rateLimitType":"seven_day","utilization":0.91,"unifiedWindows":{"seven_day":{"utilization":0.91,"resetsAt":1800000000},"five_hour":{"utilization":0.12,"resetsAt":1799990000}}}`
	ls := parseClaudeRateLimit([]byte(raw))
	if len(ls) != 2 || ls[0].Window != "5h" || ls[1].Window != "7d" {
		t.Fatalf("limits = %+v, want 5h then 7d", ls)
	}
	if ls[1].UsedPercent < 90.9 || ls[1].UsedPercent > 91.1 || ls[1].ResetsAt.Unix() != 1800000000 {
		t.Fatalf("7d = %+v", ls[1])
	}
}

// Captured from a Codex rollout file (codex-cli 0.174.0).
func TestParseCodexLimitsTakesTheLatest(t *testing.T) {
	data := `{"type":"event_msg","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":10.0,"window_minutes":43200,"resets_at":1800000000}}}}
{"type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","primary":{"used_percent":17.0,"window_minutes":43200,"resets_at":1800000000},"secondary":null}}}`
	ls := parseCodexLimits([]byte(data))
	if len(ls) != 1 || ls[0].Window != "30d" || ls[0].UsedPercent != 17 {
		t.Fatalf("limits = %+v", ls)
	}
}

func TestCleanPromptPeelsInjectedContext(t *testing.T) {
	cases := map[string]string{
		"<pigeon-claw-instructions>\nbe brief\n</pigeon-claw-instructions>\n\nfix the  build": "fix the build",
		"<conversation-context>\n[user] a\n</conversation-context>\n\nnext step":              "next step",
		"<environment_context>cwd</environment_context>":                                      "",
		"# Context from my IDE setup:\n## Active file: x":                                     "",
		"plain question": "plain question",
	}
	for in, want := range cases {
		if got := cleanPrompt(in); got != want {
			t.Fatalf("cleanPrompt(%q) = %q, want %q", in, got, want)
		}
	}
}
