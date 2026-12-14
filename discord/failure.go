package discord

import (
	"errors"
	"fmt"
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/router"
)

// failureReply says who could not answer and why, in the agent's own words
// ("You've hit your usage limit … try again at …"), and offers the ways on.
// Nothing moves to another agent by itself.
func (h *Handler) failureReply(failures []router.Failure) (string, []discordgo.MessageComponent) {
	if len(failures) == 0 {
		return h.msgs.AllProvidersFailed, nil
	}
	var sb strings.Builder
	for _, f := range failures {
		fmt.Fprintf(&sb, "⚠️ **%s** 응답 실패 — %s\n", agentLabel(f.Agent), failureReason(f))
	}

	agent := failures[0].Agent
	alt := ""
	if len(failures) == 1 {
		alt = h.alternativeAgent(agent)
	}
	if alt == "" {
		sb.WriteString("-# 🔄 를 누르면 다시 시도합니다. 다른 모델로 바꾸려면 `!model`")
		return sb.String(), nil
	}
	sb.WriteString("-# 다른 에이전트로 자동으로 넘기지 않습니다. 전환하거나 인계한 뒤 🔄 를 누르면 이 메시지를 거기서 다시 실행합니다.")
	return sb.String(), []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{
			Label:    agentLabel(alt) + "로 전환만",
			Style:    discordgo.PrimaryButton,
			CustomID: switchButtonPrefix + alt,
		},
		discordgo.Button{
			Label:    agentLabel(alt) + "로 인계",
			Style:    discordgo.SecondaryButton,
			CustomID: handoffButtonPrefix + alt,
		},
	}}}
}

// failureReason is the error without the wrapping that only repeats the
// agent's name, on one line.
func failureReason(f router.Failure) string {
	err := f.Err
	if err == nil {
		return "알 수 없는 오류"
	}
	if inner := errors.Unwrap(err); inner != nil && strings.HasPrefix(err.Error(), f.Agent+": ") {
		err = inner
	}
	text := strings.TrimPrefix(err.Error(), provider.ErrRunFailed.Error()+": ")
	return truncate(strings.Join(strings.Fields(text), " "), 500)
}
