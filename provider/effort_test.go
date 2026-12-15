package provider

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const codexModelList = `{"models":[
{"slug":"big","visibility":"list","default_reasoning_level":"medium","supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"ultra"}]},
{"slug":"small","visibility":"list","default_reasoning_level":"low","supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"}]}]}`

func TestCodexEffort(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	c := &CodexCLI{}
	models, err := parseCodexModels([]byte(codexModelList))
	if err != nil {
		t.Fatal(err)
	}
	c.models.refresh(codexModelStamp(), func() ([]ModelInfo, error) { return models, nil })

	levels, known := c.Efforts(context.Background(), "big")
	if !known || !reflect.DeepEqual(levels, []string{"low", "medium", "ultra"}) {
		t.Fatalf("levels = %v, %v", levels, known)
	}
	if _, known := c.Efforts(context.Background(), "gone"); known {
		t.Error("a model that isn't listed has unknown levels")
	}

	if got := c.DefaultEffort("small"); got != "low" {
		t.Errorf("without a config: %q, want the model's own", got)
	}
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte("model = \"big\"\nmodel_reasoning_effort = \"ultra\"\n"), 0644)
	for model, want := range map[string]string{"": "ultra", "big": "ultra", "small": "low"} {
		if got := c.DefaultEffort(model); got != want {
			t.Errorf("default of %q = %q, want %q", model, got, want)
		}
	}
	// A thread keeps its last level, so the default is always named.
	if got := c.effortFor("", "big"); got != "ultra" {
		t.Errorf("nothing picked: %q", got)
	}
	if got := c.effortFor("low", "big"); got != "low" {
		t.Errorf("picked low: %q", got)
	}
	if got := strings.Join(codexArgs("", "big", "low", nil), " "); !strings.Contains(got, `-c model_reasoning_effort="low"`) {
		t.Errorf("exec args: %s", got)
	}
}

func TestFindModelIgnoresTheVariant(t *testing.T) {
	models := []ModelInfo{{ID: "claude-opus-5-5", Efforts: []string{"low"}}}
	if m, ok := findModel(models, "claude-opus-5-5[1m]"); !ok || len(m.Efforts) != 1 {
		t.Errorf("got %+v, %v", m, ok)
	}
	if _, ok := findModel(models, "claude-opus-5"); ok {
		t.Error("a shorter name is another model")
	}
}

func TestClaudeEffortReply(t *testing.T) {
	out := `{"type":"control_response","response":{"subtype":"success","request_id":"models","response":{}}}
{"type":"control_response","response":{"subtype":"success","request_id":"settings","response":{"applied":{"model":"m","effort":"high"}}}}`
	if got := parseClaudeEffort([]byte(out)); got != "high" {
		t.Errorf("effort = %q", got)
	}
	if got := parseClaudeEffort([]byte(strings.ReplaceAll(out, `"high"`, "null"))); got != "" {
		t.Errorf("a model without levels gives %q", got)
	}
}
