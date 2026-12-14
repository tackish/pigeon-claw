package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// agy keeps its conversation index in a SQLite file and each conversation's
// transcript as JSON lines. The index is the only place that records the
// folder; it is read with the sqlite3 command (part of macOS), read-only.

// conversationIDRe is the shape of a conversation ID. IDs go into a query
// and a path, so nothing else is let through.
var conversationIDRe = regexp.MustCompile(`^[0-9a-fA-F-]{8,64}$`)

type antigravityRow struct {
	ID         string `json:"conversation_id"`
	Title      string `json:"title"`
	Preview    string `json:"preview"`
	Modified   string `json:"last_modified_time"`
	Workspaces string `json:"workspace_uris"` // JSON list of file:// URIs
}

func antigravityRows(dir, where string) ([]antigravityRow, error) {
	db := filepath.Join(dir, "conversation_summaries.db")
	if _, err := os.Stat(db); err != nil {
		if os.IsNotExist(err) {
			return nil, nil // agy has not been used yet
		}
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	uri := (&url.URL{Scheme: "file", Path: db, RawQuery: "mode=ro"}).String()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, findBin("sqlite3", "/usr/bin/sqlite3"), "-json", uri,
		"SELECT conversation_id, title, preview, last_modified_time, workspace_uris FROM conversation_summaries WHERE "+
			where+" ORDER BY last_modified_time DESC LIMIT 500")
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("reading agy conversations: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if len(bytes.TrimSpace(out)) == 0 {
		return nil, nil
	}
	var rows []antigravityRow
	if err := json.Unmarshal(out, &rows); err != nil {
		return nil, fmt.Errorf("reading agy conversations: %w", err)
	}
	return rows, nil
}

// cwd is the conversation's first workspace folder.
func (r antigravityRow) cwd() string {
	var uris []string
	if json.Unmarshal([]byte(r.Workspaces), &uris) != nil || len(uris) == 0 {
		return ""
	}
	u, err := url.Parse(uris[0])
	if err != nil || u.Scheme != "file" {
		return ""
	}
	return u.Path
}

// ListSessions lists Antigravity conversations on this machine, newest first.
func (a *AntigravityCLI) ListSessions(limit int) ([]SessionInfo, error) {
	return listAntigravitySessions(antigravityDir(), limit)
}

func listAntigravitySessions(dir string, limit int) ([]SessionInfo, error) {
	rows, err := antigravityRows(dir, "parent_conversation_id = ''") // not sub-agents'
	if err != nil {
		return nil, err
	}
	var out []SessionInfo
	for _, r := range rows {
		if len(out) >= limit {
			break
		}
		title := r.Title
		if title == "" {
			title = antigravityFirstPrompt(dir, r.ID)
		}
		if title == "" {
			title = cleanPrompt(r.Preview)
		}
		if title == "" {
			continue // never used
		}
		updated, _ := time.Parse("2006-01-02 15:04:05.999999999-07:00", r.Modified)
		out = append(out, SessionInfo{ID: r.ID, Title: title, Cwd: r.cwd(), Updated: updated})
	}
	return out, nil
}

// antigravityFirstPrompt reads what the user first asked from the
// conversation's transcript.
func antigravityFirstPrompt(dir, id string) string {
	if !conversationIDRe.MatchString(id) {
		return ""
	}
	head, _, err := readHeadTail(filepath.Join(dir, "brain", id, ".system_generated", "logs", "transcript.jsonl"))
	if err != nil {
		return ""
	}
	sc := bufio.NewScanner(bytes.NewReader(head))
	sc.Buffer(make([]byte, 64*1024), sessionHeadBytes)
	for sc.Scan() {
		var e struct {
			Type    string `json:"type"`
			Content string `json:"content"`
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Type != "USER_INPUT" {
			continue
		}
		text := e.Content
		if _, rest, ok := strings.Cut(text, "<USER_REQUEST>"); ok {
			text, _, _ = strings.Cut(rest, "</USER_REQUEST>")
		}
		if t := cleanPrompt(text); t != "" {
			return t
		}
	}
	return ""
}

// SessionDir reads the folder the conversation was started in from agy's
// index.
func (a *AntigravityCLI) SessionDir(id string) string {
	if !conversationIDRe.MatchString(id) {
		return ""
	}
	return cachedSessionDir("antigravity|"+id, func() string {
		rows, err := antigravityRows(antigravityDir(), "conversation_id = '"+id+"'")
		if err != nil || len(rows) == 0 {
			return ""
		}
		return rows[0].cwd()
	})
}
