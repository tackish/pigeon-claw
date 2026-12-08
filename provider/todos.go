package provider

import (
	"encoding/json"
	"strings"
)

// Todo is one item of the checklist an agent keeps while it works
// (Claude's TodoWrite, Codex's plan).
type Todo struct {
	Text   string `json:"text"`
	Status string `json:"status"` // "pending", "in_progress" or "completed"
}

// TodosStatusPrefix marks a status update carrying the agent's checklist as
// JSON; see DecodeTodos.
const TodosStatusPrefix = "TODOS:"

// DecodeTodos reads a TodosStatusPrefix status. ok is false for any other.
func DecodeTodos(status string) (todos []Todo, ok bool) {
	if !strings.HasPrefix(status, TodosStatusPrefix) {
		return nil, false
	}
	json.Unmarshal([]byte(strings.TrimPrefix(status, TodosStatusPrefix)), &todos)
	return todos, true
}

func emitTodos(onStatus StatusCallback, todos []Todo) {
	if onStatus == nil || todos == nil {
		return
	}
	b, _ := json.Marshal(todos)
	onStatus(TodosStatusPrefix + string(b))
}

// claudeTodos reads a TodoWrite call: the whole list, every time. The item
// being worked on is shown by its activeForm ("Running tests").
func claudeTodos(input json.RawMessage) []Todo {
	var in struct {
		Todos []struct {
			Content    string `json:"content"`
			Status     string `json:"status"`
			ActiveForm string `json:"activeForm"`
		} `json:"todos"`
	}
	if json.Unmarshal(input, &in) != nil {
		return nil
	}
	todos := make([]Todo, 0, len(in.Todos))
	for _, t := range in.Todos {
		text := t.Content
		if t.Status == "in_progress" && t.ActiveForm != "" {
			text = t.ActiveForm
		}
		todos = append(todos, Todo{Text: text, Status: t.Status})
	}
	return todos
}

// codexTodos reads a todo_list item from `codex exec --json`. Codex marks
// items only done or not; the first one not done is the one in progress.
func codexTodos(item json.RawMessage) []Todo {
	var in struct {
		Items []struct {
			Text      string `json:"text"`
			Completed bool   `json:"completed"`
		} `json:"items"`
	}
	if json.Unmarshal(item, &in) != nil {
		return nil
	}
	todos := make([]Todo, 0, len(in.Items))
	current := false
	for _, t := range in.Items {
		status := "completed"
		if !t.Completed {
			status = "pending"
			if !current {
				status, current = "in_progress", true
			}
		}
		todos = append(todos, Todo{Text: t.Text, Status: status})
	}
	return todos
}
