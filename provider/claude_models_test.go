package provider

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// The shape Claude Code 2.1.337 replies with, shortened.
const claudeInitReply = `{"type":"system","subtype":"init"}
{"type":"control_response","response":{"subtype":"success","request_id":"models","response":{"commands":[],"models":[
{"value":"default","resolvedModel":"claude-opus-5-5","displayName":"Default (recommended)","description":"Opus 5.5"},
{"value":"opus","resolvedModel":"claude-opus-5-5","displayName":"Opus 5.5","description":"For complex work","supportsEffort":true,"supportedEffortLevels":["low","max"]},
{"value":"claude-opus-5-5","resolvedModel":"claude-opus-5-5","displayName":"Opus 5.5","description":"again"},
{"value":"claude-opus-5","displayName":"Opus 5"}]}}}`

func TestParseClaudeModels(t *testing.T) {
	// The CLI writes one event per line.
	reply := strings.ReplaceAll(strings.ReplaceAll(claudeInitReply, "[\n", "["), ",\n", ",")
	got := parseClaudeModels([]byte(reply))
	want := []ModelInfo{
		{ID: "claude-opus-5-5", Desc: "Opus 5.5 — For complex work", Efforts: []string{"low", "max"}},
		{ID: "claude-opus-5", Desc: "Opus 5"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("models = %+v, want %+v", got, want)
	}
	if got := parseClaudeModels([]byte("not json\n{}")); got != nil {
		t.Fatalf("no reply should give no models, got %+v", got)
	}
}

func TestModelCacheRefresh(t *testing.T) {
	var m modelCache
	list := func(ids ...string) func() ([]ModelInfo, error) {
		return func() ([]ModelInfo, error) {
			var out []ModelInfo
			for _, id := range ids {
				out = append(out, ModelInfo{ID: id})
			}
			return out, nil
		}
	}
	m.get("", list("old"))
	if got, _ := m.get("", list("new")); got[0].ID != "old" {
		t.Fatalf("a menu opens with what is known, got %+v", got)
	}
	if err := m.refresh("", list("new")); err != nil {
		t.Fatal(err)
	}
	// A failed or empty listing keeps the last good one.
	m.refresh("", func() ([]ModelInfo, error) { return nil, errors.New("offline") })
	m.refresh("", list())
	if got, _ := m.get("", nil); len(got) != 1 || got[0].ID != "new" {
		t.Fatalf("after a refresh: %+v", got)
	}
}
