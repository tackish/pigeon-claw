package provider

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// fakeRun is a codexRun whose server calls are recorded, not sent.
func fakeRun(t *testing.T) (*codexRun, *[]string, *[]string) {
	t.Helper()
	var calls, posts []string
	r := &codexRun{
		thread:  "parent",
		q:       newNoteQueue(),
		workers: map[string]*codexWorker{},
		prompts: map[string]string{},
		begun:   true,
		turn:    "t1",
		call: func(_ context.Context, method string, params any) (json.RawMessage, error) {
			b, _ := json.Marshal(params)
			calls = append(calls, method+" "+string(b))
			return json.RawMessage(`{"turn":{"id":"t` + string(rune('1'+len(calls))) + `"}}`), nil
		},
	}
	r.onStatus = func(s string) {
		if strings.HasPrefix(s, "TURN_RESULT:") {
			posts = append(posts, strings.TrimPrefix(s, "TURN_RESULT:"))
		}
	}
	r.tasks = newTaskTracker(r.onStatus)
	return r, &calls, &posts
}

func note(thread, method, params string) codexNote {
	return codexNote{Method: method, Params: json.RawMessage(params), thread: thread}
}

// The turn ends with a worker still running: the run waits; when the
// worker finishes, the agent is asked to report; after that turn it ends.
func TestCodexRunWaitsForWorkersAndAsksForAReport(t *testing.T) {
	r, calls, posts := fakeRun(t)
	ctx := context.Background()
	steps := []codexNote{
		note("parent", "item/completed", `{"item":{"type":"collabAgentToolCall","tool":"spawnAgent","prompt":"run the economy trial","receiverThreadIds":["w1"]}}`),
		note("parent", "item/completed", `{"item":{"type":"subAgentActivity","kind":"started","agentThreadId":"w1","agentPath":"/root/economy"}}`),
		note("parent", "item/completed", `{"item":{"type":"agentMessage","text":"Started the economy worker."}}`),
		note("w1", "item/started", `{"item":{"type":"commandExecution","command":"godot --headless bench"}}`),
	}
	for _, n := range steps {
		if done, err := r.handle(ctx, n); done || err != nil {
			t.Fatalf("ended early: %v %v", done, err)
		}
	}
	if task := r.tasks.tasks["w1"]; task == nil || task.Agent != "economy" || task.Activity != "🔧 godot --headless bench" {
		t.Fatalf("worker not shown: %+v", r.tasks.list())
	}
	if done, _ := r.handle(ctx, note("parent", "turn/completed", `{"turn":{"id":"t1","status":"completed"}}`)); done {
		t.Fatal("the run ended while its worker still ran")
	}
	if done, _ := r.handle(ctx, note("parent", "item/completed", `{"item":{"type":"subAgentActivity","kind":"completed","agentThreadId":"w1","agentPath":"/root/economy"}}`)); done {
		t.Fatal("ended before the report")
	}
	if len(*calls) != 1 || !strings.HasPrefix((*calls)[0], "turn/start") || !strings.Contains((*calls)[0], "economy") {
		t.Fatalf("want a report turn naming the worker, calls: %v", *calls)
	}
	r.handle(ctx, note("parent", "item/completed", `{"item":{"type":"agentMessage","text":"Economy: 13 of 50 left."}}`))
	done, err := r.handle(ctx, note("parent", "turn/completed", `{"turn":{"id":"`+r.turn+`","status":"completed"}}`))
	if !done || err != nil {
		t.Fatalf("the run should end after the report: %v %v", done, err)
	}
	if strings.Join(*posts, "|") != "Started the economy worker.|Economy: 13 of 50 left." {
		t.Fatalf("posts: %q", *posts)
	}
	if len(r.tasks.list()) != 0 {
		t.Fatal("finished worker still listed")
	}
}

// A message arriving while the agent is idle waiting on a worker starts a
// turn; mid-turn it steers that turn. After the run ends it is refused.
func TestCodexRunSteering(t *testing.T) {
	r, calls, _ := fakeRun(t)
	ctx := context.Background()
	if !r.steer("how is it going?") || !strings.HasPrefix((*calls)[0], "turn/steer") || !strings.Contains((*calls)[0], `"expectedTurnId":"t1"`) {
		t.Fatalf("mid-turn steer: %v", *calls)
	}
	r.handle(ctx, note("parent", "item/completed", `{"item":{"type":"subAgentActivity","kind":"started","agentThreadId":"w1","agentPath":"/root/a"}}`))
	r.handle(ctx, note("parent", "item/completed", `{"item":{"type":"agentMessage","text":"ok"}}`))
	r.handle(ctx, note("parent", "turn/completed", `{"turn":{"id":"t1","status":"completed"}}`))
	if !r.steer("and now?") || !strings.HasPrefix((*calls)[1], "turn/start") {
		t.Fatalf("idle steer should start a turn: %v", *calls)
	}
	// Ahead of the request itself it would start the turn in its place.
	r.begun = false
	if n := len(*calls); r.steer("too early") || len(*calls) != n {
		t.Fatal("a message got in before the request")
	}
	r.begun = true
	r.closed = true
	if r.steer("late") {
		t.Fatal("a closed run must refuse")
	}
}

// A failed turn with nothing said is an error; the plan shows as todos.
func TestCodexRunFailureAndPlan(t *testing.T) {
	r, _, _ := fakeRun(t)
	var todos []Todo
	inner := r.onStatus
	r.onStatus = func(s string) {
		if ts, ok := DecodeTodos(s); ok {
			todos = ts
		}
		inner(s)
	}
	ctx := context.Background()
	r.handle(ctx, note("parent", "turn/plan/updated", `{"plan":[{"step":"read","status":"completed"},{"step":"fix","status":"inProgress"}]}`))
	if len(todos) != 2 || todos[1].Status != "in_progress" {
		t.Fatalf("todos: %+v", todos)
	}
	done, err := r.handle(ctx, note("parent", "turn/completed", `{"turn":{"id":"t1","status":"failed","error":{"message":"usage limit reached"}}}`))
	if !done || err == nil || !strings.Contains(err.Error(), "usage limit") {
		t.Fatalf("want the failure: %v %v", done, err)
	}
}
