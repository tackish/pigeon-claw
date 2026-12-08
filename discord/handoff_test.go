package discord

import "testing"

func TestAgentForModelName(t *testing.T) {
	for model, want := range map[string]string{
		"claude-sonnet-5-5": "claude-cli",
		"opus":              "claude-cli",
		"gpt-5.5":           "codex-cli",
		"gpt-5-codex":       "codex-cli",
		"gemini-3-pro":      "gemini-cli",
		"llama3":            "",
	} {
		if got := agentForModelName(model); got != want {
			t.Errorf("agentForModelName(%q) = %q, want %q", model, got, want)
		}
	}
}

func TestSetChannelsAppliesLive(t *testing.T) {
	h := NewHandler(nil, []string{"1"}, nil, "")
	if _, _, serves := h.channelPolicy("2"); serves {
		t.Fatal("channel 2 served before it was added")
	}
	if !h.SetChannels([]string{"1"}, []string{"2"}) {
		t.Fatal("SetChannels reported no change")
	}
	if _, mentionOnly, serves := h.channelPolicy("2"); !serves || !mentionOnly {
		t.Fatalf("channel 2: serves=%v mentionOnly=%v", serves, mentionOnly)
	}
	if h.SetChannels([]string{"1"}, []string{"2"}) {
		t.Fatal("same lists reported as a change")
	}
}
