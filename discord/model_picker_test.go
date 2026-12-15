package discord

import (
	"context"
	"strings"
	"testing"

	"github.com/tackish/pigeon-claw/config"
	"github.com/tackish/pigeon-claw/prompt"
	"github.com/tackish/pigeon-claw/provider"
	"github.com/tackish/pigeon-claw/router"
	"github.com/tackish/pigeon-claw/session"
)

// Aliases hide which model actually runs, so the picker offers full IDs
// only.
func TestClaudeModelsAreFullIDsNotAliases(t *testing.T) {
	for _, list := range [][]modelChoice{claudeCLIModels} {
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

func TestClaudeModelMayBeUnset(t *testing.T) {
	if _, allowUnset := modelChoicesFor("claude-cli"); !allowUnset {
		t.Fatal("claude-cli runs without --model, so unset must be offered")
	}
}

func TestModelChoicesOnlyForClaudeProviders(t *testing.T) {
	if got, _ := modelChoicesFor("claude-cli"); len(got) == 0 {
		t.Fatal("claude-cli should have a curated list")
	}
	if got, _ := modelChoicesFor("unknown-agent"); got != nil {
		t.Fatalf("providers without a curated list have none to offer, got %v", got)
	}
}

func TestDisplayModelNamesTheDefault(t *testing.T) {
	if got := displayModel(""); got != modelDefaultLabel() {
		t.Fatalf("unpinned model should read as %q, got %q", modelDefaultLabel(), got)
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
	r := router.New([]provider.Provider{p}, session.NewStore(t.TempDir()),
		prompt.NewBuilder(""))
	h := NewHandler(r, nil, nil)
	before := h.offeredModels()
	if h.offeredModels() != before {
		t.Fatal("nothing changed, so the menu should not be edited")
	}
	h.refreshModels()
	if h.offeredModels() == before {
		t.Fatal("a new model should change the menu")
	}
}
