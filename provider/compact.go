package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// CompactResult is what a compaction did to a session's context, in
// tokens. Zero means unknown.
type CompactResult struct {
	Before, After int
}

// Compactor is an agent that can compact a saved session on request: the
// conversation so far is replaced by a summary, so every later call sends
// less. The session file keeps the full history.
type Compactor interface {
	Compact(ctx context.Context, sessionID string) (CompactResult, error)
}

// Compact runs Claude Code's /compact on the session, in the folder the
// session belongs to (Claude files sessions by folder).
func (c *ClaudeCLI) Compact(ctx context.Context, sessionID string) (CompactResult, error) {
	cmd := exec.CommandContext(ctx, findClaudeBin(), "-p", "/compact", "--resume", sessionID, "--output-format", "json")
	cmd.Dir = workDir(c.SessionDir(sessionID))
	cmd.Env = agentEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return CompactResult{}, fmt.Errorf("claude /compact: %w: %s", err, firstLine(stderr.String()))
	}
	var res struct {
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
	}
	if json.Unmarshal(out, &res) == nil && res.IsError {
		return CompactResult{}, fmt.Errorf("claude /compact: %s", res.Result)
	}
	home, _ := os.UserHomeDir()
	matches, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", sessionID+".jsonl"))
	if len(matches) == 0 {
		return CompactResult{}, nil
	}
	var meta struct {
		CompactMetadata struct {
			PreTokens  int `json:"preTokens"`
			PostTokens int `json:"postTokens"`
		} `json:"compactMetadata"`
	}
	for _, line := range tailLines(matches[0], 4<<20) {
		if strings.Contains(line, `"compact_boundary"`) {
			json.Unmarshal([]byte(line), &meta)
		}
	}
	return CompactResult{Before: meta.CompactMetadata.PreTokens, After: meta.CompactMetadata.PostTokens}, nil
}

// Compact compacts the Codex thread in the app server. A thread with a
// run going is left alone — compacting mid-turn would cut the agent off.
func (c *CodexCLI) Compact(ctx context.Context, sessionID string) (CompactResult, error) {
	srv := c.appServer()
	if err := srv.ensure(ctx); err != nil {
		return CompactResult{}, err
	}
	if srv.run(sessionID) != nil {
		return CompactResult{}, fmt.Errorf("%w: a request is running on this session", ErrSessionBusy)
	}
	before := codexContextTokens(sessionID)
	q := newNoteQueue()
	srv.watch(sessionID, q)
	defer func() {
		srv.unwatch(sessionID)
		uctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		srv.call(uctx, "thread/unsubscribe", map[string]any{"threadId": sessionID})
		cancel()
	}()
	if _, err := srv.call(ctx, "thread/resume", map[string]any{"threadId": sessionID, "excludeTurns": true}); err != nil {
		if strings.Contains(err.Error(), "active writer") {
			return CompactResult{}, fmt.Errorf("%w: %v", ErrSessionBusy, err)
		}
		return CompactResult{}, err
	}
	if _, err := srv.call(ctx, "thread/compact/start", map[string]any{"threadId": sessionID}); err != nil {
		return CompactResult{}, err
	}
	timeout := time.After(10 * time.Minute)
	for {
		select {
		case <-ctx.Done():
			return CompactResult{}, ctx.Err()
		case <-timeout:
			return CompactResult{}, fmt.Errorf("codex compaction did not finish")
		case <-q.ready:
			for _, n := range q.drain() {
				switch n.Method {
				case "pigeon/disconnected":
					return CompactResult{}, fmt.Errorf("%w: codex app server connection lost", ErrRunFailed)
				case "turn/completed":
					var p struct {
						Turn struct {
							Status string `json:"status"`
							Error  *struct {
								Message string `json:"message"`
							} `json:"error"`
						} `json:"turn"`
					}
					json.Unmarshal(n.Params, &p)
					if p.Turn.Status == "failed" && p.Turn.Error != nil {
						return CompactResult{}, fmt.Errorf("codex compaction: %s", p.Turn.Error.Message)
					}
					return CompactResult{Before: before}, nil
				}
			}
		}
	}
}

// codexContextTokens is how big the thread's context was at its last model
// call, from the session file's last token count.
func codexContextTokens(threadID string) int {
	home, _ := os.UserHomeDir()
	matches, _ := filepath.Glob(filepath.Join(home, ".codex", "sessions", "*", "*", "*", "rollout-*-"+threadID+".jsonl"))
	if len(matches) == 0 {
		return 0
	}
	tokens := 0
	for _, line := range tailLines(matches[0], 4<<20) {
		if !strings.Contains(line, `"token_count"`) {
			continue
		}
		var r struct {
			Payload struct {
				Info *struct {
					Last struct {
						InputTokens int `json:"input_tokens"`
					} `json:"last_token_usage"`
				} `json:"info"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &r) == nil && r.Payload.Info != nil {
			tokens = r.Payload.Info.Last.InputTokens
		}
	}
	return tokens
}

// tailLines returns the whole lines in the last n bytes of a file —
// session files grow to tens of megabytes; what is wanted is at the end.
func tailLines(path string, n int64) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil
	}
	start := st.Size() - n
	if start < 0 {
		start = 0
	}
	f.Seek(start, io.SeekStart)
	// No line length limit: a line with a picture in it runs to megabytes,
	// and a reader that stops at one never sees the lines after it.
	r := bufio.NewReaderSize(f, 1<<20)
	var lines []string
	first := start > 0
	for {
		raw, err := r.ReadBytes('\n')
		if len(raw) > 0 {
			if first { // likely a partial line
				first = false
			} else if line := strings.TrimRight(string(raw), "\r\n"); line != "" {
				lines = append(lines, line)
			}
		}
		if err != nil {
			return lines
		}
	}
}
