package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Task is a sub-agent or background job an agent's run started.
type Task struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`            // "agent" or "shell"
	Agent       string    `json:"agent,omitempty"` // sub-agent type
	Description string    `json:"desc"`
	Activity    string    `json:"activity,omitempty"` // what it is doing now
	Tools       int       `json:"tools,omitempty"`
	Background  bool      `json:"bg,omitempty"`
	Started     time.Time `json:"started"`
}

// TasksStatusPrefix marks a status update carrying the run's live tasks as
// JSON; see DecodeTasks.
const TasksStatusPrefix = "TASKS:"

// DecodeTasks reads a TasksStatusPrefix status. ok is false for any other.
func DecodeTasks(status string) (tasks []Task, ok bool) {
	if !strings.HasPrefix(status, TasksStatusPrefix) {
		return nil, false
	}
	json.Unmarshal([]byte(strings.TrimPrefix(status, TasksStatusPrefix)), &tasks)
	return tasks, true
}

// taskTracker keeps the sub-agents and background jobs of one run and
// reports every change through onStatus.
type taskTracker struct {
	onStatus StatusCallback
	tasks    map[string]*Task
	order    []string
	// background is the set the CLI last reported as running in the
	// background. While it is not empty the run must stay alive: the
	// agent is waiting to hear back from them.
	background map[string]bool
}

func newTaskTracker(onStatus StatusCallback) *taskTracker {
	return &taskTracker{onStatus: onStatus, tasks: map[string]*Task{}, background: map[string]bool{}}
}

func (t *taskTracker) upsert(id string) *Task {
	if task, ok := t.tasks[id]; ok {
		return task
	}
	task := &Task{ID: id, Kind: "agent", Started: time.Now()}
	t.tasks[id] = task
	t.order = append(t.order, id)
	return task
}

func (t *taskTracker) remove(id string) {
	if _, ok := t.tasks[id]; !ok {
		return
	}
	delete(t.tasks, id)
	for i, v := range t.order {
		if v == id {
			t.order = append(t.order[:i], t.order[i+1:]...)
			break
		}
	}
}

// list returns the live tasks, oldest first.
func (t *taskTracker) list() []Task {
	out := make([]Task, 0, len(t.order))
	for _, id := range t.order {
		out = append(out, *t.tasks[id])
	}
	return out
}

func (t *taskTracker) emit() {
	if t.onStatus == nil {
		return
	}
	b, _ := json.Marshal(t.list())
	t.onStatus(TasksStatusPrefix + string(b))
}

// stop forgets a task the agent stopped itself (TaskStop). Claude does not
// always report a stopped background command as ended, and a run waiting
// to hear back from it would then wait for ever.
func (t *taskTracker) stop(id string) {
	if id == "" {
		return
	}
	_, known := t.tasks[id]
	_, bg := t.background[id]
	if !known && !bg {
		return
	}
	t.remove(id)
	delete(t.background, id)
	t.emit()
}

// pendingList is the background jobs still running, for a check from
// outside the stream (see agentsFinishedOnDisk).
func (t *taskTracker) pendingList() []Task {
	var out []Task
	for id := range t.background {
		if task, ok := t.tasks[id]; ok {
			out = append(out, *task)
		} else {
			out = append(out, Task{ID: id})
		}
	}
	return out
}

// pendingBackground is how many background jobs are still running.
func (t *taskTracker) pendingBackground() int { return len(t.background) }

// endTurn drops foreground tasks: a turn only ends once they are done.
func (t *taskTracker) endTurn() {
	changed := false
	for _, id := range append([]string(nil), t.order...) {
		if !t.tasks[id].Background && !t.background[id] {
			t.remove(id)
			changed = true
		}
	}
	if changed {
		t.emit()
	}
}

// claudeTaskEvent is the part of Claude's system events about tasks.
type claudeTaskEvent struct {
	Subtype        string `json:"subtype"`
	TaskID         string `json:"task_id"`
	TaskType       string `json:"task_type"`
	SubagentType   string `json:"subagent_type"`
	Description    string `json:"description"`
	IsBackgrounded bool   `json:"is_backgrounded"`
	StartTime      int64  `json:"start_time"`
	Status         string `json:"status"`
	LastToolName   string `json:"last_tool_name"`
	Usage          struct {
		ToolUses int `json:"tool_uses"`
	} `json:"usage"`
	Patch struct {
		Status string `json:"status"`
	} `json:"patch"`
	Tasks []struct {
		TaskID       string `json:"task_id"`
		TaskType     string `json:"task_type"`
		SubagentType string `json:"subagent_type"`
		Description  string `json:"description"`
		StartTime    int64  `json:"start_time"`
	} `json:"tasks"`
}

func taskKind(taskType string) string {
	if strings.Contains(taskType, "bash") || strings.Contains(taskType, "shell") {
		return "shell"
	}
	return "agent"
}

func msTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Now()
	}
	return time.UnixMilli(ms)
}

// handleClaude applies one of Claude's system events (task_started,
// task_progress, task_updated, task_notification,
// background_tasks_changed). Reports whether it was about tasks.
func (t *taskTracker) handleClaude(raw []byte) bool {
	var ev claudeTaskEvent
	if json.Unmarshal(raw, &ev) != nil {
		return false
	}
	switch ev.Subtype {
	case "task_started":
		task := t.upsert(ev.TaskID)
		task.Kind = taskKind(ev.TaskType)
		task.Agent = ev.SubagentType
		task.Description = ev.Description
		task.Background = ev.IsBackgrounded
		task.Started = msTime(ev.StartTime)
	case "task_progress":
		task := t.upsert(ev.TaskID)
		if task.Description == "" {
			task.Description = ev.Description
		}
		if task.Agent == "" {
			task.Agent = ev.SubagentType
		}
		task.Activity = ev.Description
		task.Tools = ev.Usage.ToolUses
	case "task_updated":
		switch ev.Patch.Status {
		case "", "running", "pending":
			return true
		}
		t.remove(ev.TaskID)
		delete(t.background, ev.TaskID)
	case "task_notification":
		t.remove(ev.TaskID)
		delete(t.background, ev.TaskID)
	case "background_tasks_changed":
		running := map[string]bool{}
		for _, bt := range ev.Tasks {
			running[bt.TaskID] = true
			task := t.upsert(bt.TaskID)
			task.Background = true
			task.Kind = taskKind(bt.TaskType)
			if bt.SubagentType != "" {
				task.Agent = bt.SubagentType
			}
			if task.Description == "" {
				task.Description = bt.Description
			}
			if bt.StartTime > 0 {
				task.Started = msTime(bt.StartTime)
			}
		}
		for id := range t.background {
			if !running[id] {
				t.remove(id)
			}
		}
		t.background = running
	default:
		return false
	}
	t.emit()
	return true
}

// codexCollabItem is Codex's record of a sub-agent call (spawn_agent,
// send_input, wait, close_agent).
type codexCollabItem struct {
	Tool         string   `json:"tool"`
	Prompt       string   `json:"prompt"`
	Status       string   `json:"status"`
	ReceiverIDs  []string `json:"receiver_thread_ids"`
	AgentsStates map[string]struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	} `json:"agents_states"`
}

// handleCodex applies a collab_tool_call item. Codex runs its sub-agents
// inside the turn, so they never outlive the run.
func (t *taskTracker) handleCodex(raw json.RawMessage, completed bool) {
	var it codexCollabItem
	if json.Unmarshal(raw, &it) != nil {
		return
	}
	changed := false
	switch it.Tool {
	case "spawn_agent":
		if completed {
			for _, id := range it.ReceiverIDs {
				task := t.upsert(id)
				task.Description = firstLine(it.Prompt)
				changed = true
			}
		}
	case "close_agent":
		if completed {
			for _, id := range it.ReceiverIDs {
				t.remove(id)
				changed = true
			}
		}
	}
	for id, st := range it.AgentsStates {
		switch st.Status {
		case "completed", "errored", "shutdown", "not_found", "closed", "failed":
			t.remove(id)
		default:
			t.upsert(id).Activity = st.Status
		}
		changed = true
	}
	if changed {
		t.emit()
	}
}

// agentsFinishedOnDisk reports whether every pending task is a sub-agent
// that Claude has recorded as finished. Claude keeps a record per
// sub-agent next to the session; when the stream never said one ended,
// that record still does, and the run must not wait for it for ever.
func agentsFinishedOnDisk(sessionID string, pending []Task) bool {
	if sessionID == "" || len(pending) == 0 {
		return false
	}
	home, _ := os.UserHomeDir()
	for _, t := range pending {
		if t.Kind != "agent" || t.ID == "" {
			return false
		}
		matches, _ := filepath.Glob(filepath.Join(home, ".claude", "projects", "*", sessionID, "subagents", "agent-"+t.ID+".meta.json"))
		if len(matches) == 0 {
			return false
		}
		var meta struct {
			Finished bool `json:"finished"`
		}
		b, err := os.ReadFile(matches[0])
		if err != nil || json.Unmarshal(b, &meta) != nil || !meta.Finished {
			return false
		}
	}
	return true
}

// taskIDs lists tasks for a log line: "id (kind: description)".
func taskIDs(tasks []Task) []string {
	out := make([]string, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, t.ID+" ("+t.Kind+": "+t.Description+")")
	}
	return out
}
