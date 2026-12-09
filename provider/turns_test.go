package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var turnStart = time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)

func at(min int) string {
	return turnStart.Add(time.Duration(min) * time.Minute).Format(time.RFC3339Nano)
}

func entry(v map[string]any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func prompt(min int, text string) string {
	return entry(map[string]any{"type": "user", "timestamp": at(min), "message": map[string]any{
		"role": "user", "content": []any{map[string]any{"type": "text", "text": text}}}})
}

func toolUse(min int, id string, background bool) string {
	input := map[string]any{"command": "make"}
	if background {
		input["run_in_background"] = true
	}
	return entry(map[string]any{"type": "assistant", "timestamp": at(min), "message": map[string]any{
		"id": "msg_" + id, "stop_reason": "tool_use",
		"content": []any{map[string]any{"type": "tool_use", "id": id, "name": "Bash", "input": input}}}})
}

func toolResult(min int, id string) string {
	return entry(map[string]any{"type": "user", "timestamp": at(min), "message": map[string]any{
		"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": "ok"}}}})
}

func answerBlock(min int, msgID, blockType, text string) string {
	block := map[string]any{"type": blockType}
	if blockType == "text" {
		block["text"] = text
	} else {
		block["thinking"] = text
	}
	return entry(map[string]any{"type": "assistant", "timestamp": at(min), "message": map[string]any{
		"id": msgID, "stop_reason": "end_turn", "content": []any{block}}})
}

func queueOp(min int, op, content string) string {
	e := map[string]any{"type": "queue-operation", "operation": op, "timestamp": at(min)}
	if content != "" {
		e["content"] = content
	}
	return entry(e)
}

func notice(toolUseID, status string) string {
	return "<task-notification>\n<task-id>t1</task-id>\n<tool-use-id>" + toolUseID +
		"</tool-use-id>\n<status>" + status + "</status>\n</task-notification>"
}

// The bot missed the answer that closed the turn: the session has it.
func TestClaudeTurnFinishedWithAnswer(t *testing.T) {
	lines := []string{
		queueOp(1, "enqueue", ""), queueOp(1, "dequeue", ""),
		prompt(1, "build it"),
		toolUse(2, "toolu_a", false), toolResult(3, "toolu_a"),
		answerBlock(4, "msg_end", "thinking", "done?"),
		answerBlock(4, "msg_end", "text", "Built it."),
		answerBlock(4, "msg_end", "text", "Preview is up."),
		entry(map[string]any{"type": "system", "subtype": "stop_hook_summary", "timestamp": at(4)}),
		entry(map[string]any{"type": "last-prompt"}),
	}
	got, ok := claudeFinishedTurn(lines, turnStart)
	if !ok || got != "Built it.\n\nPreview is up." {
		t.Fatalf("got %q, %v", got, ok)
	}
}

func TestClaudeTurnNotFinished(t *testing.T) {
	base := []string{prompt(1, "build it"), toolUse(2, "toolu_a", false)}
	answered := append(append([]string{}, base...), toolResult(3, "toolu_a"), answerBlock(4, "msg_end", "text", "Built it."))
	cases := map[string]struct {
		lines []string
		since time.Time
	}{
		"waiting on a tool":     {base, turnStart},
		"tool result came back": {append(append([]string{}, base...), toolResult(3, "toolu_a")), turnStart},
		"only thinking so far":  {append(append([]string{}, base...), toolResult(3, "toolu_a"), answerBlock(4, "m", "thinking", "hm")), turnStart},
		"answer before the run": {answered, turnStart.Add(10 * time.Minute)},
		"message queued after":  {append(append([]string{}, answered...), queueOp(5, "enqueue", "")), turnStart},
		"next prompt started":   {append(append([]string{}, answered...), prompt(6, "and more")), turnStart},
		"background job running": {[]string{
			prompt(1, "build it"), toolUse(2, "toolu_bg", true), toolResult(2, "toolu_bg"),
			answerBlock(3, "msg_end", "text", "Started the build; I'll report back."),
		}, turnStart},
	}
	for name, c := range cases {
		if got, ok := claudeFinishedTurn(c.lines, c.since); ok {
			t.Errorf("%s: finished with %q", name, got)
		}
	}
}

// A background job that reported back no longer holds the turn open, and
// a steered message the agent took in is not left waiting.
func TestClaudeTurnFinishedAfterBackgroundJob(t *testing.T) {
	lines := []string{
		prompt(1, "build it"), toolUse(2, "toolu_bg", true), toolResult(2, "toolu_bg"),
		queueOp(3, "enqueue", ""), queueOp(3, "remove", "also add a test"),
		queueOp(4, "enqueue", notice("toolu_bg", "completed")),
		queueOp(4, "remove", notice("toolu_bg", "completed")),
		toolUse(5, "toolu_c", false), toolResult(5, "toolu_c"),
		answerBlock(6, "msg_end", "text", "Build and test done."),
	}
	if got, ok := claudeFinishedTurn(lines, turnStart); !ok || got != "Build and test done." {
		t.Fatalf("got %q, %v", got, ok)
	}
}

// Context added mid-turn — a compaction summary, injected notes — is not a
// new turn.
func TestClaudeTurnIgnoresContextEntries(t *testing.T) {
	summary := entry(map[string]any{"type": "user", "isCompactSummary": true, "timestamp": at(5),
		"message": map[string]any{"role": "user", "content": "This session is being continued"}})
	lines := []string{prompt(1, "go"), answerBlock(4, "msg_end", "text", "Done."), summary}
	if _, ok := claudeFinishedTurn(lines, turnStart); !ok {
		t.Fatal("a compaction summary must not reopen the turn")
	}
}

func TestCodexTurn(t *testing.T) {
	ev := func(min int, typ, answer string) string {
		p := map[string]any{"type": typ}
		if answer != "" {
			p["last_agent_message"] = answer
		}
		return entry(map[string]any{"type": "event_msg", "timestamp": at(min), "payload": p})
	}
	done := []string{ev(1, "task_started", ""), ev(3, "task_complete", "Shipped."), ev(4, "item_completed", "")}
	if got, ok := codexFinishedTurn(done, turnStart); !ok || got != "Shipped." {
		t.Fatalf("got %q, %v", got, ok)
	}
	for name, lines := range map[string][]string{
		"next turn running": append(append([]string{}, done...), ev(5, "task_started", "")),
		"turn aborted":      {ev(1, "task_started", ""), ev(2, "turn_aborted", "")},
		"no answer":         {ev(1, "task_started", ""), ev(2, "task_complete", "")},
	} {
		if _, ok := codexFinishedTurn(lines, turnStart); ok {
			t.Errorf("%s: reported finished", name)
		}
	}
	if _, ok := codexFinishedTurn(done, turnStart.Add(time.Hour)); ok {
		t.Error("an answer from before the run must not count")
	}
}

// A line carrying a picture runs to megabytes; the lines after it must
// still be read.
func TestTailLinesReadsPastHugeLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	content := "first\n" + strings.Repeat("x", 3<<20) + "\nlast\n"
	os.WriteFile(path, []byte(content), 0600)
	lines := tailLines(path, int64(len(content)))
	if len(lines) != 3 || lines[2] != "last" {
		t.Fatalf("read %d lines", len(lines))
	}
}

// When the turn started further back than the first read reaches, more of
// the file is read.
func TestLinesSinceReachesBackToTheRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	f, _ := os.Create(path)
	f.WriteString(prompt(1, "go") + "\n")
	filler := entry(map[string]any{"type": "attachment", "timestamp": at(2), "blob": strings.Repeat("y", 1<<20)}) + "\n"
	for i := 0; i < 20; i++ {
		f.WriteString(filler)
	}
	f.WriteString(answerBlock(3, "msg_end", "text", "Done.") + "\n")
	f.Close()

	lines, ok := linesSince(path, turnStart.Add(90*time.Second))
	if !ok || len(lines) != 22 {
		t.Fatalf("ok=%v lines=%d", ok, len(lines))
	}
	if got, ok := claudeFinishedTurn(lines, turnStart); !ok || got != "Done." {
		t.Fatalf("got %q, %v", got, ok)
	}
}
