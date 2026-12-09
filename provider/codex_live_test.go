//go:build codexlive

package provider

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// Live tests against the installed Codex: go test -tags codexlive -run Live ./provider
// They start their own app server in a temp dir and use the cheapest model.

func liveCodex(t *testing.T) (*CodexCLI, string) {
	t.Helper()
	dir, _ := os.MkdirTemp("/tmp", "pcx")
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("PIGEON_CODEX_SERVER_DIR", dir)
	t.Cleanup(func() { newCodexServer().stopServer() })
	model := os.Getenv("LIVE_CODEX_MODEL")
	if model == "" {
		model = "gpt-6-luna"
	}
	return NewCodexCLI(model), dir
}

type liveLog struct {
	mu    sync.Mutex
	posts []string
	tasks int
	lines []string
}

func (l *liveLog) on(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, s)
	if strings.HasPrefix(s, "TURN_RESULT:") {
		l.posts = append(l.posts, strings.TrimPrefix(s, "TURN_RESULT:"))
	}
	if ts, ok := DecodeTasks(s); ok && len(ts) > l.tasks {
		l.tasks = len(ts)
	}
}

// A worker the agent does not wait for keeps running after the turn; the
// run waits for it and has the agent report, and a message sent meanwhile
// is answered in the same run.
func TestLiveCodexWorkerOutlivesTurnAndReports(t *testing.T) {
	c, dir := liveCodex(t)
	var log liveLog
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	var thread string
	go func() {
		// Steer once the run is waiting on its worker.
		for i := 0; i < 120; i++ {
			time.Sleep(time.Second)
			srv := c.appServer()
			srv.mu.Lock()
			for id := range srv.runs {
				thread = id
			}
			srv.mu.Unlock()
			log.mu.Lock()
			waiting := log.tasks > 0 && len(log.posts) > 0
			log.mu.Unlock()
			if thread != "" && waiting {
				if !c.Steer(thread, "Quick question while the worker runs: what is 2+3? Answer with just the number.") {
					t.Error("steer refused while the run waits on its worker")
				}
				return
			}
		}
	}()

	resp, err := c.SendWithSession(ctx, SessionRequest{
		Dir:      dir,
		OnStatus: log.on,
		Message: "Spawn exactly one sub-agent named sleeper whose task is to run `sleep 30 && echo slept` in the shell " +
			"and report the output. Do NOT wait for it: right after spawning, reply SPAWNED and end your turn.",
	})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, strings.Join(log.lines, "\n"))
	}
	all := strings.Join(log.posts, "\n---\n")
	t.Logf("posts:\n%s", all)
	if !strings.Contains(all, "SPAWNED") || !strings.Contains(all, "5") || !strings.Contains(strings.ToLower(all), "slept") {
		t.Fatalf("want SPAWNED, the steered answer and the worker's report; got:\n%s", all)
	}
	if log.tasks == 0 {
		t.Fatal("the worker was never shown")
	}

	// The thread resumes for the next message.
	resp2, err := c.SendWithSession(ctx, SessionRequest{
		Dir: dir, SessionID: resp.SessionID, OnStatus: (&liveLog{}).on,
		Message: "What did the sleeper report? One line.",
	})
	if err != nil || !strings.Contains(strings.ToLower(resp2.Content), "slept") {
		t.Fatalf("resume: %v %+v", err, resp2)
	}
}

// A restart: the run is cancelled while its worker runs, and a new
// pigeon-claw (a new CodexCLI, a new connection) resumes the thread. The
// worker survived in the server; the new run finds it, waits, and reports.
func TestLiveCodexWorkerSurvivesARestart(t *testing.T) {
	c, dir := liveCodex(t)
	var log liveLog
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for i := 0; i < 90; i++ {
			time.Sleep(time.Second)
			log.mu.Lock()
			waiting := log.tasks > 0 && len(log.posts) > 0
			log.mu.Unlock()
			if waiting {
				cancel() // the shutdown
				return
			}
		}
	}()
	resp, err := c.SendWithSession(ctx, SessionRequest{
		Dir: dir, OnStatus: log.on,
		Message: "Spawn exactly one sub-agent named sleeper whose task is to run `sleep 40 && echo slept` in the shell " +
			"and report the output. Do NOT wait for it: right after spawning, reply SPAWNED and end your turn.",
	})
	if resp == nil || resp.SessionID == "" {
		t.Fatalf("first run: %v", err)
	}
	c.appServer().mu.Lock()
	c.appServer().dropLocked() // the old process's connection goes away
	c.appServer().mu.Unlock()

	c2 := NewCodexCLI(c.Model())
	var log2 liveLog
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel2()
	resp2, err := c2.SendWithSession(ctx2, SessionRequest{
		Dir: dir, SessionID: resp.SessionID, OnStatus: log2.on,
		Message: "pigeon-claw restarted. Is the sleeper still running? Say so in one line and end your turn.",
	})
	if err != nil {
		t.Fatalf("resumed run: %v", err)
	}
	all := strings.Join(log2.posts, "\n---\n")
	t.Logf("posts after restart:\n%s", all)
	if log2.tasks == 0 {
		t.Fatal("the surviving worker was not picked up")
	}
	if !strings.Contains(strings.ToLower(all), "slept") {
		t.Fatalf("the worker's result was never reported:\n%s", all)
	}
	_ = resp2
}

// After a run ends the thread is let go: the session opens elsewhere
// (here a plain `codex exec resume`) without "active writer".
func TestLiveCodexReleasesTheSession(t *testing.T) {
	c, dir := liveCodex(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	resp, err := c.SendWithSession(ctx, SessionRequest{Dir: dir, OnStatus: (&liveLog{}).on, Message: "Reply with the word READY."})
	if err != nil {
		t.Fatal(err)
	}
	// The server unloads an unsubscribed thread once it has sat idle for a
	// while (about a minute).
	srv := c.appServer()
	for i := 0; i < 40; i++ {
		raw, _ := srv.call(ctx, "thread/loaded/list", map[string]any{})
		if !strings.Contains(string(raw), resp.SessionID) {
			break
		}
		time.Sleep(3 * time.Second)
	}
	resp2, err := c.sendViaExec(ctx, SessionRequest{Dir: dir, SessionID: resp.SessionID, Message: "Reply with the word AGAIN."})
	if err != nil {
		t.Fatalf("the session is still held: %v", err)
	}
	if !strings.Contains(resp2.Content, "AGAIN") {
		t.Fatalf("exec reply: %q", resp2.Content)
	}
}

// !cancel all: after the run is cancelled, its worker is stopped too.
func TestLiveCodexStopWorkers(t *testing.T) {
	c, dir := liveCodex(t)
	var log liveLog
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for i := 0; i < 90; i++ {
			time.Sleep(time.Second)
			log.mu.Lock()
			waiting := log.tasks > 0 && len(log.posts) > 0
			log.mu.Unlock()
			if waiting {
				cancel()
				return
			}
		}
	}()
	resp, _ := c.SendWithSession(ctx, SessionRequest{
		Dir: dir, OnStatus: log.on,
		Message: "Spawn exactly one sub-agent named sleeper whose task is to run `sleep 120 && echo slept` in the shell. " +
			"Do NOT wait for it: right after spawning, reply SPAWNED and end your turn.",
	})
	if resp == nil || resp.SessionID == "" {
		t.Fatal("no session")
	}
	time.Sleep(3 * time.Second)
	n, err := c.StopWorkers(context.Background(), resp.SessionID)
	if err != nil || n != 1 {
		t.Fatalf("StopWorkers = %d, %v; want 1", n, err)
	}
}

// !compact: the thread is compacted in the server, and carries on after.
func TestLiveCodexCompact(t *testing.T) {
	c, dir := liveCodex(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	resp, err := c.SendWithSession(ctx, SessionRequest{Dir: dir, OnStatus: (&liveLog{}).on,
		Message: "Remember the code word PINEAPPLE. Reply with just OK."})
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Compact(ctx, resp.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Before == 0 {
		t.Error("no context size before compaction")
	}
	resp2, err := c.SendWithSession(ctx, SessionRequest{Dir: dir, SessionID: resp.SessionID, OnStatus: (&liveLog{}).on,
		Message: "What was the code word? Reply with just the word."})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToUpper(resp2.Content), "PINEAPPLE") {
		t.Fatalf("lost the conversation: %q", resp2.Content)
	}
}
