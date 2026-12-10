package discord

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The agent's app shows a picture the moment the agent opens it; the bot
// only posted the pictures an answer named. Now every picture the agent
// opens is posted as it goes. Pictures opened close together go out in one
// message, and a picture already shown is not posted again unless it
// changed.

// imageBatchWait is how long after the last picture opened the bot waits
// for more before posting them together.
const imageBatchWait = 3 * time.Second

// imageFlushStatus is queued, after imageBatchWait, to post what gathered.
const imageFlushStatus = "\x00images"

// fileKey identifies a file's current content: a picture rewritten under
// the same name is a new picture.
func fileKey(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%s|%d|%d", path, st.ModTime().UnixNano(), st.Size())
}

// imageBatch gathers the pictures a run opens until they are posted.
type imageBatch struct {
	mu      sync.Mutex
	shown   map[string]bool // fileKey of pictures already posted
	pending []string
	keys    []string
	timer   bool // a flush is scheduled
}

func newImageBatch() *imageBatch { return &imageBatch{shown: map[string]bool{}} }

// add takes a picture the agent opened. It reports whether the batch is
// full and should go now, and whether a flush needs scheduling.
func (b *imageBatch) add(path string) (full, schedule bool) {
	key := fileKey(path)
	if key == "" {
		return false, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.shown[key] {
		return false, false
	}
	for _, k := range b.keys {
		if k == key {
			return false, false
		}
	}
	b.pending = append(b.pending, path)
	b.keys = append(b.keys, key)
	if len(b.pending) >= maxFilesPerMessage {
		return true, false
	}
	if !b.timer {
		b.timer = true
		return false, true
	}
	return false, false
}

// take returns the pictures to post now and marks them shown.
func (b *imageBatch) take() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	paths := b.pending
	for _, k := range b.keys {
		b.shown[k] = true
	}
	b.pending, b.keys, b.timer = nil, nil, false
	return paths
}

// wasShown reports whether path, as it is now, has been posted.
func (b *imageBatch) wasShown(path string) bool {
	key := fileKey(path)
	b.mu.Lock()
	defer b.mu.Unlock()
	return key != "" && b.shown[key]
}

// imageCaption names the pictures posted together.
func imageCaption(paths []string) string {
	names := make([]string, 0, len(paths))
	for _, p := range paths {
		names = append(names, filepath.Base(p))
	}
	return "-# 👀 " + strings.Join(names, ", ")
}
