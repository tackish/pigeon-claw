package provider

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The shape seen from claude CLI: the agent sends a worker to the
// background and answers; when the worker finishes, the CLI starts a turn
// by itself and the agent reports. The run must stay open for that.
func TestRunStaysOpenUntilBackgroundWorkReports(t *testing.T) {
	c := NewClaudeCLI("test-model", "")
	stdin := &fakeStdin{}
	ss := &steerSession{stdin: stdin}

	var turns []string
	closedAtFirstTurn := true
	var lastTasks []Task
	sawProgress := false
	onStatus := func(s string) {
		if strings.HasPrefix(s, "TURN_RESULT:") {
			if len(turns) == 0 {
				closedAtFirstTurn = stdin.closed
			}
			turns = append(turns, strings.TrimPrefix(s, "TURN_RESULT:"))
		}
		if tasks, ok := DecodeTasks(s); ok {
			lastTasks = tasks
			for _, task := range tasks {
				if task.Activity == "Running make test" && task.Tools == 2 && task.Agent == "general-purpose" {
					sawProgress = true
				}
			}
		}
	}

	cmd := streamJSONCmd(
		`{"type":"system","subtype":"task_started","task_id":"t1","task_type":"local_agent","subagent_type":"general-purpose","description":"worker","is_backgrounded":true}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"t1","task_type":"local_agent","subagent_type":"general-purpose","description":"worker","start_time":1800000000000}]}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"launched"}]}}`,
		`{"type":"result","subtype":"success","result":"launched"}`,
		`{"type":"assistant","parent_tool_use_id":"tu1","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"make test"}}]}}`,
		`{"type":"system","subtype":"task_progress","task_id":"t1","description":"Running make test","usage":{"tool_uses":2}}`,
		`{"type":"system","subtype":"task_notification","task_id":"t1","status":"completed"}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"finished: ok"}]}}`,
		`{"type":"result","subtype":"success","result":"finished: ok"}`,
	)
	resp, err := c.executeCmd(context.Background(), cmd, onStatus, ss)
	if err != nil {
		t.Fatalf("executeCmd: %v", err)
	}
	if closedAtFirstTurn {
		t.Fatal("stdin closed at the first answer while a background worker still ran")
	}
	if len(turns) != 2 || turns[1] != "finished: ok" {
		t.Fatalf("both answers should be delivered, got %q", turns)
	}
	if !stdin.closed {
		t.Fatal("stdin should close once the worker reported back")
	}
	if !sawProgress {
		t.Fatal("the worker's progress should be reported")
	}
	if len(lastTasks) != 0 {
		t.Fatalf("no tasks should remain, got %+v", lastTasks)
	}
	if !strings.Contains(resp.Content, "launched") || !strings.Contains(resp.Content, "finished: ok") {
		t.Fatalf("content: %q", resp.Content)
	}
}

func TestCodexSubAgentsAreTracked(t *testing.T) {
	var last []Task
	tr := newTaskTracker(func(s string) {
		if tasks, ok := DecodeTasks(s); ok {
			last = tasks
		}
	})
	tr.handleCodex([]byte(`{"type":"collab_tool_call","tool":"spawn_agent","prompt":"Run experiment A\nthen report","receiver_thread_ids":["th1"],"status":"completed"}`), true)
	if len(last) != 1 || last[0].Description != "Run experiment A" {
		t.Fatalf("spawned agent not tracked: %+v", last)
	}
	tr.handleCodex([]byte(`{"type":"collab_tool_call","tool":"wait","receiver_thread_ids":["th1"],"agents_states":{"th1":{"status":"running"}}}`), false)
	if len(last) != 1 || last[0].Activity != "running" {
		t.Fatalf("state not applied: %+v", last)
	}
	tr.handleCodex([]byte(`{"type":"collab_tool_call","tool":"wait","receiver_thread_ids":["th1"],"agents_states":{"th1":{"status":"completed"}}}`), true)
	if len(last) != 0 {
		t.Fatalf("finished agent should be dropped: %+v", last)
	}
}

// Claude writes between tool calls while the turn goes on. Each message
// reaches the channel as it is written; the turn's result, which repeats
// the last one, is not posted again. Sub-agent text stays out.
func TestClaudeMessagesArePostedAsWritten(t *testing.T) {
	c := NewClaudeCLI("test-model", "")
	ss := &steerSession{stdin: &fakeStdin{}}

	var events []string
	onStatus := func(s string) {
		switch {
		case strings.HasPrefix(s, "TURN_RESULT:"):
			events = append(events, "post:"+strings.TrimPrefix(s, "TURN_RESULT:"))
		case strings.HasPrefix(s, StepStatusPrefix):
			events = append(events, "tool")
		}
	}
	cmd := streamJSONCmd(
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Checking the logs first."}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"tail log"}}]}}`,
		`{"type":"assistant","parent_tool_use_id":"tu1","message":{"content":[{"type":"text","text":"sub-agent notes"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Found it."}]}}`,
		`{"type":"result","subtype":"success","result":"Found it."}`,
	)
	resp, err := c.executeCmd(context.Background(), cmd, onStatus, ss)
	if err != nil {
		t.Fatalf("executeCmd: %v", err)
	}
	want := "post:Checking the logs first.|tool|post:Found it."
	if got := strings.Join(events, "|"); got != want {
		t.Fatalf("events\n got %s\nwant %s", got, want)
	}
	if resp.Content != "Checking the logs first.\n\nFound it." {
		t.Fatalf("content: %q", resp.Content)
	}
}

// A command that ran past its time limit goes to the background; the agent
// stops it itself (TaskStop) and answers. Claude may never report it as
// ended — the run must not wait for it.
func TestStoppedBackgroundCommandDoesNotHoldTheRun(t *testing.T) {
	c := NewClaudeCLI("test-model", "")
	stdin := &fakeStdin{}
	ss := &steerSession{stdin: stdin}
	cmd := streamJSONCmd(
		`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash","description":"find / -name ref"}]}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"TaskStop","input":{"task_id":"b1"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"done"}]}}`,
		`{"type":"result","subtype":"success","result":"done"}`,
	)
	if _, err := c.executeCmd(context.Background(), cmd, func(string) {}, ss); err != nil {
		t.Fatalf("executeCmd: %v", err)
	}
	if !stdin.closed {
		t.Fatal("the run kept waiting for a background command the agent had stopped")
	}
}

// The stream never says a background sub-agent ended, but Claude's own
// record of it does: the run ends instead of waiting for ever.
func TestRunEndsWhenWaitedOnSubAgentFinishedOnDisk(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".claude", "projects", "-work", "sess-1", "subagents")
	os.MkdirAll(dir, 0o755)
	meta := filepath.Join(dir, "agent-a1.meta.json")
	os.WriteFile(meta, []byte(`{"finished":false}`), 0o644)

	oldEvery, oldKill := pendingCheckEvery, pendingKillAfter
	pendingCheckEvery, pendingKillAfter = 50*time.Millisecond, 200*time.Millisecond
	defer func() { pendingCheckEvery, pendingKillAfter = oldEvery, oldKill }()

	c := NewClaudeCLI("test-model", "")
	stdin := &fakeStdin{}
	ss := &steerSession{stdin: stdin}
	cmd := streamJSONCmd(
		`{"type":"system","subtype":"init","session_id":"sess-1"}`,
		`{"type":"system","subtype":"task_started","task_id":"a1","task_type":"local_agent","is_backgrounded":true}`,
		`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"a1","task_type":"local_agent","description":"worker"}]}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"launched"}]}}`,
		`{"type":"result","subtype":"success","result":"launched"}`,
	)
	cmd.Args[2] += "\nsleep 30" // the CLI stays up, as if waiting itself

	go func() {
		time.Sleep(300 * time.Millisecond)
		os.WriteFile(meta, []byte(`{"finished":true}`), 0o644)
	}()
	start := time.Now()
	resp, err := c.executeCmd(context.Background(), cmd, func(string) {}, ss)
	if err != nil {
		t.Fatalf("executeCmd: %v", err)
	}
	ss.mu.Lock()
	closed := ss.closed
	ss.mu.Unlock()
	if !closed || time.Since(start) > 10*time.Second {
		t.Fatalf("the run did not end (closed=%v after %s)", closed, time.Since(start))
	}
	if resp.Content != "launched" {
		t.Fatalf("content %q", resp.Content)
	}
}

// Resuming a session whose last run was cut off: the CLI reports the
// stopped job and an empty no-turn result before answering our message.
// The run must stay open to messages sent while it works.
func TestResumeNoticeDoesNotCloseTheRun(t *testing.T) {
	c := NewClaudeCLI("test-model", "")
	stdin := &fakeStdin{}
	ss := &steerSession{stdin: stdin}
	closedAtAnswer := true
	onStatus := func(s string) {
		if strings.HasPrefix(s, "TURN_RESULT:") {
			ss.mu.Lock()
			closedAtAnswer = ss.closed
			ss.mu.Unlock()
		}
	}
	cmd := streamJSONCmd(
		`{"type":"system","subtype":"task_notification","task_id":"b1","status":"stopped"}`,
		`{"type":"system","subtype":"init","session_id":"s1"}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"","num_turns":0}`,
		`{"type":"system","subtype":"init","session_id":"s1"}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Hi!"}]}}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"Hi!","num_turns":1}`,
	)
	resp, err := c.executeCmd(context.Background(), cmd, onStatus, ss)
	if err != nil {
		t.Fatalf("executeCmd: %v", err)
	}
	if closedAtAnswer {
		t.Fatal("the run was closed to new messages before it answered")
	}
	if !stdin.closed || resp.Content != "Hi!" {
		t.Fatalf("closed=%v content=%q", stdin.closed, resp.Content)
	}
}
