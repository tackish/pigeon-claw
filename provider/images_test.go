package provider

import (
	"context"
	"encoding/json"
	"testing"
)

// The agent's own picture reads reach the chat; a sub-agent's do not, nor
// files that are not pictures.
func TestClaudeImageReadsReachTheChat(t *testing.T) {
	c := NewClaudeCLI("test-model", "")
	var images []string
	onStatus := func(s string) {
		if p, ok := DecodeImage(s); ok {
			images = append(images, p)
		}
	}
	cmd := streamJSONCmd(
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"/work/out/shot.png"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"/work/main.go"}}]}}`,
		`{"type":"assistant","parent_tool_use_id":"tu1","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"/work/out/sub.png"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"relative.png"}}]}}`,
		`{"type":"result","subtype":"success","result":"done"}`,
	)
	if _, err := c.executeCmd(t.Context(), cmd, onStatus, nil); err != nil {
		t.Fatal(err)
	}
	if len(images) != 1 || images[0] != "/work/out/shot.png" {
		t.Fatalf("images = %v", images)
	}
}

func TestCodexImageItemsReachTheChat(t *testing.T) {
	var images []string
	r, _, _ := fakeRun(t)
	r.onStatus = func(s string) {
		if p, ok := DecodeImage(s); ok {
			images = append(images, p)
		}
	}
	note := func(thread string, item map[string]any) codexNote {
		params, _ := json.Marshal(map[string]any{"item": item})
		return codexNote{Method: "item/completed", Params: params, thread: thread}
	}
	r.handle(context.Background(), note("parent", map[string]any{"type": "imageView", "id": "i1", "path": "/work/look.png"}))
	r.handle(context.Background(), note("parent", map[string]any{"type": "imageGeneration", "id": "i2", "status": "completed", "savedPath": "/work/made.webp"}))
	r.handle(context.Background(), note("worker", map[string]any{"type": "imageView", "id": "i3", "path": "/work/worker.png"}))
	if len(images) != 2 || images[0] != "/work/look.png" || images[1] != "/work/made.webp" {
		t.Fatalf("images = %v", images)
	}
}
