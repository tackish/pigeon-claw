package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// claudeInitRequest opens Claude Code's stream-json session without saying
// anything to the model. The answer lists the models the signed-in account
// can use — what Claude Code's own /model menu shows.
const claudeInitRequest = `{"type":"control_request","request_id":"models","request":{"subtype":"initialize"}}` + "\n"

// ListModels lists the models Claude Code offers this account.
func (c *ClaudeCLI) ListModels(ctx context.Context) ([]ModelInfo, error) {
	return c.models.get("", func() ([]ModelInfo, error) { return fetchClaudeModels(ctx) })
}

// RefreshModels asks Claude Code for its models again.
func (c *ClaudeCLI) RefreshModels(ctx context.Context) error {
	return c.models.refresh("", func() ([]ModelInfo, error) { return fetchClaudeModels(ctx) })
}

func fetchClaudeModels(ctx context.Context) ([]ModelInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, findClaudeBin(), "-p",
		"--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--no-session-persistence",
		// The user's hooks are for their sessions, not for looking up a list.
		"--settings", `{"disableAllHooks":true}`)
	cmd.Dir = agentWorkDir()
	cmd.Env = agentEnv()
	cmd.Stdin = strings.NewReader(claudeInitRequest)
	out, err := cmd.Output()
	if models := parseClaudeModels(out); len(models) > 0 {
		return models, nil
	}
	if err == nil {
		err = errors.New("no model list in the reply")
	}
	return nil, fmt.Errorf("claude models: %w", err)
}

// parseClaudeModels reads the models out of the initialize reply. Entries
// come as aliases ("opus") with the model behind them; the full ID is what
// is offered, once each.
func parseClaudeModels(out []byte) []ModelInfo {
	var models []ModelInfo
	seen := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		var ev struct {
			Type     string `json:"type"`
			Response struct {
				Response struct {
					Models []struct {
						Value       string `json:"value"`
						Resolved    string `json:"resolvedModel"`
						Name        string `json:"displayName"`
						Description string `json:"description"`
					} `json:"models"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil || ev.Type != "control_response" {
			continue
		}
		for _, m := range ev.Response.Response.Models {
			id := firstOf(m.Resolved, m.Value)
			// "default" is what leaving the model unset already means.
			if m.Value == "default" || id == "" || seen[id] {
				continue
			}
			seen[id] = true
			desc := m.Name
			if m.Description != "" {
				desc = strings.TrimPrefix(desc+" — "+m.Description, " — ")
			}
			models = append(models, ModelInfo{ID: id, Desc: desc})
		}
	}
	return models
}
