package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// A restart cuts off the request being worked on, and the next start runs
// it again in its session. When the agent had in fact already finished —
// it answered, and the bot only missed the answer or had not posted it yet —
// running it again makes the agent look for something more to do. The bot
// reads the session first, and posts the answer that is there instead.

// TurnReader reads a saved session to see how its last turn ended.
type TurnReader interface {
	// FinishedTurn returns the answer that ended the session's last turn,
	// when that turn ended after since and left nothing to wait for: no
	// background job still running and no message queued for the agent.
	// ok is false whenever that cannot be told for sure.
	FinishedTurn(sessionID string, since time.Time) (answer string, ok bool)
}

// FinishedTurn reads the Claude Code session file.
func (c *ClaudeCLI) FinishedTurn(sessionID string, since time.Time) (string, bool) {
	home, _ := os.UserHomeDir()
	path := newestFile(filepath.Join(home, ".claude", "projects", "*", sessionID+".jsonl"))
	if path == "" {
		return "", false
	}
	lines, ok := linesSince(path, since)
	if !ok {
		return "", false
	}
	return claudeFinishedTurn(lines, since)
}

// FinishedTurn reads the Codex rollout file.
func (c *CodexCLI) FinishedTurn(sessionID string, since time.Time) (string, bool) {
	home, _ := os.UserHomeDir()
	path := newestFile(filepath.Join(home, ".codex", "sessions", "*", "*", "*", "rollout-*-"+sessionID+".jsonl"))
	if path == "" {
		return "", false
	}
	lines, ok := linesSince(path, since)
	if !ok {
		return "", false
	}
	return codexFinishedTurn(lines, since)
}

// newestFile is the most recently written file matching pattern.
func newestFile(pattern string) string {
	matches, _ := filepath.Glob(pattern)
	sort.Slice(matches, func(i, j int) bool {
		a, _ := os.Stat(matches[i])
		b, _ := os.Stat(matches[j])
		return a != nil && b != nil && a.ModTime().After(b.ModTime())
	})
	if len(matches) == 0 {
		return ""
	}
	return matches[0]
}

// maxTurnRead bounds how much of a session file is read to find a turn.
// Sessions with pictures in them grow to hundreds of megabytes.
const maxTurnRead = 256 << 20

// linesSince returns the end of a session file, reaching back to before
// since. ok is false when that would mean reading more than maxTurnRead:
// a turn that is only partly read cannot be judged.
func linesSince(path string, since time.Time) ([]string, bool) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, false
	}
	for n := int64(16 << 20); ; n *= 4 {
		lines := tailLines(path, n)
		if n >= st.Size() {
			return lines, true
		}
		if first, ok := firstTimestamp(lines); ok && !first.After(since) {
			return lines, true
		}
		if n >= maxTurnRead {
			return nil, false
		}
	}
}

// firstTimestamp is the earliest "timestamp" in lines, both Claude and
// Codex session files carry one on most lines.
func firstTimestamp(lines []string) (time.Time, bool) {
	for _, line := range lines {
		var e struct {
			Timestamp string `json:"timestamp"`
		}
		if json.Unmarshal([]byte(line), &e) != nil {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, e.Timestamp); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// taskNoticeRe finds a background job's completion notice, as Claude Code
// writes it into the session when the job ends.
var taskNoticeRe = regexp.MustCompile(`<task-notification>.*?</task-notification>`)
var noticeToolRe = regexp.MustCompile(`<tool-use-id>([^<]+)</tool-use-id>`)
var noticeStatusRe = regexp.MustCompile(`<status>([^<]+)</status>`)
var jsonAngles = strings.NewReplacer(`\u003c`, "<", `\u003e`, ">")

// claudeFinishedTurn reads a Claude Code session: the last turn is finished
// when its last entry is the agent's closing answer (stop_reason end_turn,
// with text), no message waits in the queue, and every background job the
// turn started has reported back.
func claudeFinishedTurn(lines []string, since time.Time) (string, bool) {
	var (
		answer   string
		answerID string
		finished bool
		at       time.Time
		queued   int
		running  = map[string]bool{} // background tool uses not heard back from
	)
	for _, line := range lines {
		var e struct {
			Type        string `json:"type"`
			Operation   string `json:"operation"`
			Timestamp   string `json:"timestamp"`
			IsSidechain bool   `json:"isSidechain"`
			IsMeta      bool   `json:"isMeta"`
			IsSummary   bool   `json:"isCompactSummary"`
			Transcript  bool   `json:"isVisibleInTranscriptOnly"`
			Message     struct {
				ID         string          `json:"id"`
				StopReason string          `json:"stop_reason"`
				Content    json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(line), &e) != nil || e.IsSidechain {
			continue
		}
		ts, _ := time.Parse(time.RFC3339Nano, e.Timestamp)

		if e.Type != "assistant" {
			// Written as is, or with < and > escaped.
			raw := jsonAngles.Replace(line)
			for _, notice := range taskNoticeRe.FindAllString(raw, -1) {
				id := noticeToolRe.FindStringSubmatch(notice)
				status := noticeStatusRe.FindStringSubmatch(notice)
				if id != nil && status != nil && status[1] != "running" {
					delete(running, id[1])
				}
			}
		}

		switch e.Type {
		case "queue-operation":
			switch e.Operation {
			case "enqueue":
				queued++
			case "dequeue", "remove":
				if queued > 0 {
					queued--
				}
			}
		case "user":
			if e.IsMeta || e.IsSummary || e.Transcript {
				continue // context added mid-turn, not a new turn
			}
			// A prompt starts a turn, a tool result continues one.
			finished, answer, answerID = false, "", ""
		case "assistant":
			var blocks []struct {
				Type  string `json:"type"`
				ID    string `json:"id"`
				Text  string `json:"text"`
				Input struct {
					Background bool `json:"run_in_background"`
				} `json:"input"`
			}
			json.Unmarshal(e.Message.Content, &blocks)
			tools := false
			var texts []string
			for _, b := range blocks {
				switch b.Type {
				case "tool_use":
					tools = true
					if b.Input.Background && ts.After(since) {
						running[b.ID] = true
					}
				case "text":
					texts = append(texts, b.Text)
				}
			}
			if tools || e.Message.StopReason != "end_turn" {
				finished, answer, answerID = false, "", ""
				continue
			}
			// One message is written as several entries, a block each.
			if e.Message.ID != answerID {
				answer, answerID = "", e.Message.ID
			}
			for _, t := range texts {
				if answer != "" {
					answer += "\n\n"
				}
				answer += t
			}
			finished = strings.TrimSpace(answer) != ""
			at = ts
		}
	}
	if !finished || !at.After(since) || queued > 0 || len(running) > 0 {
		return "", false
	}
	return answer, true
}

// codexFinishedTurn reads a Codex rollout: the last turn is finished when
// the last turn event is task_complete, which carries the closing answer.
func codexFinishedTurn(lines []string, since time.Time) (string, bool) {
	var (
		answer   string
		finished bool
		at       time.Time
	)
	for _, line := range lines {
		var e struct {
			Type      string `json:"type"`
			Timestamp string `json:"timestamp"`
			Payload   struct {
				Type   string  `json:"type"`
				Answer *string `json:"last_agent_message"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &e) != nil || e.Type != "event_msg" {
			continue
		}
		switch e.Payload.Type {
		case "task_started", "turn_started", "turn_aborted", "user_message":
			finished, answer = false, ""
		case "task_complete", "turn_complete":
			answer = ""
			if e.Payload.Answer != nil {
				answer = *e.Payload.Answer
			}
			finished = strings.TrimSpace(answer) != ""
			at, _ = time.Parse(time.RFC3339Nano, e.Timestamp)
		}
	}
	if !finished || !at.After(since) {
		return "", false
	}
	return answer, true
}
