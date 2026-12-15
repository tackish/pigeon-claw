package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSetChannelsKeepsTheRestOfTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	in := "# pigeon-claw config\nDISCORD_TOKEN=x\n# MENTION_CHANNELS=\nALLOWED_CHANNELS=1\nLOG_LEVEL=info\nALLOWED_CHANNELS=9\n"
	if err := os.WriteFile(path, []byte(in), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SetChannels(path, []string{"1", "2"}, []string{"3"}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	want := "# pigeon-claw config\nDISCORD_TOKEN=x\nMENTION_CHANNELS=3\nALLOWED_CHANNELS=1,2\nLOG_LEVEL=info\n"
	if string(got) != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0600 {
		t.Fatalf("mode %v, want 0600", st.Mode().Perm())
	}

	allowed, mention, err := ReadChannels(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(allowed, []string{"1", "2"}) || !reflect.DeepEqual(mention, []string{"3"}) {
		t.Fatalf("read back %v %v", allowed, mention)
	}
}

func TestSetChannelsAppendsMissingKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	os.WriteFile(path, []byte("DISCORD_TOKEN=x\n"), 0600)
	if err := SetChannels(path, []string{"1"}, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if want := "DISCORD_TOKEN=x\nALLOWED_CHANNELS=1\nMENTION_CHANNELS=\n"; string(got) != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
}

func TestSetValueReplacesOrAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	os.WriteFile(path, []byte("DISCORD_TOKEN=x\n# USAGE_WARNINGS=on\n"), 0600)
	if err := SetValue(path, UsageWarningsKey, "off"); err != nil {
		t.Fatal(err)
	}
	if err := SetValue(path, "LOG_LEVEL", "debug"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if want := "DISCORD_TOKEN=x\nUSAGE_WARNINGS=off\nLOG_LEVEL=debug\n"; string(got) != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
}

func TestUnusedKeysNamesLeftovers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	os.WriteFile(path, []byte("DISCORD_TOKEN=x\n# PROVIDER_PRIORITY=claude\nPROVIDER_PRIORITY=claude-cli\nALLOWED_CHANNELS=1\nOLLAMA_MODEL=llama3\n"), 0o600)
	got := UnusedKeys(path)
	if len(got) != 2 || got[0] != "PROVIDER_PRIORITY" || got[1] != "OLLAMA_MODEL" {
		t.Fatalf("want the two leftover keys, got %q", got)
	}
}
