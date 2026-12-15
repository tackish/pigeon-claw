package discord

import (
	"fmt"
	"strings"
	"time"

	"github.com/tackish/pigeon-claw/i18n"
	"github.com/tackish/pigeon-claw/provider"
)

// maxTaskLines caps how many sub-agents the status message lists.
const maxTaskLines = 10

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
		head = append(head, i18n.F("%d sub-agents", agents))
	}
	if n := len(tasks) - agents; n > 0 {
		head = append(head, i18n.F("%d commands", n))
	}
	if bg > 0 {
		head = append(head, i18n.F("%d in the background", bg))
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
			who = i18n.T(map[string]string{"shell": "command", "agent": "agent"}[t.Kind])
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
		sb.WriteString("\n-# └ … " + i18n.F("%d more", n))
	}
	return sb.String()
}

// maxTodoLines caps how many checklist items the status message lists.
const maxTodoLines = 8

// formatTodos renders the agent's checklist for the status message, the
// way the desktop app shows its task list:
//
//	📋 할 일 2/4
//	✅ 의존성 추가
//	▶ 테스트 실행 중
//	▫ 문서 갱신
//
// A long list keeps the item in progress in view: finished items scroll
// off the top first.
func formatTodos(todos []provider.Todo) string {
	if len(todos) == 0 {
		return ""
	}
	done := 0
	current := -1
	for i, t := range todos {
		switch t.Status {
		case "completed":
			done++
		case "in_progress":
			if current < 0 {
				current = i
			}
		}
	}
	var sb strings.Builder
	sb.WriteString("\n-# 📋 " + i18n.F("To do %d/%d", done, len(todos)))
	start := 0
	if len(todos) > maxTodoLines && current > 1 {
		start = min(current-1, len(todos)-maxTodoLines)
	}
	end := min(start+maxTodoLines, len(todos))
	if start > 0 {
		sb.WriteString("\n-# ✅ … " + i18n.F("%d done", start))
	}
	for _, t := range todos[start:end] {
		mark := "▫"
		switch t.Status {
		case "completed":
			mark = "✅"
		case "in_progress":
			mark = "▶"
		}
		sb.WriteString("\n-# " + mark + " " + truncate(t.Text, 80))
	}
	if n := len(todos) - end; n > 0 {
		sb.WriteString("\n-# ▫ … " + i18n.F("%d more", n))
	}
	return sb.String()
}
