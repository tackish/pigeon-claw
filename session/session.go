// Package session keeps per-channel conversation state.
//
// A channel is one long conversation. The context of that conversation
// lives in the agents' own session stores (Claude Code, Codex and Gemini
// CLI all persist and resume sessions); this package does not duplicate
// it. What it keeps per channel is:
//
//   - which agent and model the channel uses,
//   - each agent's native session ID, so the same session is resumed on
//     every turn — across restarts, cancels and failures,
//   - a text log of the conversation (user messages and final answers),
//     appended forever and never trimmed. It is what lets the channel
//     switch agents: an agent that missed turns is handed the part of the
//     log it hasn't seen, and an agent whose session is gone is reseeded
//     from the whole log.
//
// API providers, which have no session of their own, still get a sliding
// window of recent messages (Messages).
package session

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tackish/pigeon-claw/provider"
)

// Native is one agent's session in a channel.
type Native struct {
	ID string `json:"id"`
	// Synced is the last log sequence number this session has seen. Log
	// entries after it happened while the channel used another agent.
	Synced int `json:"synced"`
	// Start is the log sequence number the session began at in this channel:
	// what came before belongs to an earlier one.
	Start int `json:"start,omitempty"`
	// Attached marks a session picked from the !model menu rather than
	// started by pigeon-claw. It is the user's own session, continued
	// as-is: pigeon-claw does not put its system prompt on it.
	Attached bool `json:"attached,omitempty"`
	// Dir is the folder the session last ran in ("" = not known). If it
	// ever runs somewhere else, the agent is told before that turn.
	Dir string `json:"dir,omitempty"`
	// Name is the name the user gave a session not started yet; the agent
	// gets it with the first turn.
	Name string `json:"name,omitempty"`
}

// Entry is one line of the channel's conversation log.
type Entry struct {
	Seq   int           `json:"seq"`
	Time  time.Time     `json:"ts"`
	Role  provider.Role `json:"role"`
	Agent string        `json:"agent,omitempty"` // who answered (assistant entries)
	Model string        `json:"model,omitempty"`
	Text  string        `json:"text"`
}

type Session struct {
	mu        sync.Mutex
	ChannelID string `json:"channel_id"`

	// Agent is the provider this channel talks to; empty means the first
	// in PROVIDER_PRIORITY.
	Agent string `json:"agent,omitempty"`
	// Models holds this channel's model per agent. Absent means the
	// agent's configured default.
	Models map[string]string `json:"models,omitempty"`
	// LastDir is the folder the channel's last agent turn ran in. pigeon-
	// claw never picks a folder: a resumed session runs where it was
	// started. A new session starts here, so an agent taking over works on
	// the same repo as the one before it. Empty means home.
	LastDir string `json:"dir,omitempty"`
	// Sessions maps agent name to its native session in this channel.
	Sessions map[string]*Native `json:"sessions,omitempty"`
	// Handoffs holds a handoff note per agent, written by the agent the
	// channel left with !handoff, waiting to go in front of that agent's
	// next message.
	Handoffs map[string]string `json:"handoffs,omitempty"`
	// Seq is the sequence number of the last log entry.
	Seq int `json:"seq"`

	// Messages is a sliding window for API providers without sessions.
	Messages       []provider.Message `json:"messages"`
	ActiveProvider string             `json:"active_provider"`

	// CLISessionID is the pre-multi-agent field for the claude-cli
	// session. Read once and moved into Sessions so an upgrade keeps the
	// running conversation.
	CLISessionID string `json:"cli_session_id,omitempty"`

	maxMessages int
	sessionDir  string
}

type Store struct {
	sessions    sync.Map
	maxMessages int
	sessionDir  string
}

func NewStore(maxMessages int, sessionDir string) *Store {
	if err := os.MkdirAll(sessionDir, 0755); err != nil {
		slog.Error("failed to create session directory", "path", sessionDir, "error", err)
	}
	s := &Store{maxMessages: maxMessages, sessionDir: sessionDir}
	s.loadAll()
	return s
}

func (s *Store) statePath(channelID string) string {
	return filepath.Join(s.sessionDir, fmt.Sprintf("channel_%s.json", channelID))
}

func logPath(dir, channelID string) string {
	return filepath.Join(dir, fmt.Sprintf("channel_%s.log.jsonl", channelID))
}

func (s *Store) GetOrCreate(channelID string) *Session {
	if v, ok := s.sessions.Load(channelID); ok {
		return v.(*Session)
	}
	if sess := s.loadFile(s.statePath(channelID)); sess != nil {
		actual, _ := s.sessions.LoadOrStore(channelID, sess)
		return actual.(*Session)
	}
	sess := &Session{
		ChannelID:   channelID,
		Messages:    make([]provider.Message, 0),
		maxMessages: s.maxMessages,
		sessionDir:  s.sessionDir,
	}
	actual, _ := s.sessions.LoadOrStore(channelID, sess)
	return actual.(*Session)
}

func (s *Store) loadFile(path string) *Session {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var sess Session
	if err := json.Unmarshal(data, &sess); err != nil {
		slog.Warn("failed to parse session file", "file", path, "error", err)
		return nil
	}
	sess.maxMessages = s.maxMessages
	sess.sessionDir = s.sessionDir
	if sess.migrate() {
		sess.save()
	}
	return &sess
}

// migrate moves the legacy claude-cli session ID into Sessions. Reports
// whether anything changed.
func (sess *Session) migrate() bool {
	if sess.CLISessionID == "" {
		return false
	}
	if sess.Sessions == nil {
		sess.Sessions = map[string]*Native{}
	}
	if _, ok := sess.Sessions["claude-cli"]; !ok {
		// The log starts empty at the upgrade, so the session has seen
		// all of it.
		sess.Sessions["claude-cli"] = &Native{ID: sess.CLISessionID, Synced: sess.Seq}
	}
	sess.CLISessionID = ""
	return true
}

func (s *Store) loadAll() {
	entries, err := os.ReadDir(s.sessionDir)
	if err != nil {
		slog.Warn("failed to read session directory", "path", s.sessionDir, "error", err)
		return
	}
	restored := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "channel_") || !strings.HasSuffix(name, ".json") {
			continue
		}
		sess := s.loadFile(filepath.Join(s.sessionDir, name))
		if sess == nil {
			continue
		}
		s.sessions.Store(sess.ChannelID, sess)
		restored++
		slog.Info("restored session",
			"channel", sess.ChannelID,
			"agent", sess.Agent,
			"sessions", len(sess.Sessions),
			"log_entries", sess.Seq,
		)
	}
	slog.Info("session restore complete", "total", restored)
}

// Reset starts the channel's conversation over: native sessions and the
// log are dropped. The agent and model choice stay — reset means a new
// conversation, not new settings. The agents' own session files are left
// alone; they can still be opened with `claude --resume` and the like.
func (s *Store) Reset(channelID string) {
	sess := s.GetOrCreate(channelID)
	sess.mu.Lock()
	sess.Messages = make([]provider.Message, 0)
	sess.ActiveProvider = ""
	sess.Sessions = nil
	sess.Handoffs = nil
	sess.CLISessionID = ""
	sess.Seq = 0
	os.Remove(logPath(sess.sessionDir, sess.ChannelID))
	sess.mu.Unlock()
	sess.save()
}

// --- conversation log ---

// Record appends one entry to the channel's log and returns its sequence
// number.
func (sess *Session) Record(role provider.Role, agent, model, text string) int {
	sess.mu.Lock()
	sess.Seq++
	e := Entry{Seq: sess.Seq, Time: time.Now(), Role: role, Agent: agent, Model: model, Text: text}
	seq := sess.Seq
	if err := appendLog(logPath(sess.sessionDir, sess.ChannelID), e); err != nil {
		slog.Error("failed to append conversation log", "channel", sess.ChannelID, "error", err)
	}
	sess.mu.Unlock()
	sess.save()
	return seq
}

func appendLog(path string, e Entry) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return err
}

// Between returns log entries with after < seq < before, oldest first.
// before <= 0 means no upper bound.
func (sess *Session) Between(after, before int) []Entry {
	sess.mu.Lock()
	path := logPath(sess.sessionDir, sess.ChannelID)
	last := sess.Seq
	sess.mu.Unlock()

	if after >= last || (before > 0 && after+1 >= before) {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var out []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if e.Seq > after && (before <= 0 || e.Seq < before) {
			out = append(out, e)
		}
	}
	return out
}

func (sess *Session) LastSeq() int {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.Seq
}

// --- agent, model and native sessions ---

func (sess *Session) GetAgent() string {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.Agent
}

// SetAgentModel switches the channel to agent and, when setModel is true,
// to model on that agent ("" = the agent's default).
func (sess *Session) SetAgentModel(agent, model string, setModel bool) {
	sess.mu.Lock()
	sess.Agent = agent
	if setModel {
		if sess.Models == nil {
			sess.Models = map[string]string{}
		}
		if model == "" {
			delete(sess.Models, agent)
		} else {
			sess.Models[agent] = model
		}
	}
	sess.mu.Unlock()
	sess.save()
}

// ModelFor returns this channel's model for agent, "" for its default.
func (sess *Session) ModelFor(agent string) string {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.Models[agent]
}

// NativeSession returns agent's session in this channel. ok is false when
// there is no session ID; Synced still applies then — it marks where a
// plain switch to the agent left the log, so a new session doesn't start
// with what came before.
func (sess *Session) NativeSession(agent string) (Native, bool) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	n, ok := sess.Sessions[agent]
	if !ok || n == nil {
		return Native{}, false
	}
	return *n, n.ID != ""
}

// MarkSwitched records a plain switch to agent: it carries on from its own
// session (or a new one) without the turns other agents had. Only
// !handoff brings context across.
func (sess *Session) MarkSwitched(agent string) {
	sess.mu.Lock()
	if sess.Sessions == nil {
		sess.Sessions = map[string]*Native{}
	}
	n := sess.Sessions[agent]
	if n == nil {
		n = &Native{}
		sess.Sessions[agent] = n
	}
	n.Synced = sess.Seq
	if n.ID == "" {
		n.Start = sess.Seq
	}
	sess.mu.Unlock()
	sess.save()
}

// HasSlot reports whether the channel has settled agent's session — an
// existing one attached, a new one chosen, or one it already runs.
func (sess *Session) HasSlot(agent string) bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	_, ok := sess.Sessions[agent]
	return ok
}

// SetSynced moves agent's log pointer: 0 hands it the whole conversation
// on its next turn (failover into a session that wasn't part of it).
func (sess *Session) SetSynced(agent string, seq int) {
	sess.mu.Lock()
	if sess.Sessions == nil {
		sess.Sessions = map[string]*Native{}
	}
	n := sess.Sessions[agent]
	if n == nil {
		n = &Native{}
		sess.Sessions[agent] = n
	}
	n.Synced = seq
	sess.mu.Unlock()
	sess.save()
}

// SetHandoff leaves a handoff note for agent's next message.
func (sess *Session) SetHandoff(agent, note string) {
	sess.mu.Lock()
	if sess.Handoffs == nil {
		sess.Handoffs = map[string]string{}
	}
	sess.Handoffs[agent] = note
	sess.mu.Unlock()
	sess.save()
}

// PendingHandoff returns the note waiting for agent, if any.
func (sess *Session) PendingHandoff(agent string) string {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.Handoffs[agent]
}

// ClearHandoff drops agent's note once it has been delivered.
func (sess *Session) ClearHandoff(agent string) {
	sess.mu.Lock()
	delete(sess.Handoffs, agent)
	sess.mu.Unlock()
	sess.save()
}

// SetNativeSession records agent's session ID and how far into the log it
// has seen.
func (sess *Session) SetNativeSession(agent, id string, synced int) {
	sess.mu.Lock()
	if sess.Sessions == nil {
		sess.Sessions = map[string]*Native{}
	}
	n := &Native{ID: id, Synced: synced}
	if old := sess.Sessions[agent]; old != nil {
		if old.ID == id && id != "" {
			n.Attached, n.Dir = old.Attached, old.Dir
		}
		if old.ID == id || old.ID == "" {
			n.Start = old.Start
		}
		if id == "" {
			n.Name = old.Name // not started yet: still to be named
		}
	}
	sess.Sessions[agent] = n
	sess.mu.Unlock()
	sess.save()
}

// GetLastDir returns the folder the channel's last turn ran in ("" = home).
func (sess *Session) GetLastDir() string {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.LastDir
}

// SetLastDir records the folder a turn ran in.
func (sess *Session) SetLastDir(dir string) {
	sess.mu.Lock()
	changed := sess.LastDir != dir
	sess.LastDir = dir
	sess.mu.Unlock()
	if changed {
		sess.save()
	}
}

// AttachSession puts an existing agent session in agent's slot for this
// channel, noting the folder it was started in. It does not switch the
// channel's agent. The session continues from its own history:
// the channel's log so far counts as seen, so earlier turns with other
// agents are not replayed into it.
func (sess *Session) AttachSession(agent, id, cwd string) {
	sess.mu.Lock()
	if sess.Sessions == nil {
		sess.Sessions = map[string]*Native{}
	}
	sess.Sessions[agent] = &Native{ID: id, Synced: sess.Seq, Start: sess.Seq, Attached: true, Dir: cwd}
	sess.mu.Unlock()
	sess.save()
}

// SetSessionDir records the folder agent's session just ran in.
func (sess *Session) SetSessionDir(agent, dir string) {
	sess.mu.Lock()
	n := sess.Sessions[agent]
	changed := n != nil && n.Dir != dir
	if changed {
		n.Dir = dir
	}
	sess.mu.Unlock()
	if changed {
		sess.save()
	}
}

// StartOver gives agent a new session from its next message on, without
// what was said before. Other agents' sessions in the channel stay.
func (sess *Session) StartOver(agent string) {
	sess.StartOverNamed(agent, "")
}

// StartOverNamed is StartOver for a new session the user named.
func (sess *Session) StartOverNamed(agent, name string) {
	sess.mu.Lock()
	if sess.Sessions == nil {
		sess.Sessions = map[string]*Native{}
	}
	sess.Sessions[agent] = &Native{Synced: sess.Seq, Start: sess.Seq, Name: name}
	sess.mu.Unlock()
	sess.save()
}

// LoseNativeSession forgets the ID of a session that no longer exists on
// the agent's side. Where it began is kept, for its replacement.
func (sess *Session) LoseNativeSession(agent string) {
	sess.mu.Lock()
	if n := sess.Sessions[agent]; n != nil {
		sess.Sessions[agent] = &Native{Synced: n.Synced, Start: n.Start, Name: n.Name}
	}
	sess.mu.Unlock()
	sess.save()
}

// DropNativeSession forgets agent's session, for one that moved to another
// channel.
func (sess *Session) DropNativeSession(agent string) {
	sess.mu.Lock()
	delete(sess.Sessions, agent)
	sess.mu.Unlock()
	sess.save()
}

// NativeSessions returns a copy of every agent session in the channel.
func (sess *Session) NativeSessions() map[string]Native {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	out := make(map[string]Native, len(sess.Sessions))
	for k, v := range sess.Sessions {
		if v != nil && v.ID != "" {
			out[k] = *v
		}
	}
	return out
}

// ChannelsUsing returns the channels whose agent session is id.
func (s *Store) ChannelsUsing(agent, id string) []string {
	var out []string
	s.sessions.Range(func(_, v any) bool {
		sess := v.(*Session)
		if n, ok := sess.NativeSession(agent); ok && n.ID == id {
			out = append(out, sess.ChannelID)
		}
		return true
	})
	return out
}

// --- API-provider window ---

func (sess *Session) Append(msg provider.Message) {
	sess.mu.Lock()
	sess.Messages = append(sess.Messages, msg)
	sess.truncate()
	sess.mu.Unlock()
	sess.save()
}

func (sess *Session) History() []provider.Message {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	msgs := make([]provider.Message, len(sess.Messages))
	copy(msgs, sess.Messages)
	return msgs
}

func (sess *Session) GetActiveProvider() string {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.ActiveProvider
}

func (sess *Session) SetActiveProvider(name string) {
	sess.mu.Lock()
	sess.ActiveProvider = name
	sess.mu.Unlock()
	sess.save()
}

// ExportContext renders the API window as text, for an API provider that
// takes over mid-conversation.
func (sess *Session) ExportContext() string {
	sess.mu.Lock()
	defer sess.mu.Unlock()

	var sb strings.Builder
	sb.WriteString("## Conversation Context (transferred from previous provider)\n\n")
	sb.WriteString("The following is the conversation history. Continue from where it left off.\n\n")
	sb.WriteString("### Message History\n")
	for _, msg := range sess.Messages {
		switch msg.Role {
		case provider.RoleUser:
			sb.WriteString(fmt.Sprintf("- **User**: %s\n", msg.Content))
		case provider.RoleAssistant:
			sb.WriteString(fmt.Sprintf("- **Assistant**: %s\n", msg.Content))
		case provider.RoleTool:
			sb.WriteString(fmt.Sprintf("- **Tool Result** (call_id: %s): %s\n", msg.ToolCallID, msg.Content))
		}
	}
	sb.WriteString("\nPlease continue this conversation.\n")
	return sb.String()
}

func (sess *Session) truncate() {
	if len(sess.Messages) <= sess.maxMessages {
		return
	}
	excess := len(sess.Messages) - sess.maxMessages
	sess.Messages = sess.Messages[excess:]
}

func (sess *Session) save() {
	sess.mu.Lock()
	data, err := json.MarshalIndent(sess, "", "  ")
	dir, ch := sess.sessionDir, sess.ChannelID
	sess.mu.Unlock()

	if err != nil {
		slog.Error("failed to marshal session", "channel", ch, "error", err)
		return
	}
	// Write-then-rename: a crash mid-write must not leave a truncated
	// file, which would lose the channel's session IDs on the next start.
	// A unique temp name, since saves of one channel can overlap.
	path := filepath.Join(dir, fmt.Sprintf("channel_%s.json", ch))
	f, err := os.CreateTemp(dir, fmt.Sprintf(".channel_%s.*.tmp", ch))
	if err != nil {
		slog.Error("failed to save session", "path", path, "error", err)
		return
	}
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		os.Remove(f.Name())
		slog.Error("failed to save session", "path", path, "error", fmt.Sprint(werr, cerr))
		return
	}
	os.Chmod(f.Name(), 0644)
	if err := os.Rename(f.Name(), path); err != nil {
		os.Remove(f.Name())
		slog.Error("failed to save session", "path", path, "error", err)
	}
}
