package discord

import (
	"strings"
	"testing"
	"time"

	"github.com/tackish/pigeon-claw/i18n"
	"github.com/tackish/pigeon-claw/router"
)

// inEnglish runs f with the bot's messages in English, the default.
func inEnglish(t *testing.T, f func()) {
	t.Helper()
	i18n.Set(i18n.English)
	defer i18n.Set(i18n.Korean)
	f()
}

func TestBotMessagesDefaultToEnglish(t *testing.T) {
	inEnglish(t, func() {
		if got := requestHead(&router.HandleResult{}, time.Second, true); !strings.HasPrefix(got, "✅ Done") {
			t.Fatalf("summary head = %q", got)
		}
		if help := helpText(); !strings.Contains(help, "**pigeon-claw commands**") || !strings.Contains(help, "`!language [en|ko]`") {
			t.Fatalf("help = %q", help)
		}
	})
}

// Messages kept in tables are translated where they are shown; each needs
// a Korean entry all the same.
func TestTabledMessagesHaveKorean(t *testing.T) {
	var msgs []string
	for _, r := range helpRows {
		msgs = append(msgs, r[1])
	}
	for _, m := range removedCommands {
		msgs = append(msgs, m)
	}
	for _, c := range claudeCLIModels {
		msgs = append(msgs, c.Desc)
	}
	for _, hint := range effortHints {
		msgs = append(msgs, hint)
	}
	msgs = append(msgs, channelUsage)
	for _, m := range msgs {
		if i18n.T(m) == m {
			t.Errorf("no Korean for %q", m)
		}
	}
}

func TestLanguageCommand(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // the setting is saved to a throwaway config
	defer i18n.Set(i18n.Korean)
	h := &Handler{}
	if got := h.setLanguage("en"); !strings.Contains(got, "Bot messages are now in **English**") {
		t.Fatalf("switching to English: %q", got)
	}
	if got := h.setLanguage(""); !strings.Contains(got, "`!language ko` (한국어)") {
		t.Fatalf("no argument should list the languages: %q", got)
	}
	if got := h.setLanguage("klingon"); !strings.Contains(got, "No language `klingon`") {
		t.Fatalf("unknown language: %q", got)
	}
	if got := h.setLanguage("한국어"); !strings.Contains(got, "이제 봇 메시지는 **한국어**로 나옵니다") || i18n.Current() != i18n.Korean {
		t.Fatalf("switching to Korean: %q", got)
	}
}
