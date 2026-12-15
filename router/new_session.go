package router

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/session"
)

// sessionsRootName is the folder in the home directory where older
// versions started sessions in their agent's own folder, one per agent.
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

// AgentFolder is the agent's own folder under ~/pigeon-claw-sessions.
func (r *Router) AgentFolder(agent string) string { return agentFolder(agent) }

// inSessionsRoot reports whether dir is one of the agents' folders.
func inSessionsRoot(dir string) bool {
	return dir != "" && filepath.Dir(filepath.Clean(dir)) == sessionsRoot()
}

// NewSession points the channel at agent on a new session working in dir,
// which is made if missing. The other agents' sessions in the channel stay.
func (r *Router) NewSession(channelID, agent, dir string) error {
	return r.NewNamedSession(channelID, agent, dir, "")
}

// NewNamedSession is NewSession with the name the session goes by in the
// agent's own session list ("" leaves it to the agent).
func (r *Router) NewNamedSession(channelID, agent, dir, name string) error {
	known := false
	for _, p := range r.providers {
		if _, ok := p.(provider.SessionAware); ok && p.Name() == agent {
			known = true
		}
	}
	if !known {
		return fmt.Errorf("%s 에이전트가 없습니다", agent)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	sess := r.sessions.GetOrCreate(channelID)
	sess.SetAgentModel(agent, "", false)
	sess.StartOverNamed(agent, name)
	sess.SetLastDir(dir)
	return nil
}

// StartDir is the folder a new session of agent starts in on this channel:
// where the channel last worked — a session's own folder included, so an
// agent switched to there sees the same files. Only a channel left in one
// of the agents' folders themselves (as older versions did) moves to the
// new agent's.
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
