package discord

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/config"
	"github.com/tackish/pigeon-claw/i18n"
)

// A restart used to drop work silently: the running request died with the
// process, its status message froze, and queued messages were gone. Now the
// requests a shutdown interrupts are written down, the channel is told, and
// the next start picks them up — the running one resumes in its session,
// where the agent can see how far it got; the queued ones run as sent.

// interrupted is one request a shutdown cut off or never reached.
type interrupted struct {
	ChannelID string `json:"channel"`
	MessageID string `json:"message"`
	AuthorID  string `json:"author,omitempty"`
	Content   string `json:"content"`
	// Running is set for the request that was being worked on; it is
	// resumed rather than sent again.
	Running bool `json:"running,omitempty"`
	// Started is when the cut-off run began, and Posted the key
	// (answerKey) of the last answer it posted: together they tell, at the
	// next start, whether the agent had already finished (see
	// finishedAnswer).
	Started time.Time `json:"started,omitzero"`
	Posted  string    `json:"posted,omitempty"`
}

// requestInfo is what a running request has done so far that a shutdown
// needs to save.
type requestInfo struct {
	started time.Time
	mu      sync.Mutex
	posted  string // answerKey of the last answer posted
}

func (ri *requestInfo) setPosted(answer string) {
	ri.mu.Lock()
	ri.posted = answerKey(answer)
	ri.mu.Unlock()
}

// answerKey identifies an answer's text, ignoring whitespace: the session
// file and the agent's stream may lay out the same answer differently.
func answerKey(answer string) string {
	var b strings.Builder
	for _, r := range answer {
		if !unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

// interruptedPath is where a shutdown leaves the requests to pick up.
func interruptedPath() string {
	return filepath.Join(filepath.Dir(config.Path()), "interrupted.json")
}

// shutdownWait bounds how long Shutdown waits for cancelled runs to end.
// launchd kills a job that takes longer than 20s to stop.
const shutdownWait = 12 * time.Second

// Shutdown stops every request, telling each channel, and saves them for
// the next start. New messages that arrive meanwhile are saved too.
func (h *Handler) Shutdown() {
	h.stopping.Store(true)

	var saved []interrupted
	h.running.Range(func(ch, v any) bool {
		r := savedRequest(v.(*discordgo.MessageCreate), true)
		if info, ok := h.requests.Load(ch); ok && r.Running {
			ri := info.(*requestInfo)
			ri.mu.Lock()
			r.Started, r.Posted = ri.started, ri.posted
			ri.mu.Unlock()
		}
		saved = append(saved, r)
		return true
	})
	h.channelQueues.Range(func(_, v any) bool {
		for _, m := range v.(*channelQueue).takeAll() {
			saved = append(saved, savedRequest(m, false))
		}
		return true
	})
	h.cancelFuncs.Range(func(_, v any) bool {
		v.(context.CancelFunc)()
		return true
	})

	// Let the cancelled runs end: their agent processes are killed and
	// release the sessions, and each posts its notice.
	done := make(chan struct{})
	go func() { h.inflight.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(shutdownWait):
		slog.Warn("shutdown: requests still running after wait")
	}

	h.lateMu.Lock()
	saved = append(saved, h.late...)
	h.lateMu.Unlock()
	if len(saved) == 0 {
		return // leave anything an earlier shutdown saved and no start read
	}
	// Keep what an earlier shutdown saved and this run never picked up.
	if data, err := os.ReadFile(interruptedPath()); err == nil {
		var earlier []interrupted
		if json.Unmarshal(data, &earlier) == nil {
			saved = append(earlier, saved...)
		}
	}
	data, _ := json.MarshalIndent(saved, "", "  ")
	if err := os.WriteFile(interruptedPath(), data, 0600); err != nil {
		slog.Error("shutdown: could not save interrupted requests", "error", err)
		return
	}
	slog.Info("shutdown: saved interrupted requests", "count", len(saved))
}

func savedRequest(m *discordgo.MessageCreate, running bool) interrupted {
	r := interrupted{ChannelID: m.ChannelID, MessageID: m.ID, Content: m.Content, Running: running}
	if m.Author != nil {
		r.AuthorID = m.Author.ID
	}
	// A handoff, compaction or session pick is rerun as it was, not resumed.
	if strings.HasPrefix(m.Content, internalHandoff) || m.Content == internalCompact || strings.HasPrefix(m.Content, internalSession) {
		r.Running = false
	}
	return r
}

// holdDuringShutdown keeps a message that arrives while the bot stops, to
// run after the restart. It reports whether it took the message.
func (h *Handler) holdDuringShutdown(s *discordgo.Session, m *discordgo.MessageCreate) bool {
	if !h.stopping.Load() {
		return false
	}
	h.lateMu.Lock()
	h.late = append(h.late, savedRequest(m, false))
	h.lateMu.Unlock()
	s.MessageReactionAdd(m.ChannelID, m.ID, "⏸️")
	return true
}

// resumeNote is what the agent is told in place of a request a restart cut
// off. Its session holds everything it did up to that point.
const resumeNotePrefix = "[pigeon-claw] pigeon-claw restarted"

// oldResumeNotePrefix starts the note as older versions wrote it.
const oldResumeNotePrefix = "[pigeon-claw] pigeon-claw가 재시작되면서" // i18n:keep

func resumeNote(original string) string {
	// A request cut off a second time already carries the note.
	if strings.HasPrefix(original, resumeNotePrefix) || strings.HasPrefix(original, oldResumeNotePrefix) {
		return original
	}
	return resumeNotePrefix + " and stopped the run that was working on the request below. " +
		"Check in the session how far it got; don't repeat steps that are done, and finish the rest. " +
		"If background jobs or sub-agents were cut off, check whether their results are there and start them again if needed. " +
		"If the request was already done, start nothing new: just say briefly that it is done and what came of it.\n\n" +
		"Original request:\n" + original
}

// ResumeInterrupted picks up what the last shutdown saved, channel by
// channel in the original order.
func (h *Handler) ResumeInterrupted(s *discordgo.Session) {
	path := interruptedPath()
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	os.Remove(path) // once: a crash while resuming must not loop
	var saved []interrupted
	if json.Unmarshal(data, &saved) != nil {
		return
	}

	byChannel := map[string][]interrupted{}
	var order []string
	for _, r := range saved {
		if _, _, serves := h.channelPolicy(r.ChannelID); !serves {
			continue
		}
		if _, seen := byChannel[r.ChannelID]; !seen {
			order = append(order, r.ChannelID)
		}
		byChannel[r.ChannelID] = append(byChannel[r.ChannelID], r)
	}
	for _, ch := range order {
		reqs := byChannel[ch]
		slog.Info("resuming interrupted requests", "channel", ch, "count", len(reqs))
		go func() {
			announced := false
			for _, r := range reqs {
				s.MessageReactionRemove(ch, r.MessageID, "⏸️", s.State.User.ID)
				if r.Running {
					if answer, files, ok := h.finishedAnswer(r); ok {
						h.deliverFinished(s, r, answer, files)
						continue
					}
				}
				if !announced {
					announced = true
					s.ChannelMessageSend(ch, "-# "+i18n.T("🔁 Picking up the request that was running before the restart"))
				}
				content := r.Content
				if r.Running {
					content = resumeNote(r.Content)
				}
				h.dispatch(s, &discordgo.MessageCreate{Message: &discordgo.Message{
					ID:        r.MessageID,
					ChannelID: ch,
					Content:   content,
					Author:    &discordgo.User{ID: r.AuthorID},
				}}, false)
			}
		}()
	}
}

// finishedAnswer reports whether the agent had already finished the
// request a shutdown cut off — answered, with nothing left running — and
// with what answer. Running it again would only send the agent looking for
// more to do.
func (h *Handler) finishedAnswer(r interrupted) (string, []string, bool) {
	if r.Started.IsZero() || h.router == nil {
		return "", nil, false // saved by a version that did not record it
	}
	answer, files, ok := h.router.FinishedTurn(r.ChannelID, r.Started)
	if ok {
		slog.Info("interrupted request had already finished", "channel", r.ChannelID, "posted", r.Posted == answerKey(answer))
	}
	return answer, files, ok
}

// deliverFinished closes a request the agent had finished before the
// restart: posts the answer unless the bot had already posted it.
func (h *Handler) deliverFinished(s *discordgo.Session, r interrupted, answer string, files []string) {
	if r.Posted != "" && r.Posted == answerKey(answer) {
		s.ChannelMessageSend(r.ChannelID, "-# "+i18n.T("✅ That request was already answered before the restart, so it does not run again"))
	} else {
		s.ChannelMessageSend(r.ChannelID, "-# "+i18n.T("🔁 This answer was finished before the restart (not run again)"))
		h.sendLongMessage(s, r.ChannelID, answer)
		h.sendFiles(s, r.ChannelID, files)
	}
	s.MessageReactionAdd(r.ChannelID, r.MessageID, "✅")
}
