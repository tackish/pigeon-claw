package discord

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestImageBatch(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.png"), filepath.Join(dir, "b.png")
	os.WriteFile(a, []byte("a"), 0600)
	os.WriteFile(b, []byte("b"), 0600)

	batch := newImageBatch()
	if full, schedule := batch.add(a); full || !schedule {
		t.Fatal("the first picture schedules a post")
	}
	if _, schedule := batch.add(b); schedule {
		t.Fatal("one scheduled post is enough")
	}
	batch.add(a) // opened again before posting
	if got := batch.take(); len(got) != 2 {
		t.Fatalf("take = %v", got)
	}
	if !batch.wasShown(a) {
		t.Fatal("a posted picture is shown")
	}
	if _, schedule := batch.add(a); schedule {
		t.Fatal("an unchanged picture is not posted again")
	}

	// Rewritten under the same name: a new picture.
	os.WriteFile(a, []byte("a, redrawn"), 0600)
	os.Chtimes(a, time.Now().Add(time.Second), time.Now().Add(time.Second))
	if batch.wasShown(a) {
		t.Fatal("a changed picture is not the one shown")
	}
	if _, schedule := batch.add(a); !schedule {
		t.Fatal("a changed picture is posted")
	}
	if _, schedule := batch.add(filepath.Join(dir, "missing.png")); schedule {
		t.Fatal("a missing file is skipped")
	}
}

func TestImageBatchFillsAMessage(t *testing.T) {
	dir := t.TempDir()
	batch := newImageBatch()
	var full bool
	for i := 0; i < maxFilesPerMessage; i++ {
		p := filepath.Join(dir, string(rune('a'+i))+".png")
		os.WriteFile(p, []byte{byte(i)}, 0600)
		full, _ = batch.add(p)
	}
	if !full {
		t.Fatal("a full message goes at once")
	}
}

func TestImageCaption(t *testing.T) {
	if got := imageCaption([]string{"/x/a.png", "/y/b.png"}); got != "-# 👀 a.png, b.png" {
		t.Fatalf("caption = %q", got)
	}
}
