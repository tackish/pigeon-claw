package discord

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

func userMsg(ch, id, content string) *discordgo.MessageCreate {
	return &discordgo.MessageCreate{Message: &discordgo.Message{
		ID: id, ChannelID: ch, Content: content, Author: &discordgo.User{ID: "u1"},
	}}
}

// A shutdown saves the request being worked on and everything queued
// behind it, in order, and cancels the run.
func TestShutdownSavesInterruptedRequests(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h := &Handler{}
	h.running.Store("ch", userMsg("ch", "m1", "long job"))
	q := h.queueFor("ch")
	q.admit(userMsg("ch", "m1", "long job"))
	q.admit(userMsg("ch", "m2", "follow-up"))
	cancelled := false
	h.cancelFuncs.Store("ch", context.CancelFunc(func() { cancelled = true }))

	os.MkdirAll(filepath.Dir(interruptedPath()), 0755)
	h.Shutdown()

	if !cancelled {
		t.Fatal("the running request must be cancelled")
	}
	data, err := os.ReadFile(interruptedPath())
	if err != nil {
		t.Fatal(err)
	}
	var saved []interrupted
	json.Unmarshal(data, &saved)
	if len(saved) != 2 || !saved[0].Running || saved[0].MessageID != "m1" || saved[1].Running || saved[1].Content != "follow-up" {
		t.Fatalf("saved = %+v", saved)
	}
	if q.depth() != 0 {
		t.Fatal("the queue must be emptied")
	}
}

func TestResumeNoteCarriesTheRequest(t *testing.T) {
	note := resumeNote("run the experiments")
	if !strings.Contains(note, "run the experiments") || !strings.Contains(note, "이어서") {
		t.Fatalf("note = %q", note)
	}
}

// A shutdown with nothing running must not throw away what an earlier
// shutdown saved and no start has picked up yet; one with work adds to it.
func TestShutdownKeepsUnreadSaves(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	os.MkdirAll(filepath.Dir(interruptedPath()), 0755)
	os.WriteFile(interruptedPath(), []byte(`[{"channel":"ch","message":"m0","content":"earlier","running":true}]`), 0600)

	(&Handler{}).Shutdown()
	if _, err := os.Stat(interruptedPath()); err != nil {
		t.Fatal("an idle shutdown removed the saved requests")
	}

	h := &Handler{}
	h.running.Store("ch", userMsg("ch", "m1", "now"))
	h.Shutdown()
	data, _ := os.ReadFile(interruptedPath())
	var saved []interrupted
	json.Unmarshal(data, &saved)
	if len(saved) != 2 || saved[0].MessageID != "m0" || saved[1].MessageID != "m1" {
		t.Fatalf("saved = %+v", saved)
	}
}

func TestResumeNoteIsNotNested(t *testing.T) {
	once := resumeNote("run the experiments")
	if resumeNote(once) != once {
		t.Fatal("a request interrupted twice must not be wrapped twice")
	}
}
