package discord

import (
	"fmt"
	"strings"
	"time"

	"github.com/tackish/pigeon-claw/provider"
)

// maxTaskLines caps how many sub-agents the status message lists.
const maxTaskLines = 6

// formatTasks renders a run's live sub-agents and background jobs for the
// status message:
//
//	🧵 서브에이전트 2개 · 백그라운드 1개
//	├ general-purpose · 실험 A — Running Bash (2m10s, tool 5)
//	└ shell · npm test (40s)
func formatTasks(tasks []provider.Task) string {
	if len(tasks) == 0 {
		return ""
	}
	agents, bg := 0, 0
	for _, t := range tasks {
		if t.Kind == "agent" {
			agents++
		}
		if t.Background {
			bg++
		}
	}
	var head []string
	if agents > 0 {
		head = append(head, fmt.Sprintf("서브에이전트 %d개", agents))
	}
	if n := len(tasks) - agents; n > 0 {
		head = append(head, fmt.Sprintf("명령 %d개", n))
	}
	if bg > 0 {
		head = append(head, fmt.Sprintf("백그라운드 %d개", bg))
	}
	var sb strings.Builder
	sb.WriteString("\n-# 🧵 " + strings.Join(head, " · "))
	shown := tasks
	if len(shown) > maxTaskLines {
		shown = shown[:maxTaskLines]
	}
	for i, t := range shown {
		branch := "├"
		if i == len(shown)-1 && len(tasks) <= maxTaskLines {
			branch = "└"
		}
		who := t.Agent
		if who == "" {
			who = map[string]string{"shell": "명령", "agent": "에이전트"}[t.Kind]
		}
		line := who
		if t.Description != "" {
			line += " · " + truncate(t.Description, 60)
		}
		if t.Activity != "" && t.Activity != t.Description {
			line += " — " + truncate(t.Activity, 60)
		}
		var meta []string
		if !t.Started.IsZero() {
			meta = append(meta, time.Since(t.Started).Truncate(time.Second).String())
		}
		if t.Tools > 0 {
			meta = append(meta, fmt.Sprintf("tool %d", t.Tools))
		}
		if len(meta) > 0 {
			line += " (" + strings.Join(meta, ", ") + ")"
		}
		sb.WriteString("\n-# " + branch + " " + line)
	}
	if n := len(tasks) - len(shown); n > 0 {
		sb.WriteString(fmt.Sprintf("\n-# └ … %d개 더", n))
	}
	return sb.String()
}
