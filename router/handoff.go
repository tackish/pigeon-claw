package router

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/session"
)

// Limits on conversation handed to an agent. Recent turns matter most, so
// when the log is longer the oldest entries are left out; one huge answer
// is clipped rather than crowding out everything else.
const (
	maxHandoffChars = 40000
	maxEntryChars   = 4000
)

// withHandoff puts the turns an agent hasn't seen in front of the new
// message. fresh means the agent is starting a new session for this
// channel (the entries are the conversation so far); otherwise they are
// what happened while the channel used other agents.
func withHandoff(entries []session.Entry, message string, fresh bool) string {
	if len(entries) == 0 {
		return message
	}

	// Newest first until the budget runs out, then restore order.
	var kept []string
	used := 0
	for i := len(entries) - 1; i >= 0; i-- {
		line := formatEntry(entries[i])
		if used+len(line) > maxHandoffChars && len(kept) > 0 {
			break
		}
		kept = append(kept, line)
		used += len(line)
	}
	omitted := len(entries) - len(kept)
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}

	var sb strings.Builder
	sb.WriteString("<conversation-context>\n")
	if fresh {
		sb.WriteString("This Discord channel already has a conversation going. Here it is so far — continue it.\n")
	} else {
		sb.WriteString("While you were away, the user continued this conversation with another agent. " +
			"These are the turns you missed — take them into account and continue from there.\n")
	}
	if omitted > 0 {
		fmt.Fprintf(&sb, "(%d earlier turns omitted)\n", omitted)
	}
	sb.WriteString("\n")
	for _, line := range kept {
		sb.WriteString(line)
	}
	sb.WriteString("</conversation-context>\n\n")
	sb.WriteString(message)
	return sb.String()
}

// turnsWith keeps the turns of a conversation log that agent took part in:
// its answers and the messages they answer. Messages nobody has answered
// are left out, as there is no telling whom they were for.
func turnsWith(agent string, entries []session.Entry) []session.Entry {
	var out, asked []session.Entry
	for _, e := range entries {
		if e.Role == provider.RoleUser {
			asked = append(asked, e)
			continue
		}
		if e.Agent == agent {
			out = append(append(out, asked...), e)
		}
		asked = nil
	}
	return out
}

func formatEntry(e session.Entry) string {
	text := e.Text
	if len(text) > maxEntryChars {
		text = text[:maxEntryChars] + " …(truncated)"
	}
	switch e.Role {
	case provider.RoleUser:
		return "[user]\n" + text + "\n\n"
	default:
		who := e.Agent
		if e.Model != "" {
			who += " · " + e.Model
		}
		if who == "" {
			return "[assistant]\n" + text + "\n\n"
		}
		return "[assistant: " + who + "]\n" + text + "\n\n"
	}
}

// withHandoffNote puts a pending !handoff note in front of the message.
func withHandoffNote(note, message string) string {
	if note == "" {
		return message
	}
	return "<handoff-note>\n" +
		"The user handed this work over to you from another agent. This is that agent's handoff note — " +
		"use it as your starting context; the working folder holds the actual state.\n\n" +
		note + "\n</handoff-note>\n\n" + message
}

// withFolderNote tells a resumed session which folder this turn runs in.
// from is where it last ran ("" if not known).
func withFolderNote(from, to, message string) string {
	text := "Working folder for this turn: " + to + " — your shell and relative paths start here."
	if from != "" {
		text += " (Earlier turns of this session ran in " + from + ".)"
	}
	return "<pigeon-claw-context>\n" + text + "\n</pigeon-claw-context>\n\n" + message
}

// SessionDir is the folder agent runs in for channelID: its session's own
// folder, or for a new session the folder the channel last ran in.
func (r *Router) SessionDir(channelID, agent string) string {
	sess := r.sessions.GetOrCreate(channelID)
	native, resume := sess.NativeSession(agent)
	var sa provider.SessionAware
	for _, p := range r.providers {
		if p.Name() == agent {
			sa, _ = p.(provider.SessionAware)
		}
	}
	return sessionDir(sa, sess, native, resume)
}

// sessionDir is the folder an agent's session runs in. pigeon-claw does
// not choose it: a resumed session runs in the folder its own file records
// (the repo it works on), or where it last ran if that can't be read. A new
// session starts where the channel's last turn ran — an agent taking over
// works on the same repo — or in home.
func sessionDir(sa provider.SessionAware, sess *session.Session, native session.Native, resume bool) string {
	if resume {
		if loc, ok := sa.(provider.SessionLocator); ok {
			if dir := loc.SessionDir(native.ID); dir != "" {
				return dir
			}
		}
		if native.Dir != "" {
			return native.Dir
		}
	}
	agent := ""
	if p, ok := sa.(provider.Provider); ok {
		agent = p.Name()
	}
	if dir := startDir(sess, agent); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return home
}

// handoffPrompt asks the agent being left to write the note for the next.
func handoffPrompt(target string) string {
	return "The user is handing this work over to another AI agent (" + target + ") that has none of your context " +
		"— only the same working folder. Write a handoff note for it, in Markdown, with these sections:\n" +
		"1. Goal — what the user is trying to achieve\n" +
		"2. Done so far — key changes, files touched, commands that mattered\n" +
		"3. Current state — what works, what is broken, uncommitted or unpushed changes, branch\n" +
		"4. Decisions — what was decided and why; approaches tried and dropped\n" +
		"5. Next steps — concrete, in order\n" +
		"6. Open questions — anything that needs the user\n\n" +
		"Be concrete: paths, commands, branch names, error messages. Do not do any more work. Reply with the note only."
}

// HandoffResult is what !handoff produced.
type HandoffResult struct {
	From      string // agent that was left
	FromModel string
	Note      string
	// FellBack is set when the agent could not write a note (e.g. it hit
	// its usage limit) and the conversation log stands in for it.
	FellBack bool
	Reason   error
	Limits   []provider.RateLimit
}

// WriteHandoff has the channel's current agent write a handoff note for
// target. If it cannot — no session yet, or it is out of usage — the
// conversation log is used instead. The caller switches the channel and
// stores the note (Session.SetHandoff).
func (r *Router) WriteHandoff(ctx context.Context, channelID, target string, onStatus provider.StatusCallback) (*HandoffResult, error) {
	from := r.AgentFor(channelID)
	if from == target {
		return nil, fmt.Errorf("이미 %s 에이전트를 쓰고 있습니다", target)
	}
	sess := r.sessions.GetOrCreate(channelID)
	res := &HandoffResult{From: from, FromModel: sess.ModelFor(from)}

	native, ok := sess.NativeSession(from)
	fallback := func(reason error) *HandoffResult {
		res.FellBack, res.Reason = true, reason
		res.Note = formatLog(sess.Between(native.Start, 0))
		return res
	}

	var sa provider.SessionAware
	var p provider.Provider
	for _, cand := range r.providers {
		if cand.Name() == from {
			p = cand
			sa, _ = cand.(provider.SessionAware)
		}
	}
	if sa == nil || !ok {
		return fallback(fmt.Errorf("%s 세션이 없습니다", from)), nil
	}

	req := provider.SessionRequest{
		SystemPrompt: r.promptBuilder.BuildFor(true),
		SessionID:    native.ID,
		KeepPrompt:   native.Attached,
		Dir:          sessionDir(sa, sess, native, true),
		Model:        sess.ModelFor(from),
		OnStatus:     onStatus,
		Message:      withHandoff(sess.Between(native.Synced, 0), handoffPrompt(target), false),
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	resp, err := sa.SendWithSession(cctx, req)
	if err != nil || resp == nil || resp.Content == "" {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil {
			err = fmt.Errorf("빈 응답")
		}
		slog.Warn("handoff note failed, using the log", "agent", from, "error", err)
		return fallback(err), nil
	}
	sess.SetNativeSession(from, resp.SessionID, sess.LastSeq())
	res.Note = resp.Content
	res.FromModel = modelUsed(resp, p)
	res.Limits = resp.Limits
	return res, nil
}

// formatLog renders the conversation log as a stand-in handoff note.
func formatLog(entries []session.Entry) string {
	if len(entries) == 0 {
		return ""
	}
	return "(The previous agent could not write a note; this is the conversation so far.)\n\n" +
		strings.TrimSuffix(strings.TrimPrefix(withHandoff(entries, "", true), "<conversation-context>\n"), "</conversation-context>\n\n")
}
