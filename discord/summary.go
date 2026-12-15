package discord

import (
	"fmt"
	"strings"
	"time"

	"github.com/tackish/pigeon-claw/i18n"
	"github.com/tackish/pigeon-claw/router"
)

// maxSummaryTools caps how many distinct tools the footer names, so a long
// agentic run doesn't bury the summary under a tool list.
const maxSummaryTools = 6

// requestHead renders the first footer line: how it ended, how long it
// took, and the tokens it used. Who answered and where follow on their
// own lines (see sendSummary).
func requestHead(result *router.HandleResult, elapsed time.Duration, delivered bool) string {
	// Claiming success under an empty reply is worse than saying nothing:
	// the user reads "완료" and goes looking for an answer that was never
	// sent. Providers can return success with no content.
	head := i18n.T("✅ Done")
	if !delivered {
		head = i18n.T("⚠️ Done — the reply is empty")
	}
	parts := []string{head, elapsed.Truncate(time.Second).String()}
	if result.TotalTokens > 0 {
		parts = append(parts, fmt.Sprintf("%s tokens", formatCount(result.TotalTokens)))
	}
	return strings.Join(parts, " | ")
}

// formatTools renders the tool breakdown, e.g. "🔧 Bash ×5 · Read ×3 (+2 more)".
// Falls back to a bare count for providers that report no breakdown.
func formatTools(tools []router.ToolUse, total int) string {
	if len(tools) == 0 {
		if total > 0 {
			return "🔧 " + i18n.F("tool ×%d", total)
		}
		return ""
	}

	shown := tools
	hidden := 0
	if len(shown) > maxSummaryTools {
		hidden = len(shown) - maxSummaryTools
		shown = shown[:maxSummaryTools]
	}

	names := make([]string, 0, len(shown))
	for _, t := range shown {
		if t.Count > 1 {
			names = append(names, fmt.Sprintf("%s ×%d", t.Name, t.Count))
			continue
		}
		names = append(names, t.Name)
	}

	out := "🔧 " + strings.Join(names, " · ")
	if hidden > 0 {
		out += fmt.Sprintf(" (+%d more)", hidden)
	}
	return out
}

// formatCount abbreviates large token counts: 1234 → "1.2k".
func formatCount(n int) string {
	if n < 1000 {
		return fmt.Sprintf("%d", n)
	}
	return fmt.Sprintf("%.1fk", float64(n)/1000)
}
