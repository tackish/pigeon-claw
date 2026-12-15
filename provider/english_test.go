package provider

import (
	"testing"

	"github.com/tackish/pigeon-claw/i18n"
)

// English puts the verb first; Korean after the target.
func TestStepTextFollowsTheLanguage(t *testing.T) {
	st := Step{Icon: "📄", Target: "main.go", Verb: VerbRead}
	i18n.Set(i18n.English)
	defer i18n.Set(i18n.Korean)
	if got := st.Text(2); got != "📄 Read main.go and 2 more" {
		t.Fatalf("English: %q", got)
	}
	i18n.Set(i18n.Korean)
	if got := st.Text(2); got != "📄 main.go 외 2개 확인" {
		t.Fatalf("Korean: %q", got)
	}
	for v, phrase := range verbPhrases {
		if i18n.T(phrase) == phrase {
			t.Errorf("verb %s has no Korean phrase", v)
		}
	}
}
