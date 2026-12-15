package discord

import (
	"fmt"
	"strings"

	"github.com/tackish/pigeon-claw/i18n"
	"github.com/tackish/pigeon-claw/provider"
)

// writingStatus is what the agents report when they write their words.
const writingStatus = "✍ writing..."

const (
	// liveSteps is how many recent steps the progress message shows.
	liveSteps = 6
	// keptSteps is how many of the agent's own steps stay under the reply.
	keptSteps = 12
)

// stepLog is what an agent did during a request, step by step. Runs of
// the same kind of step fold into one line — four screenshots checked in
// a row read "📄 a.png 외 3개 확인", not four lines.
//
// The log is read in parts: each time the agent posts something, the steps
// before it are kept above it (cut), and the progress view starts over.
type stepLog struct {
	entries []*stepEntry
	mark    int // entries before it are already kept in the chat
}

type stepEntry struct {
	step    provider.Step
	targets map[string]bool
	repeat  int
}

func (l *stepLog) add(s provider.Step) {
	if n := len(l.entries); n > l.mark {
		last := l.entries[n-1]
		if last.step.Icon == s.Icon && last.step.Verb == s.Verb && last.step.Sub == s.Sub {
			switch {
			case last.step.Target == s.Target:
				last.repeat++
				last.step.Added += s.Added
				last.step.Removed += s.Removed
				return
			case s.Verb != "": // "Read", "Edit": the same action on another file
				last.targets[s.Target] = true
				last.step.Added += s.Added
				last.step.Removed += s.Removed
				return
			}
		}
	}
	l.entries = append(l.entries, &stepEntry{step: s, targets: map[string]bool{s.Target: true}, repeat: 1})
}

// cut closes the current part: its steps are kept in the chat now, and
// what follows starts a new one.
func (l *stepLog) cut() { l.mark = len(l.entries) }

func (e *stepEntry) text() string {
	// The line counts go last, after any repeat: "✏️ a.go 수정 ×2 (+5 −1)".
	plain := e.step
	plain.Added, plain.Removed = 0, 0
	t := plain.Text(len(e.targets) - 1)
	if e.repeat > 1 {
		t += fmt.Sprintf(" ×%d", e.repeat)
	}
	if c := e.step.LineCounts(); c != "" {
		t += " (" + c + ")"
	}
	if e.step.Sub {
		t = "🧵 " + t
	}
	return t
}

// lines returns the last max steps of the current part — with the
// sub-agents' or without — and how many earlier ones were left out.
func (l *stepLog) lines(max int, subs bool) ([]string, int) {
	var all []string
	for _, e := range l.entries[l.mark:] {
		if subs || !e.step.Sub {
			all = append(all, e.text())
		}
	}
	if len(all) <= max {
		return all, 0
	}
	return all[len(all)-max:], len(all) - max
}

// record is the current part's steps, kept in the chat as "-#" lines.
func (l *stepLog) record() []string {
	lines, hidden := l.lines(keptSteps, false)
	if hidden > 0 {
		lines = append([]string{i18n.F("⋯ %d earlier steps left out", hidden)}, lines...)
	}
	return lines
}

// finishedBackground says which background jobs and sub-agents ended
// between two readings of the run's tasks: "✅ 백그라운드 명령: 학습 끝남".
func finishedBackground(before, now []provider.Task) []provider.Step {
	still := map[string]bool{}
	for _, t := range now {
		still[t.ID] = true
	}
	var out []provider.Step
	for _, t := range before {
		if !t.Background || still[t.ID] {
			continue
		}
		kind := i18n.T("background sub-agent")
		if t.Kind == "shell" {
			kind = i18n.T("background command")
		}
		target := kind
		if d := strings.TrimSpace(t.Description); d != "" {
			target += ": " + d
		}
		out = append(out, provider.Step{Icon: "✅", Target: target, Verb: provider.VerbDone})
	}
	return out
}
