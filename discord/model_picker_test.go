package discord

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tackish/pigeon-claw/config"
	"github.com/tackish/pigeon-claw/executor"
	"github.com/tackish/pigeon-claw/prompt"
	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/router"
	"github.com/tackish/pigeon-claw/session"
)

// Aliases hide which model actually runs, so the picker offers full IDs
// only.
func TestClaudeModelsAreFullIDsNotAliases(t *testing.T) {
	for _, list := range [][]modelChoice{claudeCLIModels, claudeAPIModels} {
		for _, m := range list {
			if !strings.HasPrefix(m.ID, "claude-") {
				t.Fatalf("%q is an alias; the picker must offer full model IDs", m.ID)
			}
			if m.Name != m.ID {
				t.Fatalf("label %q should match the ID %q so the pick is unambiguous", m.Name, m.ID)
			}
		}
	}
}

// The `[1m]` suffix is a claude CLI convention for the 1M-context variant.
// The Messages API rejects it as an unknown model, so it must never reach
// the HTTP provider's menu.
func TestAPIModelsCarryNoCLIOnlySuffix(t *testing.T) {
	for _, m := range claudeAPIModels {
		if strings.Contains(m.ID, "[") {
			t.Fatalf("%q is a CLI-only form and would 404 against the API", m.ID)
		}
	}
}

// The API requires a model on every request, so the provider must not be
// offered the "no model" option.
func TestOnlyTheCLIProviderMayBeUnset(t *testing.T) {
	if _, allowUnset := modelChoicesFor("claude-cli"); !allowUnset {
		t.Fatal("claude-cli runs without --model, so unset must be offered")
	}
	if _, allowUnset := modelChoicesFor("claude"); allowUnset {
		t.Fatal("the HTTP API rejects an empty model, so unset must not be offered")
	}
}

func TestModelChoicesOnlyForClaudeProviders(t *testing.T) {
	if got, _ := modelChoicesFor("claude-cli"); len(got) == 0 {
		t.Fatal("claude-cli should have a curated list")
	}
	if got, _ := modelChoicesFor("ollama"); got != nil {
		t.Fatalf("providers without a curated list have none to offer, got %v", got)
	}
}

func TestDisplayModelNamesTheDefault(t *testing.T) {
	if got := displayModel(""); got != modelDefaultLabel {
		t.Fatalf("unpinned model should read as %q, got %q", modelDefaultLabel, got)
	}
	if got := displayModel("claude-opus-5"); got != "claude-opus-5" {
		t.Fatalf("a pinned model shows as itself, got %q", got)
	}
}

// listingStub is an agent whose CLI reports its models.
type listingStub struct {
	stubAgent
	set    string
	models *[]provider.ModelInfo
	next   []provider.ModelInfo
}

func (a listingStub) Model() string { return a.set }
func (a listingStub) ListModels(context.Context) ([]provider.ModelInfo, error) {
	return *a.models, nil
}
func (a listingStub) RefreshModels(context.Context) error {
	*a.models = a.next
	return nil
}

// The menu follows the CLI's own list, which replaces the built-in one. The
// configured model stays on offer either way, or it could not be picked
// again after changing it.
func TestChoicesFollowTheCLI(t *testing.T) {
	p := listingStub{stubAgent: stubAgent{"claude-cli"}, set: config.DefaultClaudeCLIModel, models: &[]provider.ModelInfo{{ID: "claude-next-9"}}}
	ids := func() string {
		var out []string
		choices, _ := choicesFor(p)
		for _, c := range choices {
			out = append(out, c.ID)
		}
		return strings.Join(out, " ")
	}
	if got, want := ids(), config.DefaultClaudeCLIModel+" claude-next-9"; got != want {
		t.Fatalf("choices = %s, want %s", got, want)
	}
	*p.models = nil
	if got := ids(); !strings.Contains(got, "claude-sonnet-5-5") || strings.Count(got, config.DefaultClaudeCLIModel) != 1 {
		t.Fatalf("with no list from the CLI the built-in one stands in, got %s", got)
	}
}

func TestMenuChangesWithTheRefreshedList(t *testing.T) {
	p := listingStub{stubAgent: stubAgent{"claude-cli"}, models: &[]provider.ModelInfo{{ID: "a"}}, next: []provider.ModelInfo{{ID: "a"}, {ID: "b"}}}
	r := router.New([]provider.Provider{p}, []string{"claude-cli"}, session.NewStore(50, t.TempDir()),
		prompt.NewBuilder("", ""), executor.New(time.Second, 1000), 5, 0)
	h := NewHandler(r, nil, nil, "")
	before := h.offeredModels()
	if h.offeredModels() != before {
		t.Fatal("nothing changed, so the menu should not be edited")
	}
	h.refreshModels()
	if h.offeredModels() == before {
		t.Fatal("a new model should change the menu")
	}
}
