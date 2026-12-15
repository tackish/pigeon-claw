package discord

import (
	"log/slog"
	"strings"

	"github.com/tackish/pigeon-claw/config"
	"github.com/tackish/pigeon-claw/i18n"
)

// setLanguage answers !language: with no argument it says which language
// the bot's messages are in and which it offers; with one it switches to
// it and saves that in the config, so a restart keeps it.
func (h *Handler) setLanguage(arg string) string {
	var choices []string
	for _, l := range i18n.Languages {
		choices = append(choices, "`!language "+l.Code+"` ("+l.Name+")")
	}
	if arg == "" {
		return i18n.F("Bot messages are in **%s**. Change with %s. Agents answer in the language you write in.",
			i18n.Name(i18n.Current()), strings.Join(choices, ", "))
	}
	code, ok := i18n.Parse(arg)
	if !ok {
		return i18n.F("⚠️ No language `%s`. Choose %s.", arg, strings.Join(choices, ", "))
	}
	i18n.Set(code)
	slog.Info("bot language changed", "language", code)
	text := i18n.F("Bot messages are now in **%s**.", i18n.Name(code))
	if err := config.SetValue(config.Path(), config.LanguageKey, code); err != nil {
		slog.Warn("failed to save the language", "error", err)
		text += "\n-# " + i18n.T("⚠️ Not saved to the config file, so a restart undoes it: ") + err.Error()
	}
	return text
}
