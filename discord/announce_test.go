package discord

import (
	"strings"
	"testing"
	"time"
)

func TestStartNoticeShowsTheVersion(t *testing.T) {
	if got := startNotice("0.0.68", "0.0.68"); !strings.Contains(got, "**v0.0.68**") || strings.Contains(got, "업데이트") {
		t.Fatalf("same version: %q", got)
	}
	if got := startNotice("0.0.67", "0.0.68"); !strings.Contains(got, "**v0.0.68**") || !strings.Contains(got, "v0.0.67 → v0.0.68") {
		t.Fatalf("updated: %q", got)
	}
	if got := startNotice("", "0.0.68"); strings.Contains(got, "업데이트") {
		t.Fatalf("first start: %q", got)
	}
	if got := startNotice("0.0.68", "dev"); !strings.Contains(got, "**dev**") {
		t.Fatalf("local build: %q", got)
	}
}

// A bot that keeps crashing and being restarted must not flood its channels.
func TestShouldAnnounce(t *testing.T) {
	now := time.Now()
	cases := []struct {
		prev, cur string
		last      time.Time
		want      bool
	}{
		{"0.0.68", "0.0.68", now.Add(-10 * time.Second), false},
		{"0.0.68", "0.0.68", now.Add(-2 * time.Minute), true},
		{"0.0.67", "0.0.68", now.Add(-10 * time.Second), true},
		{"", "0.0.68", time.Time{}, true},
	}
	for _, c := range cases {
		if got := shouldAnnounce(c.prev, c.cur, c.last, now); got != c.want {
			t.Errorf("shouldAnnounce(%q, %q, %v) = %v", c.prev, c.cur, now.Sub(c.last), got)
		}
	}
}
