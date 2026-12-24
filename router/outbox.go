package router

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

// OutboxDir is where a channel's agents put files to show in the chat
// ($PIGEON_OUTBOX). The handler posts and then removes what is there.
func (r *Router) OutboxDir(channelID string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".pigeon-claw", "outbox", channelID)
}

// FilesFor lists the files to post with text an agent wrote mid-run, the
// same way a reply's are found: the outbox, and images the text names that
// were made since the run started.
func (r *Router) FilesFor(channelID, text string, since time.Time) []string {
	return collectFiles(r.OutboxDir(channelID), text, since)
}

// imagePathRe finds image paths in a reply ("/tmp/shot.png", "~/a.jpg",
// and on Windows "C:\shots\a.png").
var imagePathRe = regexp.MustCompile(imagePathPattern(runtime.GOOS == "windows"))

func imagePathPattern(windows bool) string {
	start := "~|/"
	if windows {
		start += "|[a-z]:[\\\\/]"
	}
	return "(?i)(?:^|[\\s(\\[`'\"])((?:" + start + ")[^\\s`'\"()\\[\\]<>]*\\.(?:png|jpe?g|gif|webp))"
}

// collectFiles lists the files to post with a reply: everything in the
// outbox, plus images the reply names that this run created or changed.
// The second covers sessions that don't know about the outbox — a
// session picked from the !model menu keeps its own prompt.
func collectFiles(outbox, reply string, since time.Time) []string {
	seen := map[string]bool{}
	var files []string
	add := func(p string) {
		if p = filepath.Clean(p); !seen[p] {
			seen[p] = true
			files = append(files, p)
		}
	}

	if entries, err := os.ReadDir(outbox); err == nil {
		var names []string
		for _, e := range entries {
			if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		for _, n := range names {
			add(filepath.Join(outbox, n))
		}
	}

	home, _ := os.UserHomeDir()
	for _, m := range imagePathRe.FindAllStringSubmatch(reply, -1) {
		p := strings.TrimRight(m[1], ".,;:!?")
		if strings.HasPrefix(p, "~") {
			p = filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
		st, err := os.Stat(p)
		if err != nil || st.IsDir() || st.ModTime().Before(since.Add(-2*time.Second)) {
			continue
		}
		add(p)
	}
	return files
}
