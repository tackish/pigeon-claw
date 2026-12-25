package discord

import (
	"strings"

	"github.com/tackish/pigeon-claw/i18n"
)

// helpRows are the commands !help lists, with what each does.
var helpRows = [][2]string{
	{"`!model`", "Pick this channel's agent, model, effort and session from a menu, or start a new session (another agent does not get the conversation)"},
	{"`!handoff [model]`", "The current agent writes a handoff note and hands over to that model (no model: pick from a list)"},
	{"`!reset`", "Start this channel's session over"},
	{"`!cancel`", "Cancel the running request and the queue (`!cancel all`: Codex sub-agents too)"},
	{"`!compact`", "Compact the current agent's session into a summary, so later requests use fewer tokens"},
	{"`!status`", "Agent and model, what is running and queued, the last error"},
	{"`!usage`", "Re-read every agent's usage now (it also shows in the channel topic and under replies)"},
	{"`!usage warn on/off`", "Turn the 80/90/95% usage warnings on or off"},
	{"`!channels`", "List the channels this bot answers in"},
	{"`!channel add <channel> [mention]`", "Answer in another channel too (`remove` to drop it; no restart)"},
	{"`!language [en|ko]`", "The language of the bot's own messages (agents answer in the language you write in)"},
	{"`!update`", "Update to the latest release and restart"},
}

// helpText is what !help posts, in the current language.
func helpText() string {
	var sb strings.Builder
	sb.WriteString(i18n.T("**pigeon-claw commands**") + "\n")
	sb.WriteString("| " + i18n.T("Command") + " | " + i18n.T("What it does") + " |\n|---|---|\n")
	for _, r := range helpRows {
		sb.WriteString("| " + r[0] + " | " + i18n.T(r[1]) + " |\n")
	}
	return sb.String()
}
