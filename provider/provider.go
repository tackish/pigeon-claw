package provider

import (
	"context"
	"errors"
	"time"
)

// ErrRunFailed marks a request that reached the provider and ended
// without an answer (e.g. the CLI hit its turn limit or aborted
// mid-execution). The session itself is intact, so callers should
// surface the failure rather than rebuilding the session from history.
var ErrRunFailed = errors.New("provider run failed")

// ErrSessionNotFound marks a resume whose target session does not exist
// on the agent's side (deleted, expired, or never written because the
// first run died before saving). It is the only failure that justifies
// starting a new native session — every other error keeps the session.
var ErrSessionNotFound = errors.New("agent session not found")

// ErrSessionBusy means another program (the agent's app, an editor, a
// terminal) has the session open for writing, so it can't be resumed now.
var ErrSessionBusy = errors.New("agent session is open in another program")

type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

type ContentType string

const (
	ContentText  ContentType = "text"
	ContentImage ContentType = "image"
)

type ContentPart struct {
	Type      ContentType
	Text      string
	ImageData []byte // base64-decoded image bytes
	MimeType  string // e.g. "image/png"
}

type Message struct {
	Role       Role
	Content    string        // simple text content
	Parts      []ContentPart // multimodal content (used when non-empty)
	ToolCallID string        // for tool result messages
}

type Tool struct {
	Name        string
	Description string
	Parameters  []ToolParameter
}

type ToolParameter struct {
	Name        string
	Type        string // "string", "integer", etc.
	Description string
	Required    bool
}

type ToolCall struct {
	ID        string
	Name      string
	Arguments map[string]string
}

type TokenUsage struct {
	PromptTokens int
	OutputTokens int
	TotalTokens  int
}

// ToolUse counts how often one tool ran during a request. Used to tell the
// user what work actually happened, not just that something did.
type ToolUse struct {
	Name  string
	Count int
}

type Response struct {
	Content   string
	ToolCalls []ToolCall
	Usage     TokenUsage
	// Tools the provider ran itself, in first-use order. Providers that
	// execute tools on our side (see Executor) leave this empty.
	ToolsRun []ToolUse
	// Model that actually produced this response, when the provider
	// reports one. It can differ from the configured model: nothing is
	// pinned by default, and a run may fall back mid-flight.
	Model string
	// SessionID is the agent's native session the run used. Agents that
	// mint their own IDs (Codex) only reveal it here. Session-aware
	// providers may return a Response carrying it alongside an error, so
	// a run that was cancelled midway still keeps its session.
	SessionID string
	// Limits is the subscription usage the run reported, if any.
	Limits []RateLimit
}

// StatusCallback is called during processing to report intermediate status
type StatusCallback func(status string)

type Provider interface {
	Name() string
	Model() string
	SetModel(model string)
	Send(ctx context.Context, systemPrompt string, messages []Message, tools []Tool) (*Response, error)
	SendWithStatus(ctx context.Context, systemPrompt string, messages []Message, tools []Tool, onStatus StatusCallback) (*Response, error)
	SupportsImages() bool
}

// SessionRequest is one turn sent to an agent that keeps its own
// conversation on disk (Claude Code, Codex, Antigravity CLI).
type SessionRequest struct {
	SystemPrompt string
	Message      string
	Images       []ContentPart
	// SessionID resumes that native session; empty starts a new one.
	SessionID string
	// Name is a new session's name, as the agent's own session list shows
	// it ("" leaves it to the agent). Not every agent can take one.
	Name string
	// Model for this turn; empty means the provider's configured model.
	// Chosen per channel, so it is passed per call rather than set on
	// the shared provider.
	Model    string
	OnStatus StatusCallback
	// Dir is where the agent runs; empty means the home directory. A
	// session taken over from a project runs in that project.
	Dir string
	// KeepPrompt leaves the session's own system prompt alone — for a
	// user's existing session that pigeon-claw only continues.
	KeepPrompt bool
	// Env is added to the agent's environment (e.g. PIGEON_OUTBOX).
	Env []string
}

// SessionAware is an optional interface for agents that persist their
// own sessions. The router sends only the new message each turn and lets
// the agent resume its native session, instead of replaying history.
type SessionAware interface {
	SendWithSession(ctx context.Context, req SessionRequest) (*Response, error)
}

// ModelInfo is one entry an agent offers in the model picker.
type ModelInfo struct {
	ID   string
	Desc string
}

// ModelLister is implemented by agents that can enumerate their models at
// runtime, so the picker follows what the installed CLI actually offers.
type ModelLister interface {
	ListModels(ctx context.Context) ([]ModelInfo, error)
}

// ModelRefresher is a ModelLister that remembers its list. ListModels
// answers from memory; RefreshModels asks the CLI again, which takes
// seconds, so a menu can open at once and be corrected when the answer is
// in.
type ModelRefresher interface {
	ModelLister
	RefreshModels(ctx context.Context) error
}

// Steerable is an optional interface for providers that can inject
// additional user messages into an already-running session request
// (steering), the way Claude Code accepts new input mid-task.
// Steer returns false when there is no live run for the session —
// the caller should fall back to its busy handling.
type Steerable interface {
	Steer(sessionID string, message string) bool
}

// RateLimit is how much of one subscription usage window is spent, as the
// agent CLI reports it.
type RateLimit struct {
	Window      string    // e.g. "5h", "7d", "30d"
	UsedPercent float64   // 0–100
	ResetsAt    time.Time // zero if unknown
	// Scope names the models a window is limited to (e.g. "Fable");
	// empty for the window every model counts against.
	Scope string
}

// UsageReporter reads an agent's current subscription usage without
// running a model turn.
type UsageReporter interface {
	Usage(ctx context.Context) ([]RateLimit, error)
}
