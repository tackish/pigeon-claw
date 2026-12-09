package provider

import "testing"

func TestClaudeStepSaysWhatTheToolDoes(t *testing.T) {
	cases := []struct {
		name  string
		input map[string]any
		want  string
	}{
		{"Bash", map[string]any{"command": "node tools/shot.mjs a b", "description": "다른 시점 두 장을 따로 찍기"}, "🔧 다른 시점 두 장을 따로 찍기"},
		{"Bash", map[string]any{"command": "cd /work/app && go test ./..."}, "🔧 go test ./..."},
		{"Read", map[string]any{"file_path": "/work/out/zo_18_a.png"}, "📄 zo_18_a.png 확인"},
		{"Edit", map[string]any{"file_path": "/work/src/main.gd"}, "✏️ main.gd 수정"},
		{"Write", map[string]any{"file_path": "/work/STATE.md"}, "📝 STATE.md 작성"},
		{"Grep", map[string]any{"pattern": "zoom"}, "🔍 'zoom' 검색"},
		{"WebFetch", map[string]any{"url": "https://example.com/docs/a?x=1"}, "🌐 example.com/docs/a 읽기"},
		{"Task", map[string]any{"description": "경제 시험"}, "🧵 서브에이전트: 경제 시험"},
		{"mcp__linear__get_issue", nil, "🔌 get_issue"},
	}
	for _, c := range cases {
		s, ok := claudeStep(c.name, c.input)
		if !ok || s.Text(0) != c.want {
			t.Errorf("%s: got %q, want %q", c.name, s.Text(0), c.want)
		}
	}
	if _, ok := claudeStep("TodoWrite", nil); ok {
		t.Error("TodoWrite is the checklist, not a step")
	}
}

func TestCodexCommandStepUsesItsActions(t *testing.T) {
	cases := []struct {
		cmd     string
		actions []codexAction
		want    string
	}{
		{"/bin/zsh -lc 'sed -n 1,80p main.go && cat util.go'", []codexAction{{Type: "read", Name: "main.go"}, {Type: "read", Name: "util.go"}}, "📄 main.go, util.go 확인"},
		{"/bin/zsh -lc 'rg -n zoom src'", []codexAction{{Type: "search", Query: "zoom", Path: "src"}}, "🔍 'zoom' 검색"},
		{"/bin/zsh -lc 'ls src'", []codexAction{{Type: "listFiles", Path: "src"}}, "📂 src 목록 보기"},
		{"/bin/zsh -lc 'cd /work && go test ./...'", []codexAction{{Type: "unknown"}}, "🔧 go test ./..."},
		{`bash -lc "make build"`, nil, "🔧 make build"},
	}
	for _, c := range cases {
		if got := codexCommandStep(c.cmd, c.actions).Text(0); got != c.want {
			t.Errorf("%s: got %q, want %q", c.cmd, got, c.want)
		}
	}
	if got := fileChangeStep([]string{"/a/one.go", "/a/two.go", "/a/three.go", "/a/four.go", "/a/one.go"}).Text(0); got != "✏️ one.go, two.go, three.go 외 1개 수정" {
		t.Errorf("file change: %q", got)
	}
}

func TestStepRoundTrip(t *testing.T) {
	var got []string
	emitStep(func(s string) { got = append(got, s) }, Step{Icon: "📄", Target: "a.go", Verb: "확인", Sub: true})
	s, ok := DecodeStep(got[0])
	if !ok || s.Target != "a.go" || !s.Sub {
		t.Fatalf("decoded %+v from %q", s, got[0])
	}
	if _, ok := DecodeStep("TOOL_START:🔧 x"); ok {
		t.Fatal("decoded a non-step")
	}
}
