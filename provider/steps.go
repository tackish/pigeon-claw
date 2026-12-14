package provider

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Step is one thing an agent did — read a file, ran a command, searched —
// said the way a person would, for the progress view and the record left
// under the reply: "📄 main.go 확인", "🔧 웹으로 내보내기".
type Step struct {
	Icon   string `json:"i"`
	Target string `json:"t"`
	Verb   string `json:"v,omitempty"`
	Sub    bool   `json:"s,omitempty"` // done by a sub-agent
}

// Text says the step: "📄 main.go 확인". more counts further targets
// folded into it ("📄 a.png 외 3개 확인").
func (s Step) Text(more int) string {
	t := s.Icon + " " + truncateRunes(s.Target, 80)
	if more > 0 {
		t += " 외 " + strconv.Itoa(more) + "개"
	}
	if s.Verb != "" {
		t += " " + s.Verb
	}
	return t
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
		return Step{Icon: "📄", Target: base("file_path"), Verb: "확인"}, true
	case "Edit", "MultiEdit":
		return Step{Icon: "✏️", Target: base("file_path"), Verb: "수정"}, true
	case "NotebookEdit":
		return Step{Icon: "✏️", Target: base("notebook_path"), Verb: "수정"}, true
	case "Write":
		return Step{Icon: "📝", Target: base("file_path"), Verb: "작성"}, true
	case "Grep":
		return Step{Icon: "🔍", Target: "'" + str("pattern") + "'", Verb: "검색"}, true
	case "Glob":
		return Step{Icon: "🔍", Target: str("pattern"), Verb: "찾기"}, true
	case "WebSearch":
		return Step{Icon: "🌐", Target: "'" + str("query") + "'", Verb: "검색"}, true
	case "WebFetch":
		target := str("url")
		if u, err := url.Parse(target); err == nil && u.Host != "" {
			target = u.Host + u.Path
		}
		return Step{Icon: "🌐", Target: target, Verb: "읽기"}, true
	case "Task", "Agent":
		return Step{Icon: "🧵", Target: "서브에이전트: " + firstOf(str("description"), str("subagent_type"))}, true
	case "Skill":
		return Step{Icon: "📘", Target: str("skill"), Verb: "사용"}, true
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
		return Step{Icon: "🔧", Target: firstOf(shortCommand(str("CommandLine", "Command")), "명령 실행")}
	case "read_file", "view_file":
		return Step{Icon: "📄", Target: firstOf(file, "파일"), Verb: "확인"}
	case "write_file", "write_to_file":
		return Step{Icon: "📝", Target: firstOf(file, "파일"), Verb: "작성"}
	case "edit_file", "replace_file_content", "multi_replace_file_content", "sed_file", "notebook_edit":
		return Step{Icon: "✏️", Target: firstOf(file, "파일"), Verb: "수정"}
	case "grep_search":
		return Step{Icon: "🔍", Target: firstOf(quoted(str("Query", "Pattern")), "파일 내용"), Verb: "검색"}
	case "find_by_name":
		return Step{Icon: "🔍", Target: firstOf(str("Pattern", "Query"), "파일"), Verb: "찾기"}
	case "list_dir":
		return Step{Icon: "📂", Target: firstOf(file, "폴더"), Verb: "목록 보기"}
	case "search_web":
		return Step{Icon: "🌐", Target: firstOf(quoted(str("Query")), "웹"), Verb: "검색"}
	case "read_url_content", "open_browser_url", "read_browser_page":
		target := str("Url")
		if u, err := url.Parse(target); err == nil && u.Host != "" {
			target = u.Host + u.Path
		}
		return Step{Icon: "🌐", Target: firstOf(target, "웹 페이지"), Verb: "읽기"}
	case "generate_image":
		return Step{Icon: "🎨", Target: "그림", Verb: "생성"}
	case "invoke_subagent", "browser_subagent":
		return Step{Icon: "🧵", Target: "서브에이전트: " + firstOf(str("Role", "TaskName", "Name"), name)}
	case "call_mcp_tool":
		return Step{Icon: "🔌", Target: firstOf(str("ToolName", "Name"), name)}
	}
	if d := str("CommandLine", "Path", "Query", "Pattern", "Url"); d != "" {
		return Step{Icon: "🔧", Target: name + ": " + truncateRunes(d, 60)}
	}
	return Step{Icon: "🔧", Target: firstOf(name, "도구 실행")}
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
				return Step{Icon: "📄", Target: joinNames(names), Verb: "확인"}
			case "search":
				a := actions[0]
				if a.Query != "" {
					return Step{Icon: "🔍", Target: "'" + a.Query + "'", Verb: "검색"}
				}
			case "listFiles":
				return Step{Icon: "📂", Target: firstOf(filepath.Base(actions[0].Path), "파일"), Verb: "목록 보기"}
			}
		}
	}
	return Step{Icon: "🔧", Target: shortCommand(command)}
}

// fileChangeStep describes edits to files.
func fileChangeStep(paths []string) Step {
	var names []string
	for _, p := range paths {
		names = append(names, filepath.Base(p))
	}
	return Step{Icon: "✏️", Target: joinNames(names), Verb: "수정"}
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
	return strings.Join(uniq[:3], ", ") + " 외 " + strconv.Itoa(len(uniq)-3) + "개"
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
