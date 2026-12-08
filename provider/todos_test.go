package provider

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestClaudeTodosShowTheItemInProgress(t *testing.T) {
	in := json.RawMessage(`{"todos":[
		{"content":"Add deps","status":"completed","activeForm":"Adding deps"},
		{"content":"Run tests","status":"in_progress","activeForm":"Running tests"},
		{"content":"Update docs","status":"pending","activeForm":"Updating docs"}]}`)
	got := claudeTodos(in)
	want := []Todo{{"Add deps", "completed"}, {"Running tests", "in_progress"}, {"Update docs", "pending"}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("item %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestCodexTodoListIsReported(t *testing.T) {
	var todos []Todo
	p := &codexStream{onStatus: func(s string) {
		if t, ok := DecodeTodos(s); ok {
			todos = t
		}
	}}
	p.handle([]byte(`{"type":"item.updated","item":{"id":"item_4","type":"todo_list","items":[{"text":"read code","completed":true},{"text":"fix bug","completed":false},{"text":"test","completed":false}]}}`))
	var marks []string
	for _, t := range todos {
		marks = append(marks, t.Status)
	}
	if strings.Join(marks, ",") != "completed,in_progress,pending" {
		t.Fatalf("todos = %+v", todos)
	}
}

func TestTodoWriteFromClaudeStream(t *testing.T) {
	c := NewClaudeCLI("test-model", "")
	var todos []Todo
	onStatus := func(s string) {
		if t, ok := DecodeTodos(s); ok {
			todos = t
		}
	}
	cmd := streamJSONCmd(
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"TodoWrite","input":{"todos":[{"content":"a","status":"in_progress","activeForm":"doing a"}]}}]}}`,
		`{"type":"assistant","parent_tool_use_id":"tu1","message":{"content":[{"type":"tool_use","name":"TodoWrite","input":{"todos":[{"content":"sub","status":"pending"}]}}]}}`,
		`{"type":"result","subtype":"success","result":"done"}`,
	)
	if _, err := c.executeCmd(t.Context(), cmd, onStatus, nil); err != nil {
		t.Fatal(err)
	}
	if len(todos) != 1 || todos[0].Text != "doing a" {
		t.Fatalf("want the parent's list only, got %+v", todos)
	}
}
