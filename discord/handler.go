package discord

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/i18n"
	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/router"
)

const (
	maxDiscordMessage   = 2000
	fileUploadThreshold = 10000
	typingInterval      = 10 * time.Second
	maxImageDownload    = 20 * 1024 * 1024 // 20MB
)

var imageContentTypes = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/gif":  true,
	"image/webp": true,
}

type retryInfo struct {
	channelID   string
	content     string
	attachments []*discordgo.MessageAttachment
}

type Handler struct {
	router          *router.Router
	channelQueues   sync.Map // map[channelID]*channelQueue — one runner per channel
	retryMessages   sync.Map // map[messageID]*retryInfo
	activeRequests  sync.Map // map[channelID]string — content being processed
	cancelFuncs     sync.Map // map[channelID]context.CancelFunc
	mu              sync.RWMutex
	allowedChannels map[string]bool
	mentionChannels map[string]bool
	msgs            i18n.Messages

	// Gateway redeliveries are dropped here — see eventDedupe.
	dedupe *eventDedupe

	// Latest subscription usage per agent — see usage.go.
	usage usageTracker
	// Sessions last offered in a menu, by "agent|id".
	offered sync.Map
	// Open folder pickers, by message ID.
	folders folderBrowses
	// Requests whose failover waits for a session choice, by message ID.
	failoverPending sync.Map

	// Shutdown bookkeeping — see restart.go.
	stopping atomic.Bool
	running  sync.Map // map[channelID]*discordgo.MessageCreate being worked on
	requests sync.Map // map[channelID]*requestInfo of the running request
	inflight sync.WaitGroup
	lateMu   sync.Mutex
	late     []interrupted // messages that arrived while stopping
}

// channelPolicy reports how this instance treats channelID: whether it is
// in the allow list, whether it is mention-only, and whether this instance
// serves it at all.
//
// Both the message and interaction paths must consult it. Several bots can
// share one token while being configured for different channels — a normal
// deployment — and the gateway hands every event to all of them. The filter
// is what keeps each in its own channels; an unfiltered path lets a foreign
// instance answer here, which reads as the bot replying twice.
func (h *Handler) channelPolicy(channelID string) (allowed, mentionOnly, serves bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	allowed = h.allowedChannels[channelID]
	mentionOnly = h.mentionChannels[channelID]
	hasFilter := len(h.allowedChannels) > 0 || len(h.mentionChannels) > 0
	serves = !hasFilter || allowed || mentionOnly
	return allowed, mentionOnly, serves
}

func NewHandler(r *router.Router, allowedChannels, mentionChannels []string, language string) *Handler {
	allowed := make(map[string]bool)
	for _, ch := range allowedChannels {
		allowed[ch] = true
	}
	mention := make(map[string]bool)
	for _, ch := range mentionChannels {
		mention[ch] = true
	}
	return &Handler{
		router:          r,
		allowedChannels: allowed,
		mentionChannels: mention,
		msgs:            i18n.Get(language),
		dedupe:          newEventDedupe(5 * time.Minute),
	}
}

func (h *Handler) OnMessageCreate(s *discordgo.Session, m *discordgo.MessageCreate) {
	// Ignore bot's own messages
	if m.Author.ID == s.State.User.ID {
		return
	}

	// A redelivered message is not a second request — acting on it runs
	// the command twice.
	if h.dedupe != nil && !h.dedupe.firstTime(m.ID) {
		slog.Warn("dropping duplicate message event", "message", m.ID, "channel", m.ChannelID)
		return
	}

	// Ignore channels not in allowed or mention list
	_, isMentionOnly, serves := h.channelPolicy(m.ChannelID)
	if !serves {
		return
	}

	// Mention-only channel: require @bot tag
	if isMentionOnly {
		mentioned := false
		for _, mention := range m.Mentions {
			if mention.ID == s.State.User.ID {
				mentioned = true
				break
			}
		}
		if !mentioned {
			return
		}
		// Strip the mention tag from content
		m.Content = strings.TrimSpace(
			strings.ReplaceAll(m.Content, "<@"+s.State.User.ID+">", ""),
		)
	}

	// Ignore messages with no text and no attachments
	if strings.TrimSpace(m.Content) == "" && len(m.Attachments) == 0 {
		return
	}

	// Handle built-in commands
	if h.handleBuiltinCommand(s, m) {
		return
	}

	h.dispatch(s, m, true)
}

// dispatch routes one request: into a live run if that run can still take
// it, otherwise onto the channel's queue.
//
// Every request goes through here — a Discord message and a 🔄 retry alike.
// Running two at once on the same channel would have two CLI processes
// resuming the same session, so the queue is the only way in.
func (h *Handler) dispatch(s *discordgo.Session, m *discordgo.MessageCreate, allowSteer bool) {
	if h.holdDuringShutdown(s, m) {
		return
	}
	// A live run can take the message directly — the agent picks it up
	// mid-task (text only; the steering path can't carry attachments).
	if allowSteer && len(m.Attachments) == 0 && h.router.Steer(m.ChannelID, m.Content) {
		s.MessageReactionAdd(m.ChannelID, m.ID, "➕")
		return
	}

	// Otherwise one request runs at a time per channel. Anything arriving
	// while one is running waits its turn instead of being turned away —
	// steering is already closed in the window between the answer and the
	// run actually ending, and a message refused there is simply lost.
	q := h.queueFor(m.ChannelID)
	switch q.admit(m) {
	case queued:
		s.MessageReactionAdd(m.ChannelID, m.ID, "📥")
		return
	case rejected:
		s.ChannelMessageSend(m.ChannelID, fmt.Sprintf(
			"-# ⚠️ 대기열이 가득 찼습니다 (%d개). 현재 요청이 끝난 뒤 다시 보내주세요.", maxQueuedPerChannel))
		return
	}

	// This goroutine owns the channel until the backlog drains.
	for {
		h.runGuarded(s, m)
		next := q.next()
		if next == nil {
			return
		}
		m = next
	}
}

// runGuarded runs one request and contains a panic. Without this a panic
// would skip the hand-off below and leave the channel marked as running
// forever, so every later message would queue behind a request that already
// died — the channel would go silent until the bot restarts.
func (h *Handler) runGuarded(s *discordgo.Session, m *discordgo.MessageCreate) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("request panicked", "channel", m.ChannelID, "panic", r, "stack", string(debug.Stack()))
			s.ChannelMessageSend(m.ChannelID, "-# ❌ 내부 오류로 요청이 중단되었습니다. 로그를 확인하세요.")
			s.MessageReactionAdd(m.ChannelID, m.ID, "💥")
		}
	}()
	if strings.HasPrefix(m.Content, internalHandoff) {
		h.runHandoff(s, m)
		return
	}
	if m.Content == internalCompact {
		h.runCompact(s, m)
		return
	}
	if strings.HasPrefix(m.Content, internalSession) {
		h.runSessionPick(s, m)
		return
	}
	h.processRequest(s, m)
}

// processRequest runs one request to completion and reports it in the
// channel. The caller owns the channel slot (see channelQueue).
func (h *Handler) processRequest(s *discordgo.Session, m *discordgo.MessageCreate) {
	// Track what's being processed for concurrency messages
	h.activeRequests.Store(m.ChannelID, m.Content)
	defer h.activeRequests.Delete(m.ChannelID)
	h.inflight.Add(1)
	defer h.inflight.Done()
	h.running.Store(m.ChannelID, m)
	defer h.running.Delete(m.ChannelID)

	// Create cancellable context for !cancel support
	ctx, cancel := context.WithCancel(context.Background())
	h.cancelFuncs.Store(m.ChannelID, cancel)
	defer h.cancelFuncs.Delete(m.ChannelID)
	defer cancel()

	// React to indicate processing
	if err := s.MessageReactionAdd(m.ChannelID, m.ID, "👀"); err != nil {
		slog.Warn("failed to add reaction", "emoji", "👀", "error", err)
	}

	// Start typing indicator (stops when ctx is cancelled or request completes)
	stopTyping := h.startTyping(ctx, s, m.ChannelID)
	defer stopTyping()

	// Build message with attachments
	attachments := h.downloadAttachments(m.Attachments)

	// Status message: show progress with elapsed time
	preview := m.Content
	if len(preview) > 60 {
		preview = preview[:60] + "..."
	}

	startTime := time.Now()
	info := &requestInfo{started: startTime}
	h.requests.Store(m.ChannelID, info)
	defer h.requests.Delete(m.ChannelID)
	var statusMsgID string
	var lastStatus string
	var cliPID string // display string, e.g. "🚀 CLI started (PID 2762)"
	var lastActivity time.Time
	var toolRunning bool        // true while a Bash/Read/Edit tool is executing
	var streamedResults bool    // true once turn results were sent via TURN_RESULT
	posted := map[string]bool{} // files already posted with a turn's text
	images := newImageBatch()   // pictures the agent opened, to show as it goes
	shownImages := 0
	var tasks []provider.Task // sub-agents and background jobs running now
	var todos []provider.Todo // the agent's checklist
	var steps stepLog         // what the agent did, step by step
	var statusMu sync.Mutex

	// renderStatus draws the progress message: time, the latest steps,
	// what the agent is doing between them, the checklist and the
	// sub-agents. Called with statusMu held.
	renderStatus := func() string {
		elapsed := time.Since(startTime).Truncate(time.Second)
		text := fmt.Sprintf("-# ⏳ %s 경과", elapsed)
		if cliPID != "" {
			text += fmt.Sprintf(" | %s", cliPID)
		}
		lines, hidden := steps.lines(liveSteps, true)
		if hidden > 0 {
			text += fmt.Sprintf("\n-# ⋯ 앞의 %d단계", hidden)
		}
		for _, l := range lines {
			text += "\n-# " + l
		}
		if lastStatus != "" {
			text += "\n-# " + lastStatus
		}
		if !lastActivity.IsZero() {
			idle := time.Since(lastActivity).Truncate(time.Second)
			switch {
			case len(tasks) > 0:
				// Sub-agents report on their own lines below.
			case toolRunning && idle >= 10*time.Second:
				text += fmt.Sprintf(" | 실행 중 %s", idle)
			case !toolRunning && idle > 20*time.Second:
				text += fmt.Sprintf(" | CLI 응답 대기 %s", idle)
			}
			if idle > 10*time.Minute && len(tasks) == 0 {
				// No time limit stops a run; say how to.
				text += " — 멈춘 것 같으면 `!cancel`"
			}
		}
		text += formatTodos(todos) + formatTasks(tasks)
		return truncate(text, 1990)
	}

	// Create initial status message
	initMsg, err := s.ChannelMessageSend(m.ChannelID, fmt.Sprintf("-# ⏳ `%s` 처리 중...", preview))
	if err == nil {
		statusMsgID = initMsg.ID
	}

	// Periodic elapsed time updater
	statusDone := make(chan struct{})
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-statusDone:
				return
			case <-ticker.C:
				statusMu.Lock()
				text := renderStatus()
				if statusMsgID != "" {
					s.ChannelMessageEdit(m.ChannelID, statusMsgID, text)
				}
				statusMu.Unlock()
			}
		}
	}()

	// applyStatus takes one update from the agent: posts its words and
	// pictures, or records progress for the next edit of the status
	// message (dirty). Runs on the status goroutine below, in order.
	dirty := false
	var updates *statusQueue // set below, before any status arrives
	// keepSteps closes the progress message before the agent's words or
	// pictures go out, so the chat reads in order — what the agent did,
	// then what it said: the message becomes the record of the steps that
	// led here, or goes when there were none. A fresh progress message
	// opens below what was posted once there is progress to show
	// (reopenWanted) — not for nothing under the final answer.
	reopenWanted := false
	keepSteps := func() {
		statusMu.Lock()
		id := statusMsgID
		statusMsgID = ""
		record := steps.record()
		steps.cut()
		statusMu.Unlock()
		switch {
		case id == "":
		case len(record) > 0:
			s.ChannelMessageEdit(m.ChannelID, id, "-# "+strings.Join(record, "\n-# "))
		default:
			s.ChannelMessageDelete(m.ChannelID, id)
		}
	}
	wantReopen := func() {
		statusMu.Lock()
		reopenWanted = true
		statusMu.Unlock()
	}
	flushImages := func(reopenAfter bool) {
		paths := images.take()
		if len(paths) == 0 {
			return
		}
		keepSteps()
		n := h.postFiles(s, m.ChannelID, paths, imageCaption(paths), true)
		statusMu.Lock()
		shownImages += n
		statusMu.Unlock()
		if reopenAfter {
			wantReopen()
		}
	}
	applyStatus := func(status string) {
		if status == imageFlushStatus {
			flushImages(true)
			return
		}
		if path, ok := provider.DecodeImage(status); ok {
			statusMu.Lock()
			lastActivity = time.Now()
			statusMu.Unlock()
			switch full, schedule := images.add(path); {
			case full:
				flushImages(true)
			case schedule:
				time.AfterFunc(imageBatchWait, func() { updates.push(imageFlushStatus) })
			}
			return
		}
		// A turn finished while the run continues (steered messages
		// pending) — deliver its text to the channel right away.
		if strings.HasPrefix(status, "TURN_RESULT:") {
			text := strings.TrimPrefix(status, "TURN_RESULT:")
			sent := strings.TrimSpace(text) != ""
			statusMu.Lock()
			lastActivity = time.Now()
			toolRunning = false
			// Only a delivered turn suppresses the final send below —
			// an empty result must not swallow the response.
			if sent {
				streamedResults = true
			}
			statusMu.Unlock()
			if sent {
				// The steps and pictures that led to the text come first.
				keepSteps()
				flushImages(false)
				h.sendLongMessage(s, m.ChannelID, text)
				info.setPosted(text)
				// The pictures the text names go with it, not at the
				// end of the run — which can be much later, when
				// steered messages keep it going.
				var files []string
				statusMu.Lock()
				for _, f := range h.router.FilesFor(m.ChannelID, text, startTime) {
					if !posted[f] && !images.wasShown(f) {
						posted[f] = true
						files = append(files, f)
					}
				}
				statusMu.Unlock()
				h.sendFiles(s, m.ChannelID, files)
				wantReopen()
			}
			return
		}

		statusMu.Lock()
		defer statusMu.Unlock()

		if t, ok := provider.DecodeTodos(status); ok {
			todos = t
			lastActivity = time.Now()
			return
		}
		if t, ok := provider.DecodeTasks(status); ok {
			for _, st := range finishedBackground(tasks, t) {
				steps.add(st)
				dirty = true
			}
			tasks = t
			lastActivity = time.Now()
			return
		}

		// Capture PID from CLI start event, e.g. "🚀 CLI started (PID 2762)"
		if strings.HasPrefix(status, "🚀 CLI started") {
			cliPID = status
			return
		}

		switch step, isStep := provider.DecodeStep(status); {
		case isStep:
			steps.add(step)
			toolRunning = true
			lastStatus = ""
		case strings.HasPrefix(status, "TOOL_START:"):
			toolRunning = true
			lastStatus = strings.TrimPrefix(status, "TOOL_START:")
		case strings.HasPrefix(status, "TOOL_END:"):
			// The step list already says what ran.
			toolRunning = false
			lastStatus = ""
		case status == writingStatus:
			// Reported as the words go out, which the chat already shows:
			// not progress worth an edit, nor a new progress message.
			lastStatus = status
			lastActivity = time.Now()
			return
		default:
			lastStatus = status
		}
		lastActivity = time.Now()
		dirty = true
	}

	// The agent's updates reach Discord through one goroutine, in order.
	// Posting from the agent's own reading loop meant a slow or
	// rate-limited Discord stopped the bot from reading the agent at all
	// — it then missed that the run was over. Updates that pile up meanwhile
	// go out together, with one edit of the status message.
	updates = newStatusQueue()
	updatesDone := make(chan struct{})
	go func() {
		defer close(updatesDone)
		for {
			batch, ok := updates.wait()
			if !ok {
				return
			}
			for _, st := range batch {
				applyStatus(st)
			}
			statusMu.Lock()
			if dirty && statusMsgID == "" && reopenWanted {
				dirty, reopenWanted = false, false
				if msg, err := s.ChannelMessageSend(m.ChannelID, renderStatus()); err == nil {
					statusMsgID = msg.ID
				}
			}
			if dirty && statusMsgID != "" {
				dirty = false
				// Keep the checklist and sub-agents: this edit replaces the ticker's.
				s.ChannelMessageEdit(m.ChannelID, statusMsgID, renderStatus())
			}
			statusMu.Unlock()
		}
	}()

	// Route to LLM
	result := h.router.HandleWithAttachments(ctx, m.ChannelID, m.Content, attachments, updates.push)
	updates.close()
	select {
	case <-updatesDone:
	case <-time.After(2 * time.Minute):
		slog.Warn("discord still posting the agent's updates; finishing the request anyway", "channel", m.ChannelID)
	}
	// Stop the elapsed time updater; the last steps and any pictures
	// opened at the very end stay above the answer.
	close(statusDone)
	keepSteps()
	flushImages(false)

	// Remove processing emoji
	s.MessageReactionRemove(m.ChannelID, m.ID, "👀", s.State.User.ID)

	// If the request was cancelled (!cancel or a restart), discard any
	// result that came back afterwards.
	if ctx.Err() != nil {
		if h.stopping.Load() {
			slog.Info("request interrupted by shutdown", "channel", m.ChannelID)
			s.MessageReactionAdd(m.ChannelID, m.ID, "⏸️")
			s.ChannelMessageSend(m.ChannelID, fmt.Sprintf(
				"-# ⏸️ pigeon-claw 재시작으로 중단됨 (%s 진행) — 다시 켜지면 이어서 진행합니다",
				time.Since(startTime).Truncate(time.Second)))
			return
		}
		slog.Info("request cancelled by user", "channel", m.ChannelID)
		s.MessageReactionAdd(m.ChannelID, m.ID, "🛑")
		return
	}

	// Failover stopped at an agent whose session the channel hasn't
	// chosen: ask, and rerun the message once the user picks.
	if result.Error && result.NeedsSession != "" {
		s.MessageReactionAdd(m.ChannelID, m.ID, "⏸️")
		h.failoverPending.Store(m.ID, &retryInfo{channelID: m.ChannelID, content: m.Content, attachments: m.Attachments})
		if _, err := s.ChannelMessageSendComplex(m.ChannelID, h.sessionChoice(m.ChannelID, modeFailover, result.NeedsSession, m.ID)); err != nil {
			slog.Warn("failed to ask for a failover session", "error", err)
		}
		return
	}

	// Error case: send error message with 🔄 for retry
	if result.Error {
		s.MessageReactionAdd(m.ChannelID, m.ID, "❌")
		text, buttons := h.failureReply(result.Failures)
		for _, f := range result.Failures {
			go h.refreshUsage(s, f.Agent) // often a limit: show where it stands
		}
		if a := result.BusySession; a != "" {
			text = fmt.Sprintf("⚠️ 이 채널의 %s 세션이 다른 프로그램(%s 앱·VS Code·터미널 등)에서 열려 있어 이어갈 수 없습니다. "+
				"거기서 그 대화를 닫고 🔄 를 누르거나, `!model`에서 다른 세션을 고르세요.",
				agentLabel(a), agentLabel(a))
		}
		errMsg, _ := s.ChannelMessageSendComplex(m.ChannelID, &discordgo.MessageSend{Content: text, Components: buttons})
		if errMsg != nil {
			s.MessageReactionAdd(m.ChannelID, errMsg.ID, "🔄")
			h.retryMessages.Store(errMsg.ID, &retryInfo{
				channelID:   m.ChannelID,
				content:     m.Content,
				attachments: m.Attachments,
			})
		}
		return
	}

	// Send screenshot image if present
	if result.ImageData != nil {
		s.ChannelMessageSendComplex(m.ChannelID, &discordgo.MessageSend{
			Files: []*discordgo.File{
				{
					Name:   "screenshot.png",
					Reader: bytes.NewReader(result.ImageData),
				},
			},
		})
	}

	// Send text response — unless turn results were already streamed
	// via TURN_RESULT (result.Text is their concatenation).
	statusMu.Lock()
	streamed := streamedResults
	statusMu.Unlock()
	if result.Text != "" && !streamed {
		h.sendLongMessage(s, m.ChannelID, result.Text)
		info.setPosted(result.Text)
	}
	var files []string
	statusMu.Lock()
	for _, f := range result.Files {
		if !posted[f] && !images.wasShown(f) {
			files = append(files, f)
		}
	}
	sentFiles := len(posted) + shownImages
	statusMu.Unlock()
	sentFiles += h.sendFiles(s, m.ChannelID, files)

	// Close with what the request actually did — elapsed time, cost, and
	// the tools that ran — so a reply never just stops.
	delivered := streamed || result.Text != "" || result.ImageData != nil || sentFiles > 0
	// A long run gets a mention, so finishing reaches the user the way
	// the desktop app's notification does.
	notify := ""
	if time.Since(startTime) >= notifyAfter && m.Author != nil {
		notify = m.Author.ID
	}
	statusMu.Lock()
	record := steps.record()
	statusMu.Unlock()
	h.sendSummary(s, m.ChannelID, result, time.Since(startTime), delivered, notify, record)

	// Status emoji based on what happened
	switch {
	case result.ImageData != nil:
		s.MessageReactionAdd(m.ChannelID, m.ID, "📸") // screenshot
	case result.IsFallback:
		s.MessageReactionAdd(m.ChannelID, m.ID, "⚡") // fallback provider used
	case result.ToolsUsed > 5:
		s.MessageReactionAdd(m.ChannelID, m.ID, "🔧") // heavy tool use
	case result.ToolsUsed > 0:
		s.MessageReactionAdd(m.ChannelID, m.ID, "⚙") // tools used
	case result.TotalTokens > 3000:
		s.MessageReactionAdd(m.ChannelID, m.ID, "📝") // long response
	default:
		s.MessageReactionAdd(m.ChannelID, m.ID, "✅") // simple success
	}
}

func (h *Handler) downloadAttachments(attachments []*discordgo.MessageAttachment) []provider.ContentPart {
	var parts []provider.ContentPart

	for _, att := range attachments {
		// Check if it's an image
		if !imageContentTypes[att.ContentType] {
			// Non-image attachment: add as text description
			parts = append(parts, provider.ContentPart{
				Type: provider.ContentText,
				Text: fmt.Sprintf("[Attachment: %s (%s, %d bytes)]", att.Filename, att.ContentType, att.Size),
			})
			continue
		}

		// Skip very large images
		if att.Size > maxImageDownload {
			parts = append(parts, provider.ContentPart{
				Type: provider.ContentText,
				Text: fmt.Sprintf("[Image too large: %s (%d bytes, max %d)]", att.Filename, att.Size, maxImageDownload),
			})
			continue
		}

		// Download image
		resp, err := http.Get(att.URL)
		if err != nil {
			slog.Warn("failed to download attachment", "url", att.URL, "error", err)
			continue
		}
		defer resp.Body.Close()

		data, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxImageDownload)))
		if err != nil {
			slog.Warn("failed to read attachment", "url", att.URL, "error", err)
			continue
		}

		parts = append(parts, provider.ContentPart{
			Type:      provider.ContentImage,
			ImageData: data,
			MimeType:  att.ContentType,
		})
		slog.Debug("downloaded attachment", "filename", att.Filename, "size", len(data))
	}

	return parts
}

// removedCommands says where the commands that are gone went.
var removedCommands = map[string]string{
	"!claude":  "에이전트와 모델은 `!model` 메뉴에서 고르세요.",
	"!codex":   "에이전트와 모델은 `!model` 메뉴에서 고르세요.",
	"!gemini":  "Gemini 모델은 `!model` 메뉴의 Antigravity에 있습니다.",
	"!new":     "새 세션은 `!model` 맨 아래 세션 메뉴에서 시작하세요.",
	"!session": "세션은 `!model` 맨 아래 세션 메뉴에서 고르세요.",
}

func (h *Handler) handleBuiltinCommand(s *discordgo.Session, m *discordgo.MessageCreate) bool {
	content := strings.TrimSpace(m.Content)

	switch {
	case content == "!help":
		s.ChannelMessageSend(m.ChannelID, h.msgs.Help)
		return true

	case content == "!reset":
		h.router.GetSessions().Reset(m.ChannelID)
		s.ChannelMessageSend(m.ChannelID, h.msgs.SessionReset)
		return true

	case content == "!update":
		go h.handleUpdate(s, m.ChannelID)
		return true

	case content == "!cancel" || content == "!cancel all":
		// Cancelling the running request while its follow-ups go ahead
		// anyway is not what anyone means by cancel — drop those too.
		dropped := h.queueFor(m.ChannelID).drop()
		var parts []string
		if cancel, ok := h.cancelFuncs.LoadAndDelete(m.ChannelID); ok {
			cancel.(context.CancelFunc)()
			parts = append(parts, "현재 요청을 취소했습니다.")
		}
		if dropped > 0 {
			parts = append(parts, fmt.Sprintf("대기 중이던 요청 %d개도 취소했습니다.", dropped))
		}
		// Codex's workers live in its server, not in the request: a plain
		// cancel stops the turn and leaves them working.
		if content == "!cancel all" {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			if n := h.router.StopWorkers(ctx, m.ChannelID); n > 0 {
				parts = append(parts, fmt.Sprintf("서브에이전트 %d개도 멈췄습니다.", n))
			}
			cancel()
		} else if len(parts) > 0 && h.router.AgentFor(m.ChannelID) == "codex-cli" {
			parts = append(parts, "진행 중이던 서브에이전트는 계속 돕니다 — 모두 멈추려면 `!cancel all`.")
		}
		if len(parts) == 0 {
			parts = append(parts, "처리 중인 요청이 없습니다.")
		}
		s.ChannelMessageSend(m.ChannelID, "-# "+strings.Join(parts, " "))
		return true

	case content == "!status":
		h.sendStatus(s, m.ChannelID)
		return true

	case content == "!compact":
		h.queueCompact(s, m.ChannelID)
		return true

	case content == "!model" || strings.HasPrefix(content, "!model "):
		h.sendModelPicker(s, m.ChannelID)
		return true

	case content == "!handoff" || strings.HasPrefix(content, "!handoff "):
		h.requestHandoff(s, m.ChannelID, strings.TrimSpace(strings.TrimPrefix(content, "!handoff")))
		return true

	case content == "!usage":
		h.sendUsage(s, m.ChannelID)
		return true

	case content == "!usage warn on" || content == "!usage warn off":
		s.ChannelMessageSend(m.ChannelID, "-# "+h.setUsageWarnings(strings.HasSuffix(content, "on")))
		return true

	case content == "!channels":
		h.sendChannelList(s, m.ChannelID)
		return true

	case content == "!channel" || strings.HasPrefix(content, "!channel "):
		h.handleChannel(s, m.ChannelID, strings.TrimSpace(strings.TrimPrefix(content, "!channel")))
		return true

	case removedCommands[strings.Fields(content + " x")[0]] != "":
		// Answered here: let through, it would go to the agent as a request.
		s.ChannelMessageSend(m.ChannelID, "-# 없어진 명령입니다. "+removedCommands[strings.Fields(content)[0]])
		return true
	}

	return false
}

func (h *Handler) sendLongMessage(s *discordgo.Session, channelID, text string) {
	if len(text) <= maxDiscordMessage {
		if _, err := s.ChannelMessageSend(channelID, text); err != nil {
			slog.Error("failed to send message", "error", err)
		}
		return
	}

	// Very long output: upload as file
	if len(text) > fileUploadThreshold {
		s.ChannelMessageSendComplex(channelID, &discordgo.MessageSend{
			Content: text[:maxDiscordMessage-50] + "\n\n" + h.msgs.SeeAttachment,
			Files: []*discordgo.File{
				{
					Name:   "response.txt",
					Reader: strings.NewReader(text),
				},
			},
		})
		return
	}

	// Split into chunks, respecting code blocks
	chunks := splitMessage(text, maxDiscordMessage)
	for _, chunk := range chunks {
		if _, err := s.ChannelMessageSend(channelID, chunk); err != nil {
			slog.Error("failed to send chunk", "error", err)
			return
		}
	}
}

func splitMessage(text string, maxLen int) []string {
	var chunks []string
	remaining := text

	for len(remaining) > 0 {
		if len(remaining) <= maxLen {
			chunks = append(chunks, remaining)
			break
		}

		// Find a good split point
		splitAt := maxLen
		// Try to split at a newline
		if idx := strings.LastIndex(remaining[:maxLen], "\n"); idx > maxLen/2 {
			splitAt = idx + 1
		}

		// Check if we're inside a code block
		chunk := remaining[:splitAt]
		openBlocks := strings.Count(chunk, "```")
		if openBlocks%2 != 0 {
			// Unclosed code block — close it and reopen in next chunk
			chunk += "\n```"
			chunks = append(chunks, chunk)
			remaining = "```\n" + remaining[splitAt:]
		} else {
			chunks = append(chunks, chunk)
			remaining = remaining[splitAt:]
		}
	}

	return chunks
}

// snapshotCLIChildren returns a list of "PID  elapsed  command" lines for
// every process still alive in the claude-cli's process group, excluding
// the CLI itself. claude-cli is started with Setpgid=true, so its pgid
// equals its PID; pgrep -g catches children AND grandchildren (e.g., a
// bash -c wrapper's ffmpeg child), plus any backgrounded siblings that
// were launched earlier in the same request.
func snapshotCLIChildren(cliPID int) []string {
	if cliPID <= 0 {
		return nil
	}
	out, err := exec.Command("pgrep", "-g", strconv.Itoa(cliPID)).Output()
	if err != nil {
		return nil
	}

	var lines []string
	selfStr := strconv.Itoa(cliPID)
	for _, pidStr := range strings.Fields(string(out)) {
		if pidStr == selfStr {
			continue // skip claude-cli itself — it's about to be killed
		}
		psOut, err := exec.Command("ps", "-p", pidStr, "-o", "pid=,etime=,command=").Output()
		if err != nil {
			continue
		}
		line := strings.TrimSpace(string(psOut))
		if line == "" {
			continue
		}
		// Trim very long command lines so they fit in Discord code blocks.
		if len(line) > 140 {
			line = line[:137] + "..."
		}
		lines = append(lines, line)
	}
	return lines
}

func (h *Handler) startTyping(ctx context.Context, s *discordgo.Session, channelID string) func() {
	done := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { close(done) }) }
	go func() {
		s.ChannelTyping(channelID)
		ticker := time.NewTicker(typingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.ChannelTyping(channelID)
			}
		}
	}()
	return stop
}

func (h *Handler) OnReactionAdd(s *discordgo.Session, r *discordgo.MessageReactionAdd) {
	// Ignore bot's own reactions
	if r.UserID == s.State.User.ID {
		return
	}
	if r.Emoji.Name != "🔄" {
		return
	}

	val, ok := h.retryMessages.LoadAndDelete(r.MessageID)
	if !ok {
		return
	}
	info := val.(*retryInfo)

	// Take the 🔄 back so the failed message stops looking clickable; it
	// stays in the channel as the anchor the retry reacts on.
	s.MessageReactionRemove(r.ChannelID, r.MessageID, "🔄", s.State.User.ID)

	// Run the retry the same way a message runs — same queue, same cancel
	// support, same reporting. Calling the router directly here would let a
	// retry run beside a normal request, with both resuming one CLI session.
	// Steering is not offered: a retry replaces a failed request, it is not
	// a follow-up to whatever is running now.
	h.dispatch(s, &discordgo.MessageCreate{Message: &discordgo.Message{
		ID:          r.MessageID,
		ChannelID:   r.ChannelID,
		Content:     info.content,
		Author:      &discordgo.User{ID: r.UserID},
		Attachments: info.attachments,
	}}, false)
}

var slashCommands = []*discordgo.ApplicationCommand{
	{Name: "help", Description: "Show available commands"},
	{Name: "reset", Description: "Reset current channel session"},
	{Name: "cancel", Description: "Cancel the current request"},
	{Name: "update", Description: "Update pigeon-claw to the latest release and restart"},
	{Name: "status", Description: "Show providers, models, queue and last error"},
	{Name: "model", Description: "Pick this channel's agent, model and session from a menu"},
	{
		Name:        "handoff",
		Description: "Hand over to another model, with a note from the current agent",
		Options: []*discordgo.ApplicationCommandOption{{
			Type: discordgo.ApplicationCommandOptionString, Name: "model",
			Description: "Model to hand over to (e.g. gpt-5.5, or codex). Empty: pick from a menu",
		}},
	},
	{Name: "channels", Description: "List the channels this bot answers in"},
	{Name: "usage", Description: "Show every agent's subscription usage now"},
	{Name: "compact", Description: "Compact this channel's agent session into a summary to save tokens"},
	{
		Name:        "channel",
		Description: "List, add or remove the channels this bot answers in",
		Options: []*discordgo.ApplicationCommandOption{{
			Type: discordgo.ApplicationCommandOptionString, Name: "args",
			Description: "add <channel id> [mention] | remove <channel id> — empty lists them",
		}},
	},
}

// slashRetries and slashRetryDelay pace the attempts to register the
// slash commands when Discord can't be reached.
var (
	slashRetries    = 5
	slashRetryDelay = 15 * time.Second
)

func (h *Handler) RegisterSlashCommands(s *discordgo.Session) {
	for _, guild := range s.State.Guilds {
		// One call replaces the guild's whole set. Deleting and creating
		// each command on every start used up Discord's daily limit on
		// command creation after a few restarts, and the rate-limited
		// calls then blocked for hours.
		//
		// A dropped connection at start-up would otherwise leave the
		// guild on the old set until the next restart: try again a few
		// times, waiting longer each time.
		var err error
		for try := 0; try < slashRetries; try++ {
			if try > 0 {
				time.Sleep(time.Duration(try) * slashRetryDelay)
			}
			if _, err = s.ApplicationCommandBulkOverwrite(s.State.User.ID, guild.ID, slashCommands); err == nil {
				break
			}
			slog.Warn("failed to register slash commands", "guild", guild.ID, "try", try+1, "error", err)
		}
		if err != nil {
			continue
		}
		slog.Info("slash commands registered", "guild", guild.ID, "count", len(slashCommands))
	}
}

func (h *Handler) OnInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i.Type != discordgo.InteractionApplicationCommand && i.Type != discordgo.InteractionMessageComponent &&
		i.Type != discordgo.InteractionModalSubmit {
		return
	}

	// Same reasoning as OnMessageCreate: a redelivered interaction would
	// run the slash command a second time.
	if h.dedupe != nil && !h.dedupe.firstTime(i.ID) {
		slog.Warn("dropping duplicate interaction event", "interaction", i.ID)
		return
	}

	// Slash commands were exempt from the channel filter that messages go
	// through, so an instance configured for other channels still answered
	// them here — the bot appeared to reply twice to /status while
	// replying once to ordinary messages. Check before acknowledging,
	// so a foreign instance stays out of it entirely.
	if _, _, serves := h.channelPolicy(i.ChannelID); !serves {
		return
	}

	// Picking from the model menu answers the interaction itself — it must
	// not go through the deferred-ephemeral path below, which would leave
	// the click unacknowledged.
	if i.Type == discordgo.InteractionModalSubmit {
		if !h.handleFolderModal(s, i) {
			slog.Warn("unhandled modal", "custom_id", i.ModalSubmitData().CustomID)
			h.respondToComponent(s, i, "알 수 없는 동작입니다.")
		}
		return
	}
	if i.Type == discordgo.InteractionMessageComponent {
		if !h.handleModelSelect(s, i) && !h.handleSwitchButton(s, i) && !h.handleSessionSelect(s, i) &&
			!h.handleFolderPicker(s, i) &&
			!h.handleTargetSelect(s, i) && !h.handleHandoffButton(s, i) && !h.handleHandoffSelect(s, i) &&
			!h.handleUsageWarnOff(s, i) {
			// An unanswered interaction shows the user a red "This
			// interaction failed", so answer even when we don't know it.
			slog.Warn("unhandled component interaction", "custom_id", i.MessageComponentData().CustomID)
			h.respondToComponent(s, i, "알 수 없는 동작입니다.")
		}
		return
	}

	// Acknowledge interaction immediately (Discord requires response within 3s).
	// Use ephemeral deferred response so nothing visible shows up — the
	// actual command output is sent via ChannelMessageSend.
	err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Flags: discordgo.MessageFlagsEphemeral,
		},
	})
	if err != nil {
		slog.Warn("interaction ack failed", "error", err)
	}

	// Resolve user from guild member or DM user
	var userID string
	if i.Member != nil {
		userID = i.Member.User.ID
	} else if i.User != nil {
		userID = i.User.ID
	}

	// Build command content: "!name" + first string option (if any)
	cmdData := i.ApplicationCommandData()
	commandText := "!" + cmdData.Name
	for _, opt := range cmdData.Options {
		if opt.Type == discordgo.ApplicationCommandOptionString && opt.StringValue() != "" {
			commandText += " " + opt.StringValue()
			break // only the first string arg
		}
	}

	fake := &discordgo.MessageCreate{
		Message: &discordgo.Message{
			ChannelID: i.ChannelID,
			Content:   commandText,
			Author:    &discordgo.User{ID: userID},
		},
	}

	// Run the command (sends response via ChannelMessageSend)
	h.handleBuiltinCommand(s, fake)

	// Delete the deferred ephemeral response
	s.InteractionResponseDelete(i.Interaction)
}
