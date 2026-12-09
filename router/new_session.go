package router

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/session"
)

// sessionsRootName is the folder in the home directory where sessions
// started with !new work, one subfolder per agent.
const sessionsRootName = "pigeon-claw-sessions"

func sessionsRoot() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, sessionsRootName)
}

// agentFolder is the agent's folder under the sessions root:
// ~/pigeon-claw-sessions/claude for claude-cli.
func agentFolder(agent string) string {
	return filepath.Join(sessionsRoot(), strings.TrimSuffix(agent, "-cli"))
}

// inSessionsRoot reports whether dir is one of the agents' folders.
func inSessionsRoot(dir string) bool {
	return dir != "" && filepath.Dir(filepath.Clean(dir)) == sessionsRoot()
}

// NewSession starts the channel over on a new session of agent ("" = the
// channel's current agent), working in that agent's folder under
// ~/pigeon-claw-sessions. The conversation so far is cleared, as with
// !reset. Returns the agent and the folder.
func (r *Router) NewSession(channelID, agent string) (string, string, error) {
	if agent == "" {
		agent = r.AgentFor(channelID)
	}
	known := false
	for _, p := range r.providers {
		if _, ok := p.(provider.SessionAware); ok && p.Name() == agent {
			known = true
		}
	}
	if !known {
		return "", "", fmt.Errorf("%s 에이전트가 없습니다", agent)
	}
	dir := agentFolder(agent)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	r.sessions.Reset(channelID)
	sess := r.sessions.GetOrCreate(channelID)
	sess.SetAgentModel(agent, "", false)
	sess.MarkSwitched(agent) // settled: a new session, not one to pick
	sess.SetLastDir(dir)
	return agent, dir, nil
}

// StartDir is the folder a new session of agent starts in on this channel:
// where the channel last worked — or, for a channel working under
// ~/pigeon-claw-sessions, the agent's own folder there.
func (r *Router) StartDir(channelID, agent string) string {
	return startDir(r.sessions.GetOrCreate(channelID), agent)
}

func startDir(sess *session.Session, agent string) string {
	dir := sess.GetLastDir()
	if agent != "" && inSessionsRoot(dir) {
		folder := agentFolder(agent)
		os.MkdirAll(folder, 0o755)
		return folder
	}
	return dir
}
