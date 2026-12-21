package provider

import (
	"os"
	"path/filepath"
	"testing"
)

// After a codex update the server and the model list are out of date: the
// new codex can have models and settings the old one doesn't know.
func TestServerStampFollowsTheCodexBinary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	bin := filepath.Join(home, ".local", "bin")
	os.MkdirAll(bin, 0755)
	install := func(version string) {
		real := filepath.Join(home, "releases", version, "codex")
		os.MkdirAll(filepath.Dir(real), 0755)
		os.WriteFile(real, []byte("#!/bin/sh\n"), 0755)
		os.Remove(filepath.Join(bin, "codex"))
		if err := os.Symlink(real, filepath.Join(bin, "codex")); err != nil {
			t.Fatal(err)
		}
	}

	install("1.0")
	before := serverStamp()
	if serverStamp() != before {
		t.Fatal("the stamp changed with nothing changed")
	}
	install("1.1")
	if serverStamp() == before {
		t.Error("a codex update left the stamp as it was")
	}
	if codexModelStamp() != serverStamp() {
		t.Error("the model list follows the same stamp")
	}
}
