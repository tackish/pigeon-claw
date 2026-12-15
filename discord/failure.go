package discord

import (
	"errors"
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/i18n"
	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/router"
)

// failureReply says who could not answer and why, in the agent's own words
// ("You've hit your usage limit … try again at …"), and offers the ways on.
// Nothing moves to another agent by itself.
func (h *Handler) failureReply(failures []router.Failure) (string, []discordgo.MessageComponent) {
	if len(failures) == 0 {
		return i18n.T("The agent did not answer. Press 🔄 to try again."), nil
	}
	var sb strings.Builder
	for _, f := range failures {
		sb.WriteString(i18n.F("⚠️ **%s** did not answer — %s", agentLabel(f.Agent), failureReason(f)) + "\n")
	}

	agent := failures[0].Agent
	alt := ""
	if len(failures) == 1 {
		alt = h.alternativeAgent(agent)
	}
	if alt == "" {
		sb.WriteString("-# " + i18n.T("Press 🔄 to try again. To change the model, `!model`"))
		return sb.String(), nil
	}
	sb.WriteString("-# " + i18n.T("Nothing moves to another agent by itself. Switch or hand over, then press 🔄 to run this message there."))
	return sb.String(), []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{
			Label:    i18n.F("Just switch to %s", agentLabel(alt)),
			Style:    discordgo.PrimaryButton,
			CustomID: switchButtonPrefix + alt,
		},
		discordgo.Button{
			Label:    i18n.F("Hand over to %s", agentLabel(alt)),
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
		return i18n.T("unknown error")
	}
	if inner := errors.Unwrap(err); inner != nil && strings.HasPrefix(err.Error(), f.Agent+": ") {
		err = inner
	}
	text := strings.TrimPrefix(err.Error(), provider.ErrRunFailed.Error()+": ")
	return truncate(strings.Join(strings.Fields(text), " "), 500)
}
