package provider

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestCodexPlanReadsTheLogin(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_plan_type":"pro"}}`))
	jwt := "eyJhbGciOiJub25lIn0." + payload + ".sig"
	os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"tokens":{"id_token":"`+jwt+`"}}`), 0600)
	if got := NewCodexCLI("").Plan(); got != "pro" {
		t.Fatalf("Plan() = %q, want pro", got)
	}
	os.Remove(filepath.Join(dir, "auth.json"))
	if got := NewCodexCLI("").Plan(); got != "" {
		t.Fatalf("no login: Plan() = %q", got)
	}
}

// Signing in again (a plan upgrade) must show the new models at once, not
// after the cache's hour runs out.
func TestModelCacheRelistsWhenTheStampChanges(t *testing.T) {
	var m modelCache
	calls := 0
	fetch := func() ([]ModelInfo, error) { calls++; return []ModelInfo{{ID: "x"}}, nil }
	m.get("login-1", fetch)
	m.get("login-1", fetch)
	if calls != 1 {
		t.Fatalf("same stamp listed %d times", calls)
	}
	m.get("login-2", fetch)
	if calls != 2 {
		t.Fatal("a new stamp must list again")
	}
}
