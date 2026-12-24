package provider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// From `agy --output-format stream-json` (1.5.28), shortened; IDs and
// paths replaced.
const antigravityRun = `{"event":"init","conversation_id":"c-1","init":{"model":"gemini-4-hydrogen-low","cwd":"/work/a","tools":["run_command"],"permission_mode":"always-proceed"}}
{"event":"step_update","step_update":{"conversation_id":"c-1","step_index":0,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"conversation_id":"c-1","step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"I will view "}}
{"event":"step_update","step_update":{"conversation_id":"c-1","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"the image.\n","usage":{"input_tokens":100,"output_tokens":10,"thinking_tokens":5,"cache_read_tokens":0,"total_tokens":110}}}
{"event":"step_update","step_update":{"conversation_id":"c-1","step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"/work/a/red.png"}}}}
{"event":"step_update","step_update":{"conversation_id":"c-1","step_index":2,"state":"DONE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"/work/a/red.png"}}}}
{"event":"step_update","step_update":{"conversation_id":"c-1","step_index":3,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"ls -la"}}}}
{"event":"step_update","step_update":{"conversation_id":"c-1","step_index":3,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"ls -la"},"output":"total 0"}}}
{"event":"step_update","step_update":{"conversation_id":"c-1","step_index":4,"state":"DONE","step_type":"agent_response","text_delta":"[red.png](file:///work/a/red.png) is red.\n","usage":{"input_tokens":20,"output_tokens":7,"thinking_tokens":0,"cache_read_tokens":90,"total_tokens":27}}}
{"event":"step_update","step_update":{"conversation_id":"c-1","step_index":5,"state":"DONE","step_type":"system_message"}}
{"event":"step_update","step_update":{"conversation_id":"c-1","step_index":6,"state":"DONE","step_type":"agent_response","text_delta":"The job is done.\n"}}
{"event":"result","result":{"conversation_id":"c-1","status":"SUCCESS","response":"everything said","num_turns":4,"usage":{"input_tokens":9000,"output_tokens":900,"total_tokens":9900}}}`

func playAntigravity(events string) (*antigravityStream, []string) {
	var said []string
	p := &antigravityStream{onStatus: func(s string) { said = append(said, s) }}
	for _, l := range strings.Split(events, "\n") {
		p.handle([]byte(l))
	}
	return p, said
}

func TestAntigravityStreamParsesARun(t *testing.T) {
	p, said := playAntigravity(antigravityRun)
	if err := p.outcome(context.Background(), "", "", nil); err != nil {
		t.Fatal(err)
	}
	resp := p.response()
	if want := "red.png (`/work/a/red.png`) is red.\n\nThe job is done."; resp.Content != want {
		t.Fatalf("Content = %q, want what was said after the last tool: %q", resp.Content, want)
	}
	if resp.SessionID != "c-1" || resp.Model != "gemini-4-hydrogen-low" {
		t.Fatalf("session/model = %q / %q", resp.SessionID, resp.Model)
	}
	// This run's tokens, not the result's count of the whole conversation.
	if resp.Usage != (TokenUsage{PromptTokens: 120, OutputTokens: 17, TotalTokens: 137}) {
		t.Fatalf("usage = %+v", resp.Usage)
	}
	if len(resp.ToolsRun) != 2 || resp.ToolsRun[0] != (ToolUse{Name: "read_file", Count: 1}) {
		t.Fatalf("tools = %+v", resp.ToolsRun)
	}

	var steps, pictures []string
	for _, s := range said {
		if st, ok := DecodeStep(s); ok {
			steps = append(steps, st.Text(0))
		}
		if path, ok := DecodeImage(s); ok {
			pictures = append(pictures, path)
		}
	}
	if got := strings.Join(steps, " | "); got != "📄 red.png 확인 | 🔧 ls -la" {
		t.Fatalf("steps = %s", got)
	}
	if len(pictures) != 1 || pictures[0] != "/work/a/red.png" {
		t.Fatalf("pictures = %v", pictures)
	}
}

// What a sub-agent says and looks at stays out of the chat.
func TestAntigravitySubagentsStayOutOfTheAnswer(t *testing.T) {
	p, said := playAntigravity(`{"event":"init","conversation_id":"c-1","init":{}}
{"event":"step_update","step_update":{"conversation_id":"c-1","step_index":1,"state":"ACTIVE","step_type":"tool","tool_name":"invoke_subagent","subagent_info":{"subagents":[{"type_name":"research","role":"Log reader","conversation_id":"c-2"}]}}}
{"event":"step_update","step_update":{"conversation_id":"c-2","step_index":1,"state":"ACTIVE","step_type":"tool","tool_name":"read_file","tool_info":{"name":"read_file","parameters":{"Path":"/work/a/b.png"}}}}
{"event":"step_update","step_update":{"conversation_id":"c-2","step_index":2,"state":"DONE","step_type":"agent_response","text_delta":"worker report"}}
{"event":"step_update","step_update":{"conversation_id":"c-1","step_index":2,"state":"DONE","step_type":"agent_response","text_delta":"All good."}}
{"event":"result","result":{"conversation_id":"c-1","status":"SUCCESS"}}`)
	if got := p.response().Content; got != "All good." {
		t.Fatalf("Content = %q", got)
	}
	var steps []Step
	for _, s := range said {
		if _, ok := DecodeImage(s); ok {
			t.Fatal("a sub-agent's picture was reported")
		}
		if st, ok := DecodeStep(s); ok {
			steps = append(steps, st)
		}
	}
	if len(steps) != 2 || steps[0].Target != "서브에이전트: Log reader" || steps[0].Sub || !steps[1].Sub {
		t.Fatalf("steps = %+v", steps)
	}
}

func TestAntigravityOutcome(t *testing.T) {
	ctx := context.Background()
	p, _ := playAntigravity(`{"event":"result","result":{"status":"ERROR","error":"conversation \"c-9\" not found"}}`)
	if err := p.outcome(ctx, "c-9", "", errors.New("exit status 1")); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("a lost conversation: %v", err)
	}
	// Narration before the failure must not pass for an answer.
	p, _ = playAntigravity(`{"event":"init","conversation_id":"c-1","init":{}}
{"event":"step_update","step_update":{"conversation_id":"c-1","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"I will look."}}
{"event":"result","result":{"conversation_id":"c-1","status":"ERROR","error":"quota exhausted"}}`)
	if err := p.outcome(ctx, "", "", nil); !errors.Is(err, ErrRunFailed) || !strings.Contains(err.Error(), "quota exhausted") {
		t.Fatalf("a failed run: %v", err)
	}
	if p.response().SessionID != "c-1" {
		t.Fatal("a failed run keeps its conversation")
	}
	p = &antigravityStream{}
	if err := p.outcome(ctx, "", "error: not signed in", errors.New("exit status 1")); err == nil || !strings.Contains(err.Error(), "not signed in") {
		t.Fatalf("no events at all: %v", err)
	}
}

func TestAntigravityCommandLine(t *testing.T) {
	const base = "--input-format stream-json --output-format stream-json --dangerously-skip-permissions --disable-slash-commands"
	if got := strings.Join(antigravityArgs("", ""), " "); got != base {
		t.Fatalf("new session: %s", got)
	}
	if got := strings.Join(antigravityArgs("c-1", "gemini-4-hydrogen-high"), " "); got != base+" --model gemini-4-hydrogen-high --conversation c-1" {
		t.Fatalf("resume: %s", got)
	}

	in, err := antigravityInput("/say \"hi\"\nsecond line")
	if err != nil || strings.Count(in, "\n") != 1 || !strings.HasSuffix(in, "\n") {
		t.Fatalf("input must be one line: %q, %v", in, err)
	}
	var m struct {
		Event   string
		Message struct{ Content string }
	}
	if json.Unmarshal([]byte(in), &m) != nil || m.Event != "user" || m.Message.Content != "/say \"hi\"\nsecond line" {
		t.Fatalf("input = %s", in)
	}
}

func TestParseAntigravityModels(t *testing.T) {
	models := parseAntigravityModels("Fetching available models...\ngemini-4-hydrogen-high\tGemini 4 Hydrogen (High)\ngemini-4-hydrogen-low\tGemini 4 Hydrogen (Low)\n")
	if len(models) != 2 || !reflect.DeepEqual(models[0], ModelInfo{ID: "gemini-4-hydrogen-high", Desc: "Gemini 4 Hydrogen (High)"}) {
		t.Fatalf("models = %+v", models)
	}
}

func TestParseAntigravityUsage(t *testing.T) {
	limits, err := parseAntigravityUsage([]byte(`{"command":{"name":"usage","data":{"groups":[
{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":0.75,"reset_time":"2030-01-02T03:04:05Z"}]},
{"name":"Other Models","buckets":[{"window":"weekly","remaining_fraction":0},{"window":"daily"}]}]}}}`))
	if err != nil || len(limits) != 2 {
		t.Fatalf("limits = %+v, %v", limits, err)
	}
	if limits[0] != (RateLimit{Window: "7d", UsedPercent: 25, ResetsAt: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)}) {
		t.Fatalf("first = %+v", limits[0])
	}
	if limits[1].UsedPercent != 100 || limits[1].Scope != "Other" {
		t.Fatalf("second = %+v", limits[1])
	}
}

func TestPlainFileLinks(t *testing.T) {
	for in, want := range map[string]string{
		"see [main.go](file:///w/main.go#L10-L12).":   "see `main.go`.",
		"[`a b.go`](file:///w/a%20b.go)":              "`a b.go`",
		"![shot](file:///w/my%20shot.png)":            "shot (`/w/my shot.png`)",
		"[docs](https://example.com/a.png) unchanged": "[docs](https://example.com/a.png) unchanged",
	} {
		if got := plainFileLinks(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestListAntigravitySessions(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	dir := t.TempDir()
	if got, err := listAntigravitySessions(dir, 10); err != nil || got != nil {
		t.Fatalf("never used: %v, %v", got, err)
	}

	const a, b, sub, empty = "aaaaaaaa-0000-4000-8000-000000000001", "bbbbbbbb-0000-4000-8000-000000000002",
		"cccccccc-0000-4000-8000-000000000003", "dddddddd-0000-4000-8000-000000000004"
	sql := `CREATE TABLE conversation_summaries (conversation_id text, title text, preview text, last_modified_time datetime, workspace_uris text, parent_conversation_id text);
INSERT INTO conversation_summaries VALUES
('` + a + `','','<pigeon-claw-instructions> cut off','2030-01-01 00:00:00.5+00:00','["file:///work/my%20repo"]',''),
('` + b + `','Named one','x','2030-01-02 00:00:00+00:00','["file:///work/b"]',''),
('` + sub + `','worker','x','2030-01-03 00:00:00+00:00','[]','` + a + `'),
('` + empty + `','','','0001-01-01 00:00:00+00:00','[]','');`
	if out, err := exec.Command("sqlite3", filepath.Join(dir, "conversation_summaries.db"), sql).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	logs := filepath.Join(dir, "brain", a, ".system_generated", "logs")
	os.MkdirAll(logs, 0o755)
	os.WriteFile(filepath.Join(logs, "transcript.jsonl"), []byte(
		`{"type":"USER_INPUT","content":"<USER_REQUEST>\n<pigeon-claw-instructions>\nbe kind\n</pigeon-claw-instructions>\n\nfix the build\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nx\n</ADDITIONAL_METADATA>"}`+"\n"), 0o644)

	got, err := listAntigravitySessions(dir, 10)
	if err != nil || len(got) != 2 {
		t.Fatalf("sessions = %+v, %v", got, err)
	}
	if got[0].ID != b || got[0].Title != "Named one" || got[0].Cwd != filepath.FromSlash("/work/b") {
		t.Fatalf("newest = %+v", got[0])
	}
	if got[1].Title != "fix the build" || got[1].Cwd != filepath.FromSlash("/work/my repo") || got[1].Updated.Year() != 2030 {
		t.Fatalf("second = %+v", got[1])
	}
}

// SQLite refuses file://C:%5C...: the drive becomes the URI's authority.
func TestSqliteReadOnlyURI(t *testing.T) {
	for _, c := range []struct {
		path    string
		windows bool
		want    string
	}{
		{"/Users/me/.gemini/antigravity/conversation_summaries.db", false,
			"file:///Users/me/.gemini/antigravity/conversation_summaries.db?mode=ro"},
		{`C:\Users\me\.gemini\antigravity\conversation_summaries.db`, true,
			"file:///C:/Users/me/.gemini/antigravity/conversation_summaries.db?mode=ro"},
		{`C:\Users\Jane Doe\x.db`, true, "file:///C:/Users/Jane%20Doe/x.db?mode=ro"},
	} {
		if got := sqliteReadOnlyURI(c.path, c.windows); got != c.want {
			t.Errorf("%s (windows %v) = %s, want %s", c.path, c.windows, got, c.want)
		}
	}
}

func TestLocalPath(t *testing.T) {
	for _, c := range []struct {
		urlPath string
		windows bool
		want    string
	}{
		{"/work/my repo", false, "/work/my repo"},
		{"/C:/Users/me/repo", true, `C:\Users\me\repo`},
		{"/c:/shots/a.png", true, `c:\shots\a.png`},
		{"/work/b", true, `\work\b`},
	} {
		if got := localPath(c.urlPath, c.windows); got != c.want {
			t.Errorf("%s (windows %v) = %s, want %s", c.urlPath, c.windows, got, c.want)
		}
	}
}

func TestAntigravityRowCwdReadsWindowsURIs(t *testing.T) {
	r := antigravityRow{Workspaces: `["file:///C:/Users/me/my%20repo"]`}
	want := "/C:/Users/me/my repo"
	if onWindows {
		want = `C:\Users\me\my repo`
	}
	if got := r.cwd(); got != want {
		t.Errorf("cwd = %q, want %q", got, want)
	}
}
