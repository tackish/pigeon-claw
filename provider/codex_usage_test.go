package provider

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeCodex writes a stand-in codex whose app-server runs script.
func fakeCodex(t *testing.T, script string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script), 0755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestAskCodexLimits(t *testing.T) {
	// It answers in turn, with a notification in between, and keeps serving.
	bin := fakeCodex(t, `
read init
echo '{"id":1,"result":{"userAgent":"x"}}'
read initialized
read ask
case "$ask" in *account/rateLimits/read*) ;; *) exit 1 ;; esac
echo '{"method":"some/notification","params":{}}'
echo '{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":12,"windowDurationMins":10080,"resetsAt":1900000000},"secondary":{"usedPercent":34,"windowDurationMins":300,"resetsAt":null}}}}'
exec sleep 60
`)
	start := time.Now()
	got, err := askCodexLimits(context.Background(), bin)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Window != "5h" || got[0].UsedPercent != 34 || !got[0].ResetsAt.IsZero() ||
		got[1].Window != "7d" || got[1].UsedPercent != 12 || got[1].ResetsAt.Unix() != 1900000000 {
		t.Errorf("limits = %+v", got)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v: the server was not stopped", d)
	}
}

func TestAskCodexLimitsFailures(t *testing.T) {
	for name, script := range map[string]string{
		"exits at once":     "exit 1\n",
		"refuses":           "read init\necho '{\"id\":1,\"result\":{}}'\nread a\nread b\necho '{\"id\":2,\"error\":{\"code\":-1,\"message\":\"not logged in\"}}'\n",
		"reports no window": "read init\necho '{\"id\":1,\"result\":{}}'\nread a\nread b\necho '{\"id\":2,\"result\":{\"rateLimits\":{}}}'\n",
	} {
		if got, err := askCodexLimits(context.Background(), fakeCodex(t, script)); err == nil {
			t.Errorf("%s: got %+v, want an error", name, got)
		}
	}
}
