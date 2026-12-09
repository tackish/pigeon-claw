package router

import (
	"context"
	"fmt"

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
		return nil, fmt.Errorf("%s는 세션 압축을 지원하지 않습니다", agent)
	}
	native, ok := r.sessions.GetOrCreate(channelID).NativeSession(agent)
	if !ok || native.ID == "" {
		return nil, fmt.Errorf("이 채널에는 아직 %s 세션이 없습니다", agent)
	}
	res, err := c.Compact(ctx, native.ID)
	if err != nil {
		return nil, err
	}
	return &CompactResult{Agent: agent, CompactResult: res}, nil
}
