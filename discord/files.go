package discord

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/i18n"
)

const (
	// maxFilesPerMessage is Discord's attachment limit per message.
	maxFilesPerMessage = 10
	// maxUploadBytes stays under the smallest per-file upload limit a
	// server can have, so an upload isn't rejected outright.
	maxUploadBytes = 10 * 1024 * 1024
)

// sendFiles posts the files an agent produced for the chat — the outbox
// ($PIGEON_OUTBOX) and images its reply named — and clears what came from
// the outbox. Returns how many were posted.
func (h *Handler) sendFiles(s *discordgo.Session, channelID string, paths []string) int {
	return h.postFiles(s, channelID, paths, "", false)
}

// postFiles posts files with caption on the first message. quiet leaves
// out the note about files too big to upload.
func (h *Handler) postFiles(s *discordgo.Session, channelID string, paths []string, caption string, quiet bool) int {
	if len(paths) == 0 {
		return 0
	}
	outbox := h.router.OutboxDir(channelID)
	var files []*discordgo.File
	var opened []*os.File
	var skipped []string
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		if st.Size() > maxUploadBytes {
			skipped = append(skipped, fmt.Sprintf("`%s` (%.1fMB)", filepath.Base(p), float64(st.Size())/1e6))
			continue
		}
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		opened = append(opened, f)
		files = append(files, &discordgo.File{Name: filepath.Base(p), Reader: f})
	}
	defer func() {
		for _, f := range opened {
			f.Close()
		}
		// The outbox is a hand-off point, not storage: clear it so the
		// next reply doesn't post the same files again.
		for _, p := range paths {
			if strings.HasPrefix(p, outbox+string(os.PathSeparator)) {
				os.Remove(p)
			}
		}
	}()

	posted := 0
	for i := 0; i < len(files); i += maxFilesPerMessage {
		end := min(i+maxFilesPerMessage, len(files))
		msg := &discordgo.MessageSend{Files: files[i:end]}
		if i == 0 {
			msg.Content = caption
		}
		if _, err := s.ChannelMessageSendComplex(channelID, msg); err != nil {
			slog.Warn("failed to post files", "channel", channelID, "error", err)
			continue
		}
		posted += end - i
	}
	if len(skipped) > 0 && !quiet {
		s.ChannelMessageSend(channelID, "-# "+i18n.T("⚠️ Over 10MB, not posted: ")+strings.Join(skipped, ", "))
	}
	return posted
}
