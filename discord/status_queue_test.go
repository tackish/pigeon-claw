package discord

import (
	"strings"
	"testing"
	"time"
)

// The agent's reading loop pushes while Discord is slow: pushes never
// wait, nothing is lost or reordered, and close lets the rest drain.
func TestStatusQueueNeverBlocksTheAgent(t *testing.T) {
	q := newStatusQueue()
	release := make(chan struct{})
	var got []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-release // Discord is stuck for now
		for {
			batch, ok := q.wait()
			if !ok {
				return
			}
			got = append(got, batch...)
		}
	}()

	start := time.Now()
	for i := 0; i < 1000; i++ {
		q.push(string(rune('a' + i%26)))
	}
	q.close()
	q.push("late") // after the run: dropped
	if time.Since(start) > time.Second {
		t.Fatal("pushing waited on the consumer")
	}
	close(release)
	<-done
	if len(got) != 1000 || got[0] != "a" || got[25] != "z" || got[26] != "a" {
		t.Fatalf("got %d updates, starting %q", len(got), strings.Join(got[:3], ""))
	}
}
