package provider

import (
	"os"
	"testing"

	"github.com/tackish/pigeon-claw/i18n"
)

// The tests read the bot's messages in Korean; english_test.go checks
// the English default.
func TestMain(m *testing.M) {
	i18n.Set(i18n.Korean)
	os.Exit(m.Run())
}
