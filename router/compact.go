package router

import (
	"context"
	"errors"

	"github.com/tackish/pigeon-claw/i18n"
	"github.com/tackish/pigeon-claw/provider"
)

// CompactResult reports a compaction of the channel's agent session.
type CompactResult struct {
	Agent string
	provider.CompactResult
}

// Compact compacts the session of the channel's current agent: the agent
// summarizes the conversation so far and carries on from the summary, so
// every later request sends less.
func (r *Router) Compact(ctx context.Context, channelID string) (*CompactResult, error) {
	agent := r.AgentFor(channelID)
	var c provider.Compactor
	for _, p := range r.providers {
		if p.Name() == agent {
			c, _ = p.(provider.Compactor)
		}
	}
	if c == nil {
		return nil, errors.New(i18n.F("%s cannot compact its session", agent))
	}
	native, ok := r.sessions.GetOrCreate(channelID).NativeSession(agent)
	if !ok || native.ID == "" {
		return nil, errors.New(i18n.F("this channel has no %s session yet", agent))
	}
	res, err := c.Compact(ctx, native.ID)
	if err != nil {
		return nil, err
	}
	return &CompactResult{Agent: agent, CompactResult: res}, nil
}
