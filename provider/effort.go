package provider

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// EffortLister is implemented by agents whose models can be told how hard
// to think. Which levels there are differs per model, so the CLI is asked.
type EffortLister interface {
	// Efforts are the levels model can run at, lowest first; none when it
	// has no such setting. known is false when the CLI didn't say.
	Efforts(ctx context.Context, model string) (levels []string, known bool)
	// DefaultEffort is the level model runs at when none is picked, ""
	// if that can't be told. It never waits for the CLI.
	DefaultEffort(model string) string
}

// findModel looks id up in a model list. A variant in brackets
// ("claude-opus-5-5[1m]") is the same model to the list.
func findModel(models []ModelInfo, id string) (ModelInfo, bool) {
	base, _, _ := strings.Cut(id, "[")
	for _, m := range models {
		if m.ID == id || m.ID == base {
			return m, true
		}
	}
	return ModelInfo{}, false
}

// Efforts implements EffortLister.
func (c *ClaudeCLI) Efforts(ctx context.Context, model string) ([]string, bool) {
	if model == "" {
		model = firstOf(c.Model(), c.DefaultModel())
	}
	models, err := c.ListModels(ctx)
	if err != nil {
		return nil, false
	}
	m, ok := findModel(models, model)
	if ok && len(m.Efforts) > 0 && c.DefaultEffort(model) == "" {
		c.learnEffort(ctx, model)
	}
	return m.Efforts, ok
}

// DefaultEffort is the level Claude Code said it runs model at by itself —
// its settings and the model's own default both count.
func (c *ClaudeCLI) DefaultEffort(model string) string {
	if model == "" {
		model = firstOf(c.Model(), c.DefaultModel())
	}
	c.effortMu.Lock()
	defer c.effortMu.Unlock()
	return c.efforts[model]
}

// learnEffort asks Claude Code what level it runs model at, and keeps it.
func (c *ClaudeCLI) learnEffort(ctx context.Context, model string) {
	effort, err := fetchClaudeEffort(ctx, model)
	if err != nil || effort == "" {
		slog.Debug("claude default effort unknown", "model", model, "error", err)
		return
	}
	c.effortMu.Lock()
	defer c.effortMu.Unlock()
	if c.efforts == nil {
		c.efforts = map[string]string{}
	}
	c.efforts[model] = effort
}

// relearnEfforts asks again for the models asked about before: the user's
// settings may have changed.
func (c *ClaudeCLI) relearnEfforts(ctx context.Context) {
	c.effortMu.Lock()
	var models []string
	for m := range c.efforts {
		models = append(models, m)
	}
	c.effortMu.Unlock()
	for _, m := range models {
		c.learnEffort(ctx, m)
	}
}

// Efforts implements EffortLister.
func (c *CodexCLI) Efforts(ctx context.Context, model string) ([]string, bool) {
	if model == "" {
		model = firstOf(c.Model(), c.DefaultModel())
	}
	models, err := c.ListModels(ctx)
	if err != nil {
		return nil, false
	}
	m, ok := findModel(models, model)
	return m.Efforts, ok
}

// DefaultEffort is the level in Codex's config.toml where the model has it,
// else the model's own default.
func (c *CodexCLI) DefaultEffort(model string) string {
	if model == "" {
		model = firstOf(c.Model(), c.DefaultModel())
	}
	var set string
	if data, err := os.ReadFile(filepath.Join(codexDir(), "config.toml")); err == nil {
		set = tomlTopLevel(string(data), "model_reasoning_effort")
	}
	m, ok := findModel(c.models.known(), model)
	if set != "" && (!ok || slices.Contains(m.Efforts, set)) {
		return set
	}
	return m.DefaultEffort
}

// effortFor is the level a turn asks Codex for. The default is named too:
// a thread keeps the level of its last turn, so leaving it out would go on
// with one picked earlier.
func (c *CodexCLI) effortFor(picked, model string) string {
	if picked != "" {
		return picked
	}
	return c.DefaultEffort(model)
}

// EffortOf is the level p runs model at: picked, or its default; "" for an
// agent without the setting.
func EffortOf(p Provider, picked, model string) string {
	l, ok := p.(EffortLister)
	if !ok {
		return ""
	}
	if picked != "" {
		return picked
	}
	return l.DefaultEffort(model)
}

// EffortsOf is the levels p offers for model; known is false when it has no
// such setting or could not be asked.
func EffortsOf(p Provider, model string) (levels []string, known bool) {
	l, ok := p.(EffortLister)
	if !ok {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	return l.Efforts(ctx, model)
}
