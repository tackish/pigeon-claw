package router

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"
)

func TestCollectFilesTakesTheOutboxAndNewImagesTheReplyNames(t *testing.T) {
	dir := t.TempDir()
	outbox := filepath.Join(dir, "outbox")
	os.MkdirAll(outbox, 0755)
	os.WriteFile(filepath.Join(outbox, "b.png"), []byte("x"), 0644)
	os.WriteFile(filepath.Join(outbox, "a.txt"), []byte("x"), 0644)
	os.WriteFile(filepath.Join(outbox, ".partial"), []byte("x"), 0644)

	start := time.Now()
	fresh := filepath.Join(dir, "shot.png")
	os.WriteFile(fresh, []byte("x"), 0644)
	stale := filepath.Join(dir, "old.png")
	os.WriteFile(stale, []byte("x"), 0644)
	old := start.Add(-time.Hour)
	os.Chtimes(stale, old, old)

	reply := "Saved the screen to " + fresh + ". An older one is at `" + stale + "`, and /nope/missing.png."
	got := collectFiles(outbox, reply, start)
	want := []string{filepath.Join(outbox, "a.txt"), filepath.Join(outbox, "b.png"), fresh}
	if len(got) != len(want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("files = %v, want %v", got, want)
		}
	}
}

// Text an agent writes mid-run brings the images it names, so they can go
// out with it.
func TestFilesForMidRunText(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	r, _ := newTestRouter(t, newFakeAgent("claude-cli"))
	start := time.Now()
	shot := filepath.Join(t.TempDir(), "zoom.png")
	os.WriteFile(shot, []byte("png"), 0o644)
	got := r.FilesFor("ch", "Zoomed out:\n- `"+shot+"`: in front of the inn", start)
	if len(got) != 1 || got[0] != shot {
		t.Fatalf("got %v", got)
	}
}

func TestImagePathPatternFindsWindowsPaths(t *testing.T) {
	reply := "saved shot (`C:\\Users\\me\\shot.png`) and see D:/pics/b.JPG; also ~/a.gif"
	find := func(windows bool) (paths []string) {
		for _, m := range regexp.MustCompile(imagePathPattern(windows)).FindAllStringSubmatch(reply, -1) {
			paths = append(paths, m[1])
		}
		return paths
	}
	if got, want := find(true), []string{`C:\Users\me\shot.png`, "D:/pics/b.JPG", "~/a.gif"}; !slices.Equal(got, want) {
		t.Errorf("windows: %q, want %q", got, want)
	}
	if got, want := find(false), []string{"~/a.gif"}; !slices.Equal(got, want) {
		t.Errorf("unix: %q, want %q", got, want)
	}
}
