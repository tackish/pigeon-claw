package provider

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeClaudeHome sets up a home with a Claude session and a fake claude
// that compacts it, returning the session ID and the session's folder.
func fakeClaudeHome(t *testing.T, script string) (string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	work := t.TempDir()
	id := "00000000-0000-4000-8000-000000000001"
	proj := filepath.Join(home, ".claude", "projects", "-work")
	os.MkdirAll(proj, 0o755)
	session := filepath.Join(proj, id+".jsonl")
	os.WriteFile(session, []byte(`{"type":"user","cwd":"`+work+`","message":{"role":"user","content":"hi"}}`+"\n"), 0o644)
	bin := filepath.Join(home, ".local", "bin")
	os.MkdirAll(bin, 0o755)
	script = strings.ReplaceAll(script, "SESSION", session)
	os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"+script), 0o755)
	return id, work
}

func TestClaudeCompactReadsTokens(t *testing.T) {
	id, work := fakeClaudeHome(t, `
pwd > "$HOME/ran-in"
echo "$@" > "$HOME/args"
echo '{"type":"system","subtype":"compact_boundary","compactMetadata":{"trigger":"manual","preTokens":49598,"postTokens":15213}}' >> SESSION
echo '{"type":"result","subtype":"success","is_error":false,"result":""}'
`)
	res, err := (&ClaudeCLI{}).Compact(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if res.Before != 49598 || res.After != 15213 {
		t.Fatalf("result %+v", res)
	}
	home := os.Getenv("HOME")
	ran, _ := os.ReadFile(filepath.Join(home, "ran-in"))
	want, _ := filepath.EvalSymlinks(work)
	if got, _ := filepath.EvalSymlinks(strings.TrimSpace(string(ran))); got != want {
		t.Errorf("ran in %q, want the session's folder %q", got, want)
	}
	args, _ := os.ReadFile(filepath.Join(home, "args"))
	if !strings.Contains(string(args), "-p /compact --resume "+id) {
		t.Errorf("args %q", args)
	}
}

func TestClaudeCompactReportsAnError(t *testing.T) {
	id, _ := fakeClaudeHome(t, `
echo '{"type":"result","subtype":"error","is_error":true,"result":"Not enough messages to compact."}'
`)
	_, err := (&ClaudeCLI{}).Compact(context.Background(), id)
	if err == nil || !strings.Contains(err.Error(), "Not enough messages") {
		t.Fatalf("err %v", err)
	}
}

func TestCodexContextTokensIsTheLastCount(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	id := "00000000-0000-4000-8000-000000000002"
	dir := filepath.Join(home, ".codex", "sessions", "2026", "01", "02")
	os.MkdirAll(dir, 0o755)
	lines := []string{
		`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000}}}}`,
		`{"type":"event_msg","payload":{"type":"agent_message","message":"hi"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":null}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":2500}}}}`,
	}
	os.WriteFile(filepath.Join(dir, "rollout-2026-01-02T00-00-00-"+id+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	if got := codexContextTokens(id); got != 2500 {
		t.Fatalf("got %d", got)
	}
	if got := codexContextTokens("missing"); got != 0 {
		t.Fatalf("missing session: %d", got)
	}
}

func TestTailLinesDropsThePartialFirstLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	os.WriteFile(path, []byte("aaaa\nbbbb\ncccc\n"), 0o644)
	if got := tailLines(path, 7); strings.Join(got, ",") != "cccc" {
		t.Fatalf("tail 7: %q", got)
	}
	if got := tailLines(path, 100); strings.Join(got, ",") != "aaaa,bbbb,cccc" {
		t.Fatalf("whole: %q", got)
	}
}
