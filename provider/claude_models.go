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
	c.relearnEfforts(ctx)
	return c.models.refresh("", func() ([]ModelInfo, error) { return fetchClaudeModels(ctx) })
}

func fetchClaudeModels(ctx context.Context) ([]ModelInfo, error) {
	out, err := askClaude(ctx, claudeInitRequest)
	if models := parseClaudeModels(out); len(models) > 0 {
		return models, nil
	}
	if err == nil {
		err = errors.New("no model list in the reply")
	}
	return nil, fmt.Errorf("claude models: %w", err)
}

// claudeSettingsRequest asks what the session would run on.
const claudeSettingsRequest = `{"type":"control_request","request_id":"settings","request":{"subtype":"get_settings"}}` + "\n"

// fetchClaudeEffort asks which thinking level Claude Code runs model at when
// none is given, "" if the model has none.
func fetchClaudeEffort(ctx context.Context, model string) (string, error) {
	out, err := askClaude(ctx, claudeInitRequest+claudeSettingsRequest, "--model", model)
	if effort := parseClaudeEffort(out); effort != "" {
		return effort, nil
	}
	return "", err
}

func parseClaudeEffort(out []byte) string {
	for _, line := range strings.Split(string(out), "\n") {
		var ev struct {
			Type     string `json:"type"`
			Response struct {
				ID       string `json:"request_id"`
				Response struct {
					Applied struct {
						Effort string `json:"effort"`
					} `json:"applied"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(line), &ev) == nil && ev.Type == "control_response" && ev.Response.ID == "settings" {
			return ev.Response.Response.Applied.Effort
		}
	}
	return ""
}

// askClaude puts control requests to Claude Code and returns what it
// answered. Nothing reaches the model, and no session is left behind.
func askClaude(ctx context.Context, requests string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, findClaudeBin(), append([]string{"-p",
		"--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--no-session-persistence",
		// The user's hooks are for their sessions, not for looking up a list.
		"--settings", `{"disableAllHooks":true}`}, args...)...)
	cmd.Dir = agentWorkDir()
	cmd.Env = agentEnv()
	cmd.Stdin = strings.NewReader(requests)
	return cmd.Output()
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

						Efforts []string `json:"supportedEffortLevels"`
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
			models = append(models, ModelInfo{ID: id, Desc: desc, Efforts: m.Efforts})
		}
	}
	return models
}
