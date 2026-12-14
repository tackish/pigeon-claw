package provider

import (
	"os"
	"path/filepath"
	"testing"
)

// A sub-agent's file carries its parent's record after its own. It must not
// show up as the parent, nor at all.
func TestCodexSubagentsAreNotListed(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2030", "01", "02")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const parent = `{"type":"session_meta","payload":{"id":"parent","cwd":"/work/a","source":"cli"}}` + "\n"
	const prompt = `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"fix the build"}]}}` + "\n"
	for name, body := range map[string]string{
		"rollout-1-parent.jsonl": parent + prompt,
		"rollout-2-child.jsonl": `{"type":"session_meta","payload":{"id":"child","cwd":"/work/a","source":{"subagent":{"thread_spawn":{}}}}}` + "\n" +
			parent + prompt,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := listCodexSessions(home, 10)
	if err != nil || len(got) != 1 || got[0].ID != "parent" || got[0].Cwd != "/work/a" {
		t.Fatalf("sessions = %+v, %v", got, err)
	}
}
