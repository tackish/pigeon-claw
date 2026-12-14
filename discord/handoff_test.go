package discord

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tackish/pigeon-claw/provider"
)

func TestAgentForModelName(t *testing.T) {
	for model, want := range map[string]string{
		"claude-sonnet-5-5": "claude-cli",
		"opus":              "claude-cli",
		"gpt-5.5":           "codex-cli",
		"gpt-5-codex":       "codex-cli",
		"gemini-4-hydrogen": "antigravity-cli",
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

func TestFormatTasks(t *testing.T) {
	got := formatTasks([]provider.Task{
		{ID: "a", Kind: "agent", Agent: "general-purpose", Description: "experiment A", Activity: "Running make test", Tools: 5, Background: true},
		{ID: "b", Kind: "shell", Description: "npm test", Background: true},
	})
	for _, want := range []string{"서브에이전트 1개", "명령 1개", "백그라운드 2개", "general-purpose · experiment A — Running make test", "tool 5", "└ 명령 · npm test"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if formatTasks(nil) != "" {
		t.Error("no tasks, no lines")
	}
}

func TestFormatTodosKeepsTheCurrentItemInView(t *testing.T) {
	var todos []provider.Todo
	for i := 0; i < 12; i++ {
		status := "completed"
		if i == 9 {
			status = "in_progress"
		} else if i > 9 {
			status = "pending"
		}
		todos = append(todos, provider.Todo{Text: fmt.Sprintf("step %d", i), Status: status})
	}
	out := formatTodos(todos)
	if !strings.Contains(out, "📋 할 일 9/12") || !strings.Contains(out, "▶ step 9") || !strings.Contains(out, "✅ … 4개 완료") {
		t.Fatalf("out:\n%s", out)
	}
	if formatTodos(nil) != "" {
		t.Fatal("no list, no lines")
	}
}
