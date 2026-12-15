package provider

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/tackish/pigeon-claw/i18n"
)

// Step is one thing an agent did — read a file, ran a command, searched —
// said the way a person would, for the progress view and the record left
// under the reply: "📄 main.go 확인", "🔧 웹으로 내보내기".
type Step struct {
	Icon   string `json:"i"`
	Target string `json:"t"`
	Verb   string `json:"v,omitempty"`
	Sub    bool   `json:"s,omitempty"` // done by a sub-agent
	// Added and Removed count the lines a file edit adds and takes out,
	// when the agent says what it changes.
	Added   int `json:"a,omitempty"`
	Removed int `json:"r,omitempty"`
}

// Step verbs. Text puts them in the language's own order: "Read main.go",
// "main.go 확인".
const (
	VerbRead   = "read"
	VerbEdit   = "edit"
	VerbWrite  = "write"
	VerbSearch = "search"
	VerbFind   = "find"
	VerbFetch  = "fetch"
	VerbUse    = "use"
	VerbList   = "list"
	VerbCreate = "create"
	VerbDone   = "done"
)

// verbPhrases are the English phrases for the verbs, %s being the target.
var verbPhrases = map[string]string{
	VerbRead:   "Read %s",
	VerbEdit:   "Edit %s",
	VerbWrite:  "Write %s",
	VerbSearch: "Search %s",
	VerbFind:   "Find %s",
	VerbFetch:  "Fetch %s",
	VerbUse:    "Use %s",
	VerbList:   "List %s",
	VerbCreate: "Create %s",
	VerbDone:   "%s done",
}

// Text says the step: "📄 Read main.go". more counts further targets
// folded into it ("📄 Read a.png and 3 more").
func (s Step) Text(more int) string {
	target := truncateRunes(s.Target, 80)
	if more > 0 {
		target = i18n.F("%s and %d more", target, more)
	}
	t := s.Icon + " " + target
	if phrase, ok := verbPhrases[s.Verb]; ok {
		t = s.Icon + " " + i18n.F(phrase, target)
	} else if s.Verb != "" {
		t += " " + s.Verb // recorded by an older version
	}
	if c := s.LineCounts(); c != "" {
		t += " (" + c + ")"
	}
	return t
}

// LineCounts: "+22 −3", "+22", "" — the parts that are not zero.
func (s Step) LineCounts() string {
	var parts []string
	if s.Added > 0 {
		parts = append(parts, "+"+strconv.Itoa(s.Added))
	}
	if s.Removed > 0 {
		parts = append(parts, "−"+strconv.Itoa(s.Removed))
	}
	return strings.Join(parts, " ")
}

// lineDelta counts the lines an edit from old to new adds and takes out,
// as a diff would: the lines the two do not share in order. Past a size
// where that costs too much, only the lines shared at both ends count.
func lineDelta(old, new string) (added, removed int) {
	a, b := splitLines(old), splitLines(new)
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	if len(a) == 0 || len(b) == 0 || len(a)*len(b) > 4_000_000 {
		return len(b), len(a)
	}
	common := commonLines(a, b)
	return len(b) - common, len(a) - common
}

// commonLines is the length of the longest run of lines a and b share in
// order (not necessarily next to each other).
func commonLines(a, b []string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for i := range a {
		for j := range b {
			switch {
			case a[i] == b[j]:
				cur[j+1] = prev[j] + 1
			case prev[j+1] >= cur[j]:
				cur[j+1] = prev[j+1]
			default:
				cur[j+1] = cur[j]
			}
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func splitLines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// unifiedDiffCounts counts the added and removed lines of a unified diff.
// The "---"/"+++" file headers come before the first hunk; past it, a
// removed "-- comment" line is a line like any other.
func unifiedDiffCounts(diff string) (added, removed int) {
	inHunk := !strings.Contains(diff, "@@")
	for _, l := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(l, "@@"):
			inHunk = true
		case !inHunk:
		case strings.HasPrefix(l, "+"):
			added++
		case strings.HasPrefix(l, "-"):
			removed++
		}
	}
	return added, removed
}

// writeDelta is a whole-file write's change: against the file as it is
// now, when it can be read — the step is reported before the tool runs.
func writeDelta(path, content string) (added, removed int) {
	if path != "" {
		if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() && fi.Size() < 4<<20 {
			if old, err := os.ReadFile(path); err == nil {
				return lineDelta(string(old), content)
			}
		}
	}
	return len(splitLines(content)), 0
}

// StepStatusPrefix marks a status update carrying a Step. A step starts a
// tool, as TOOL_START did.
const StepStatusPrefix = "STEP:"

// DecodeStep reads a step status update.
func DecodeStep(status string) (Step, bool) {
	if !strings.HasPrefix(status, StepStatusPrefix) {
		return Step{}, false
	}
	var s Step
	if json.Unmarshal([]byte(strings.TrimPrefix(status, StepStatusPrefix)), &s) != nil {
		return Step{}, false
	}
	return s, true
}

func emitStep(onStatus StatusCallback, s Step) {
	if onStatus == nil {
		return
	}
	b, _ := json.Marshal(s)
	onStatus(StepStatusPrefix + string(b))
}

// claudeStep describes a Claude Code tool call. TodoWrite has no step: the
// checklist shows it.
func claudeStep(name string, input map[string]any) (Step, bool) {
	str := func(k string) string {
		v, _ := input[k].(string)
		return strings.TrimSpace(v)
	}
	base := func(k string) string {
		if p := str(k); p != "" {
			return filepath.Base(p)
		}
		return ""
	}
	switch name {
	case "TodoWrite":
		return Step{}, false
	case "Bash":
		if d := str("description"); d != "" {
			return Step{Icon: "🔧", Target: d}, true
		}
		return Step{Icon: "🔧", Target: shortCommand(str("command"))}, true
	case "Read":
		return Step{Icon: "📄", Target: base("file_path"), Verb: VerbRead}, true
	case "Edit":
		st := Step{Icon: "✏️", Target: base("file_path"), Verb: VerbEdit}
		if v, _ := input["replace_all"].(bool); !v {
			old, _ := input["old_string"].(string)
			new, _ := input["new_string"].(string)
			st.Added, st.Removed = lineDelta(old, new)
		}
		return st, true
	case "MultiEdit":
		st := Step{Icon: "✏️", Target: base("file_path"), Verb: VerbEdit}
		edits, _ := input["edits"].([]any)
		for _, e := range edits {
			m, _ := e.(map[string]any)
			old, _ := m["old_string"].(string)
			new, _ := m["new_string"].(string)
			a, r := lineDelta(old, new)
			st.Added += a
			st.Removed += r
		}
		return st, true
	case "NotebookEdit":
		return Step{Icon: "✏️", Target: base("notebook_path"), Verb: VerbEdit}, true
	case "Write":
		st := Step{Icon: "📝", Target: base("file_path"), Verb: VerbWrite}
		content, _ := input["content"].(string)
		st.Added, st.Removed = writeDelta(str("file_path"), content)
		return st, true
	case "Grep":
		return Step{Icon: "🔍", Target: "'" + str("pattern") + "'", Verb: VerbSearch}, true
	case "Glob":
		return Step{Icon: "🔍", Target: str("pattern"), Verb: VerbFind}, true
	case "WebSearch":
		return Step{Icon: "🌐", Target: "'" + str("query") + "'", Verb: VerbSearch}, true
	case "WebFetch":
		target := str("url")
		if u, err := url.Parse(target); err == nil && u.Host != "" {
			target = u.Host + u.Path
		}
		return Step{Icon: "🌐", Target: target, Verb: VerbFetch}, true
	case "Task", "Agent":
		return Step{Icon: "🧵", Target: i18n.T("Sub-agent: ") + firstOf(str("description"), str("subagent_type"))}, true
	case "Skill":
		return Step{Icon: "📘", Target: str("skill"), Verb: VerbUse}, true
	}
	if strings.HasPrefix(name, "mcp__") {
		parts := strings.Split(name, "__")
		return Step{Icon: "🔌", Target: parts[len(parts)-1]}, true
	}
	return Step{Icon: "🔧", Target: name}, true
}

// antigravityStep describes an Antigravity CLI tool call. Parameter names
// are agy's own ("Path", "CommandLine"); the ones not seen in practice are
// matched without regard to case or underscores.
func antigravityStep(name string, params map[string]any) Step {
	fold := func(k string) string { return strings.ToLower(strings.ReplaceAll(k, "_", "")) }
	str := func(keys ...string) string {
		for _, k := range keys {
			for have, v := range params {
				if text, ok := v.(string); ok && fold(have) == fold(k) && strings.TrimSpace(text) != "" {
					return strings.TrimSpace(text)
				}
			}
		}
		return ""
	}
	// raw is a parameter's text as given, spaces and all.
	raw := func(keys ...string) (string, bool) {
		for _, k := range keys {
			for have, v := range params {
				if text, ok := v.(string); ok && fold(have) == fold(k) {
					return text, true
				}
			}
		}
		return "", false
	}
	file := ""
	if p := str("Path", "AbsolutePath", "TargetFile", "FilePath", "DirectoryPath", "SearchPath"); p != "" {
		file = filepath.Base(p)
	}
	quoted := func(s string) string {
		if s == "" {
			return ""
		}
		return "'" + s + "'"
	}
	switch name {
	case "run_command":
		return Step{Icon: "🔧", Target: firstOf(shortCommand(str("CommandLine", "Command")), i18n.T("run command"))}
	case "read_file", "view_file":
		return Step{Icon: "📄", Target: firstOf(file, i18n.T("file")), Verb: VerbRead}
	case "write_file", "write_to_file":
		st := Step{Icon: "📝", Target: firstOf(file, i18n.T("file")), Verb: VerbWrite}
		if c, ok := raw("CodeContent", "Content", "FileContent"); ok {
			st.Added, st.Removed = writeDelta(str("Path", "AbsolutePath", "TargetFile", "FilePath"), c)
		}
		return st
	case "edit_file", "replace_file_content", "multi_replace_file_content", "sed_file", "notebook_edit":
		st := Step{Icon: "✏️", Target: firstOf(file, i18n.T("file")), Verb: VerbEdit}
		st.Added, st.Removed = antigravityEditDelta(params)
		return st
	case "grep_search":
		return Step{Icon: "🔍", Target: firstOf(quoted(str("Query", "Pattern")), i18n.T("file contents")), Verb: VerbSearch}
	case "find_by_name":
		return Step{Icon: "🔍", Target: firstOf(str("Pattern", "Query"), i18n.T("file")), Verb: VerbFind}
	case "list_dir":
		return Step{Icon: "📂", Target: firstOf(file, i18n.T("folder")), Verb: VerbList}
	case "search_web":
		return Step{Icon: "🌐", Target: firstOf(quoted(str("Query")), i18n.T("web")), Verb: VerbSearch}
	case "read_url_content", "open_browser_url", "read_browser_page":
		target := str("Url")
		if u, err := url.Parse(target); err == nil && u.Host != "" {
			target = u.Host + u.Path
		}
		return Step{Icon: "🌐", Target: firstOf(target, i18n.T("web page")), Verb: VerbFetch}
	case "generate_image":
		return Step{Icon: "🎨", Target: i18n.T("image"), Verb: VerbCreate}
	case "invoke_subagent", "browser_subagent":
		return Step{Icon: "🧵", Target: i18n.T("Sub-agent: ") + firstOf(str("Role", "TaskName", "Name"), name)}
	case "call_mcp_tool":
		return Step{Icon: "🔌", Target: firstOf(str("ToolName", "Name"), name)}
	}
	if d := str("CommandLine", "Path", "Query", "Pattern", "Url"); d != "" {
		return Step{Icon: "🔧", Target: name + ": " + truncateRunes(d, 60)}
	}
	return Step{Icon: "🔧", Target: firstOf(name, i18n.T("run tool"))}
}

// antigravityEditDelta counts an agy edit's lines, from the text it
// replaces and the text it puts in — given once or as a list of chunks.
func antigravityEditDelta(params map[string]any) (added, removed int) {
	fold := func(k string) string { return strings.ToLower(strings.ReplaceAll(k, "_", "")) }
	get := func(m map[string]any, key string) any {
		for k, v := range m {
			if fold(k) == fold(key) {
				return v
			}
		}
		return nil
	}
	chunks := []map[string]any{params}
	for _, key := range []string{"ReplacementChunks", "Chunks", "Edits"} {
		if list, ok := get(params, key).([]any); ok {
			for _, c := range list {
				if m, ok := c.(map[string]any); ok {
					chunks = append(chunks, m)
				}
			}
		}
	}
	for _, c := range chunks {
		old, _ := get(c, "TargetContent").(string)
		new, _ := get(c, "ReplacementContent").(string)
		if old == "" && new == "" {
			continue
		}
		a, r := lineDelta(old, new)
		added += a
		removed += r
	}
	return added, removed
}

// codexAction is Codex's reading of a shell command (commandActions).
type codexAction struct {
	Type  string `json:"type"` // read, listFiles, search, unknown
	Name  string `json:"name"`
	Path  string `json:"path"`
	Query string `json:"query"`
}

// codexCommandStep describes a Codex shell command, by what Codex says it
// does when it can tell.
func codexCommandStep(command string, actions []codexAction) Step {
	if len(actions) > 0 {
		kind := actions[0].Type
		same := true
		for _, a := range actions {
			same = same && a.Type == kind
		}
		if same {
			switch kind {
			case "read":
				var names []string
				for _, a := range actions {
					names = append(names, firstOf(a.Name, filepath.Base(a.Path)))
				}
				return Step{Icon: "📄", Target: joinNames(names), Verb: VerbRead}
			case "search":
				a := actions[0]
				if a.Query != "" {
					return Step{Icon: "🔍", Target: "'" + a.Query + "'", Verb: VerbSearch}
				}
			case "listFiles":
				return Step{Icon: "📂", Target: firstOf(filepath.Base(actions[0].Path), i18n.T("file")), Verb: VerbList}
			}
		}
	}
	return Step{Icon: "🔧", Target: shortCommand(command)}
}

// fileChange is one file of a Codex edit. Diff is a unified diff for an
// update, and the file's whole text for an add or a delete.
type fileChange struct {
	Path string `json:"path"`
	Diff string `json:"diff"`
	Kind struct {
		Type string `json:"type"`
	} `json:"kind"`
}

// fileChangeStep describes edits to files.
func fileChangeStep(changes []fileChange) Step {
	st := Step{Icon: "✏️", Verb: VerbEdit}
	var names []string
	for _, c := range changes {
		names = append(names, filepath.Base(c.Path))
		switch c.Kind.Type {
		case "add":
			st.Added += len(splitLines(c.Diff))
		case "delete":
			st.Removed += len(splitLines(c.Diff))
		default:
			a, r := unifiedDiffCounts(c.Diff)
			st.Added += a
			st.Removed += r
		}
	}
	st.Target = joinNames(names)
	return st
}

// joinNames lists up to three names, without repeats: "a.go, b.go 외 2개".
func joinNames(names []string) string {
	seen := map[string]bool{}
	var uniq []string
	for _, n := range names {
		if n != "" && !seen[n] {
			seen[n] = true
			uniq = append(uniq, n)
		}
	}
	if len(uniq) <= 3 {
		return strings.Join(uniq, ", ")
	}
	return i18n.F("%s and %d more", strings.Join(uniq[:3], ", "), len(uniq)-3)
}

var (
	shellWrapRe = regexp.MustCompile(`^(?:/\S*/)?(?:ba|z)?sh\s+-l?c\s+`)
	leadingCdRe = regexp.MustCompile(`^cd\s+\S+\s*(?:&&|;)\s*`)
)

// shortCommand trims a shell command to what it is about: no shell
// wrapper, no leading cd, one line, at most 70 characters.
func shortCommand(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if m := shellWrapRe.FindString(cmd); m != "" {
		cmd = strings.TrimSpace(strings.TrimPrefix(cmd, m))
		if len(cmd) >= 2 && (cmd[0] == '\'' || cmd[0] == '"') && cmd[len(cmd)-1] == cmd[0] {
			cmd = cmd[1 : len(cmd)-1]
		}
	}
	cmd = leadingCdRe.ReplaceAllString(cmd, "")
	if i := strings.IndexByte(cmd, '\n'); i >= 0 {
		cmd = cmd[:i] + " …"
	}
	return truncateRunes(cmd, 70)
}

func firstOf(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// ImageStatusPrefix marks a status naming a picture the agent opened or
// made. The chat shows it right away, the way the agent's own app shows a
// picture it looks at, instead of only when its answer names the file.
const ImageStatusPrefix = "IMAGE:"

// DecodeImage reads an ImageStatusPrefix status. ok is false for any other.
func DecodeImage(status string) (path string, ok bool) {
	if !strings.HasPrefix(status, ImageStatusPrefix) {
		return "", false
	}
	return strings.TrimPrefix(status, ImageStatusPrefix), true
}

// emitImage reports a picture the agent opened, if path is one.
func emitImage(onStatus StatusCallback, path string) {
	if onStatus != nil && isImagePath(path) {
		onStatus(ImageStatusPrefix + path)
	}
}

// isImagePath reports whether path names a picture the chat can show.
func isImagePath(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}
