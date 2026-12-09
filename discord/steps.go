package discord

import (
	"fmt"

	"github.com/tackish/pigeon-claw/provider"
)

const (
	// liveSteps is how many recent steps the progress message shows.
	liveSteps = 6
	// keptSteps is how many of the agent's own steps stay under the reply.
	keptSteps = 12
)

// stepLog is what an agent did during a request, step by step. Runs of
// the same kind of step fold into one line — four screenshots checked in
// a row read "📄 a.png 외 3개 확인", not four lines.
type stepLog struct {
	entries []*stepEntry
}

type stepEntry struct {
	step    provider.Step
	targets map[string]bool
	repeat  int
}

func (l *stepLog) add(s provider.Step) {
	if n := len(l.entries); n > 0 {
		last := l.entries[n-1]
		if last.step.Icon == s.Icon && last.step.Verb == s.Verb && last.step.Sub == s.Sub {
			switch {
			case last.step.Target == s.Target:
				last.repeat++
				return
			case s.Verb != "": // "확인", "수정": the same action on another file
				last.targets[s.Target] = true
				return
			}
		}
	}
	l.entries = append(l.entries, &stepEntry{step: s, targets: map[string]bool{s.Target: true}, repeat: 1})
}

func (e *stepEntry) text() string {
	t := e.step.Text(len(e.targets) - 1)
	if e.repeat > 1 {
		t += fmt.Sprintf(" ×%d", e.repeat)
	}
	if e.step.Sub {
		t = "🧵 " + t
	}
	return t
}

// lines returns the last max steps — with the sub-agents' or without — and
// how many earlier ones were left out.
func (l *stepLog) lines(max int, subs bool) ([]string, int) {
	var all []string
	for _, e := range l.entries {
		if subs || !e.step.Sub {
			all = append(all, e.text())
		}
	}
	if len(all) <= max {
		return all, 0
	}
	return all[len(all)-max:], len(all) - max
}

// record is the steps kept under the reply, as "-#" lines.
func (l *stepLog) record() []string {
	lines, hidden := l.lines(keptSteps, false)
	if hidden > 0 {
		lines = append([]string{fmt.Sprintf("⋯ 앞의 %d단계 생략", hidden)}, lines...)
	}
	return lines
}
