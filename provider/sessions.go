package provider

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// SessionInfo describes one of an agent's saved sessions, for offering it
// to a channel.
type SessionInfo struct {
	ID      string
	Title   string    // the agent's title for it, else the first prompt
	Cwd     string    // directory the session ran in
	Updated time.Time // last write
}

// SessionLister is implemented by agents whose saved sessions can be
// listed, so a channel can take over an existing session.
type SessionLister interface {
	ListSessions(limit int) ([]SessionInfo, error)
}

// How much of a session file is read for a listing. Session files grow to
// many megabytes; the directory and first prompt are near the start and
// the latest title near the end.
const (
	sessionHeadBytes = 512 * 1024
	sessionTailBytes = 256 * 1024
)

// ListSessions lists Claude Code sessions on this machine, newest first —
// across every project, since `claude --resume <id>` finds a session from
// any directory.
func (c *ClaudeCLI) ListSessions(limit int) ([]SessionInfo, error) {
	home, _ := os.UserHomeDir()
	return listClaudeSessions(filepath.Join(home, ".claude", "projects"), limit)
}

func listClaudeSessions(root string, limit int) ([]SessionInfo, error) {
	files, err := filepath.Glob(filepath.Join(root, "*", "*.jsonl"))
	if err != nil {
		return nil, err
	}
	var out []SessionInfo
	for _, f := range newestFirst(files) {
		if len(out) >= limit {
			break
		}
		info, ok := readClaudeSession(f.path)
		if !ok {
			continue
		}
		info.Updated = f.mod
		out = append(out, info)
	}
	return out, nil
}

type claudeLine struct {
	Type        string          `json:"type"`
	Cwd         string          `json:"cwd"`
	IsMeta      bool            `json:"isMeta"`
	IsSidechain bool            `json:"isSidechain"`
	AITitle     string          `json:"aiTitle"`
	CustomTitle string          `json:"customTitle"`
	Message     json.RawMessage `json:"message"`
}

// readClaudeSession reads a session's directory, title and first prompt.
// Sessions with no prompt (never used) are skipped.
func readClaudeSession(path string) (SessionInfo, bool) {
	info := SessionInfo{ID: strings.TrimSuffix(filepath.Base(path), ".jsonl")}
	var firstPrompt, aiTitle, customTitle string

	scan := func(data []byte, head bool) {
		sc := bufio.NewScanner(strings.NewReader(string(data)))
		sc.Buffer(make([]byte, 64*1024), sessionHeadBytes)
		for sc.Scan() {
			var l claudeLine
			if json.Unmarshal(sc.Bytes(), &l) != nil {
				continue
			}
			if info.Cwd == "" && l.Cwd != "" {
				info.Cwd = l.Cwd
			}
			switch l.Type {
			case "ai-title":
				if l.AITitle != "" {
					aiTitle = l.AITitle
				}
			case "custom-title":
				if l.CustomTitle != "" {
					customTitle = l.CustomTitle
				}
			case "user":
				if head && firstPrompt == "" && !l.IsMeta && !l.IsSidechain {
					firstPrompt = cleanPrompt(claudeMessageText(l.Message))
				}
			}
		}
	}
	head, tail, err := readHeadTail(path)
	if err != nil {
		return info, false
	}
	scan(head, true)
	if tail != nil {
		scan(tail, false)
	}

	switch {
	case customTitle != "":
		info.Title = customTitle
	case aiTitle != "":
		info.Title = aiTitle
	default:
		info.Title = firstPrompt
	}
	return info, firstPrompt != "" || info.Title != ""
}

// claudeMessageText pulls the text out of a user message, whose content is
// either a string or a list of blocks (tool results carry no text).
func claudeMessageText(raw json.RawMessage) string {
	var msg struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return ""
	}
	var s string
	if json.Unmarshal(msg.Content, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(msg.Content, &blocks) != nil {
		return ""
	}
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			return b.Text
		}
	}
	return ""
}

// ListSessions lists Codex sessions on this machine, newest first.
func (c *CodexCLI) ListSessions(limit int) ([]SessionInfo, error) {
	home, _ := os.UserHomeDir()
	return listCodexSessions(filepath.Join(home, ".codex"), limit)
}

func listCodexSessions(codexHome string, limit int) ([]SessionInfo, error) {
	files, err := filepath.Glob(filepath.Join(codexHome, "sessions", "*", "*", "*", "rollout-*.jsonl"))
	if err != nil {
		return nil, err
	}
	titles := codexThreadNames(filepath.Join(codexHome, "session_index.jsonl"))

	var out []SessionInfo
	for _, f := range newestFirst(files) {
		if len(out) >= limit {
			break
		}
		info, ok := readCodexSession(f.path)
		if !ok {
			continue
		}
		if t := titles[info.ID]; t != "" {
			info.Title = t
		}
		info.Updated = f.mod
		out = append(out, info)
	}
	return out, nil
}

// codexThreadNames reads Codex's index of thread titles; later lines win.
func codexThreadNames(path string) map[string]string {
	names := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return names
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 64<<20)
	for sc.Scan() {
		var e struct {
			ID   string `json:"id"`
			Name string `json:"thread_name"`
		}
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.ID != "" && e.Name != "" {
			names[e.ID] = e.Name
		}
	}
	return names
}

// readCodexSession reads a session's ID, folder and first prompt. ok is
// false for a sub-agent's: its file starts with its own record and goes on
// with a copy of its parent's, and it is not a conversation to pick up.
func readCodexSession(path string) (SessionInfo, bool) {
	head, _, err := readHeadTail(path)
	if err != nil {
		return SessionInfo{}, false
	}
	var info SessionInfo
	subagent := false
	sc := bufio.NewScanner(strings.NewReader(string(head)))
	sc.Buffer(make([]byte, 64*1024), sessionHeadBytes)
	for sc.Scan() {
		var l struct {
			Type    string `json:"type"`
			Payload struct {
				ID      string          `json:"id"`
				Cwd     string          `json:"cwd"`
				Source  json.RawMessage `json:"source"`
				Type    string          `json:"type"`
				Role    string          `json:"role"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"payload"`
		}
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		switch {
		case l.Type == "session_meta":
			if info.ID == "" {
				info.ID, info.Cwd = l.Payload.ID, l.Payload.Cwd
				// "cli", "vscode", … or {"subagent": …}
				subagent = strings.Contains(string(l.Payload.Source), `"subagent"`)
			}
		case l.Type == "response_item" && l.Payload.Type == "message" && l.Payload.Role == "user":
			for _, c := range l.Payload.Content {
				if t := cleanPrompt(c.Text); t != "" && info.Title == "" {
					info.Title = t
				}
			}
		}
		if info.ID != "" && info.Title != "" {
			break
		}
	}
	return info, info.ID != "" && info.Title != "" && !subagent
}

// cleanPrompt turns a raw first message into a title. Messages that are
// only injected context (<environment_context>, <system-reminder>, slash
// command wrappers, AGENTS.md) yield "". pigeon-claw's own wrappers are
// peeled off so the user's words show.
func cleanPrompt(text string) string {
	text = strings.TrimSpace(text)
	for _, tag := range []string{"pigeon-claw-instructions", "conversation-context"} {
		if strings.HasPrefix(text, "<"+tag+">") {
			if i := strings.Index(text, "</"+tag+">"); i >= 0 {
				text = strings.TrimSpace(text[i+len(tag)+3:])
			}
		}
	}
	if strings.HasPrefix(text, imageNoteHeader) || strings.HasPrefix(text, "[첨부된 이미지") { // i18n:keep (written by older versions)
		if i := strings.Index(text, "\n\n"); i >= 0 {
			text = strings.TrimSpace(text[i+2:])
		}
	}
	if text == "" || strings.HasPrefix(text, "<") || strings.HasPrefix(text, "# AGENTS.md") ||
		strings.HasPrefix(text, "# Context from my IDE setup") ||
		strings.HasPrefix(text, "Caveat:") {
		return ""
	}
	return strings.Join(strings.Fields(text), " ")
}

type fileMod struct {
	path string
	mod  time.Time
}

func newestFirst(paths []string) []fileMod {
	out := make([]fileMod, 0, len(paths))
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			out = append(out, fileMod{p, st.ModTime()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].mod.After(out[j].mod) })
	return out
}

// readHeadTail returns the start of a file and, if the file is larger, its
// end (from a line boundary).
func readHeadTail(path string) (head, tail []byte, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	head, err = io.ReadAll(io.LimitReader(f, sessionHeadBytes))
	if err != nil {
		return nil, nil, err
	}
	if st.Size() <= sessionHeadBytes {
		return head, nil, nil
	}
	off := st.Size() - sessionTailBytes
	if off < sessionHeadBytes {
		off = sessionHeadBytes
	}
	tail = make([]byte, st.Size()-off)
	if _, err := f.ReadAt(tail, off); err != nil && err != io.EOF {
		return head, nil, nil
	}
	if i := strings.IndexByte(string(tail), '\n'); i >= 0 {
		tail = tail[i+1:]
	}
	return head, tail, nil
}
