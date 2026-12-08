package provider

import (
	"os"
	"path/filepath"
	"sync"
)

// SessionLocator finds the folder a saved session was started in — the
// repo it works on, as recorded in the session's own file. A resumed
// session runs there; pigeon-claw does not choose a folder for it.
type SessionLocator interface {
	SessionDir(id string) string
}

// sessionDirs caches found folders by "agent|id": where a session started
// never changes.
var sessionDirs sync.Map

func cachedSessionDir(key string, find func() string) string {
	if v, ok := sessionDirs.Load(key); ok {
		return v.(string)
	}
	dir := find()
	if dir != "" {
		sessionDirs.Store(key, dir)
	}
	return dir
}

// SessionDir reads the first working directory recorded in the Claude
// session's file.
func (c *ClaudeCLI) SessionDir(id string) string {
	if id == "" {
		return ""
	}
	return cachedSessionDir("claude|"+id, func() string {
		home, _ := os.UserHomeDir()
		matches, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", id+".jsonl"))
		if len(matches) == 0 {
			return ""
		}
		info, _ := readClaudeSession(matches[0])
		return info.Cwd
	})
}

// SessionDir reads the working directory in the Codex session's metadata.
func (c *CodexCLI) SessionDir(id string) string {
	if id == "" {
		return ""
	}
	return cachedSessionDir("codex|"+id, func() string {
		home, _ := os.UserHomeDir()
		matches, _ := filepath.Glob(filepath.Join(home, ".codex", "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl"))
		if len(matches) == 0 {
			return ""
		}
		info, _ := readCodexSession(matches[0])
		return info.Cwd
	})
}
