package provider

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// Helpers shared by the agent CLIs (claude, codex, agy): each runs as a
// child process in the user's home directory, streams JSON lines, and keeps
// its own session on disk.

// NewSessionID returns a random UUID v4.
func NewSessionID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// agentWorkDir is where every agent CLI runs. It must not vary between
// turns: Claude Code files sessions under the working
// directory, so a different cwd cannot find the session to resume.
func agentWorkDir() string {
	home, _ := os.UserHomeDir()
	return home
}

// workDir is the request's directory if it still exists, else home.
func workDir(dir string) string {
	if dir != "" {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir
		}
	}
	return agentWorkDir()
}

// agentEnv is the environment for an agent run: ours plus the request's.
func agentEnv(extra ...string) []string {
	return append(os.Environ(), extra...)
}

// findBin returns the first existing path among candidates, else name for
// a PATH lookup.
func findBin(name string, candidates ...string) string {
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return name
}

// binInstalled reports whether the CLI resolved by find can be executed.
func binInstalled(path string) bool {
	_, err := exec.LookPath(path)
	return err == nil
}

// writeTempImages saves image attachments to temp files so a CLI agent can
// open them. The returned cleanup removes them.
func writeTempImages(images []ContentPart) ([]string, func()) {
	var files []string
	for i, img := range images {
		if img.Type != ContentImage || len(img.ImageData) == 0 {
			continue
		}
		ext := ".png"
		switch img.MimeType {
		case "image/jpeg":
			ext = ".jpg"
		case "image/gif":
			ext = ".gif"
		case "image/webp":
			ext = ".webp"
		}
		f, err := os.CreateTemp("", fmt.Sprintf("pigeon-img-%d-*%s", i, ext))
		if err != nil {
			continue
		}
		if _, err := f.Write(img.ImageData); err != nil {
			f.Close()
			os.Remove(f.Name())
			continue
		}
		f.Close()
		files = append(files, f.Name())
	}
	return files, func() {
		for _, f := range files {
			os.Remove(f)
		}
	}
}

// imageNoteHeader starts the note withImageNote puts in front of a message.
const imageNoteHeader = "[Attached image files"

// withImageNote prepends image file paths to the message for agents that
// open attachments with their own file tools.
func withImageNote(message string, files []string) string {
	if len(files) == 0 {
		return message
	}
	var sb strings.Builder
	sb.WriteString(imageNoteHeader + " — open them with your file reading tool]\n")
	for _, f := range files {
		sb.WriteString("- " + f + "\n")
	}
	sb.WriteString("\n")
	sb.WriteString(message)
	return sb.String()
}

// withInstructions puts pigeon-claw's system prompt in front of the first
// message of a new session, for agents with no system-prompt flag. The
// agent's session keeps it from then on, so resumed turns don't repeat it.
func withInstructions(systemPrompt, message string) string {
	if strings.TrimSpace(systemPrompt) == "" {
		return message
	}
	return "<pigeon-claw-instructions>\n" + systemPrompt + "\n</pigeon-claw-instructions>\n\n" + message
}

// runJSONLines starts cmd, feeds it stdin (if any), and calls onLine for
// every non-empty stdout line until the process exits. It returns the
// captured stderr and the process's exit error.
//
// The CLI runs in its own process group and only the CLI itself is
// signalled on cancel, so long-running jobs it started in the background
// survive — the same contract the claude-cli provider keeps.
func runJSONLines(ctx context.Context, cmd *exec.Cmd, stdin string, onLine func(line []byte)) (string, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("stdout pipe: %w", err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start %s: %w", cmd.Path, err)
	}
	pid := cmd.Process.Pid
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = syscall.Kill(pid, syscall.SIGTERM)
		case <-done:
		}
	}()

	// No line length limit: an image the agent opened comes on one line.
	br := bufio.NewReaderSize(stdout, 1<<20)
	for {
		line, err := br.ReadBytes('\n')
		if line = bytes.TrimRight(line, "\r\n"); len(line) > 0 {
			onLine(line)
		}
		if err != nil {
			if err != io.EOF {
				slog.Warn("reading agent output failed", "error", err)
			}
			break
		}
	}
	// Drain anything left so Wait doesn't block on a full pipe.
	_, _ = io.Copy(io.Discard, stdout)

	err = cmd.Wait()
	return strings.TrimSpace(stderr.String()), err
}

// toolCounter tallies tool use in first-use order.
type toolCounter struct {
	list []ToolUse
	idx  map[string]int
}

func (t *toolCounter) add(name string) {
	if t.idx == nil {
		t.idx = map[string]int{}
	}
	if i, ok := t.idx[name]; ok {
		t.list[i].Count++
		return
	}
	t.idx[name] = len(t.list)
	t.list = append(t.list, ToolUse{Name: name, Count: 1})
}

// DefaultModeler reports the model an agent CLI runs when none is passed —
// what its own config selects — so "CLI default" can name it.
type DefaultModeler interface {
	DefaultModel() string
}

// PlanReporter is an agent that can tell which subscription plan its CLI
// is signed in with.
type PlanReporter interface {
	Plan() string
}

// WorkerStopper is an agent whose sub-agents can outlive the turn that
// started them, and can be stopped on their own.
type WorkerStopper interface {
	StopWorkers(ctx context.Context, sessionID string) (int, error)
}
