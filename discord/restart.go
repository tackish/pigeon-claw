package discord

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/config"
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
	h.running.Range(func(_, v any) bool {
		saved = append(saved, savedRequest(v.(*discordgo.MessageCreate), true))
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
	// A handoff, compaction or new session is rerun as it was, not resumed.
	if strings.HasPrefix(m.Content, internalHandoff) || m.Content == internalCompact || strings.HasPrefix(m.Content, internalNew) {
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
const resumeNotePrefix = "[pigeon-claw] pigeon-claw가 재시작되면서"

func resumeNote(original string) string {
	// A request cut off a second time already carries the note.
	if strings.HasPrefix(original, resumeNotePrefix) {
		return original
	}
	return resumeNotePrefix + " 아래 요청을 처리하던 실행이 중단됐습니다. " +
		"세션 기록에서 어디까지 했는지 확인하고, 이미 끝난 단계는 반복하지 말고 남은 일을 이어서 끝내 주세요. " +
		"중단된 백그라운드 작업이나 서브에이전트가 있었다면 결과가 남았는지 확인하고 필요하면 다시 시작하세요.\n\n" +
		"원래 요청:\n" + original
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
		s.ChannelMessageSend(ch, "-# 🔁 재시작 전에 하던 요청을 이어서 처리합니다")
		go func() {
			for _, r := range reqs {
				content := r.Content
				if r.Running {
					content = resumeNote(r.Content)
				}
				s.MessageReactionRemove(ch, r.MessageID, "⏸️", s.State.User.ID)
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
