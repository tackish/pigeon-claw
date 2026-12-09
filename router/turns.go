package router

import (
	"time"

	"github.com/tackish/pigeon-claw/provider"
)

// FinishedTurn reports the answer that ended the last turn of the channel's
// agent session, when that turn ended after since and left nothing running
// (see provider.TurnReader), with the files to post with it. ok is false
// when the agent cannot tell or the turn is not over.
func (r *Router) FinishedTurn(channelID string, since time.Time) (answer string, files []string, ok bool) {
	agent := r.AgentFor(channelID)
	var tr provider.TurnReader
	for _, p := range r.providers {
		if p.Name() == agent {
			tr, _ = p.(provider.TurnReader)
		}
	}
	if tr == nil {
		return "", nil, false
	}
	native, has := r.sessions.GetOrCreate(channelID).NativeSession(agent)
	if !has || native.ID == "" {
		return "", nil, false
	}
	answer, ok = tr.FinishedTurn(native.ID, since)
	if !ok {
		return "", nil, false
	}
	return answer, r.FilesFor(channelID, answer, since), true
}
