package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// DefaultModel is the model in ~/.claude/settings.json ("" if none).
func (c *ClaudeCLI) DefaultModel() string {
	home, _ := os.UserHomeDir()
	return jsonModel(filepath.Join(home, ".claude", "settings.json"))
}

// codexDir is Codex's home: $CODEX_HOME, else ~/.codex.
func codexDir() string {
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

// DefaultModel is the top-level model in Codex's config.toml.
func (c *CodexCLI) DefaultModel() string {
	data, err := os.ReadFile(filepath.Join(codexDir(), "config.toml"))
	if err != nil {
		return ""
	}
	return tomlTopLevelModel(string(data))
}

// DefaultModel is the model in ~/.gemini/settings.json ("" if none).
func (g *GeminiCLI) DefaultModel() string {
	home, _ := os.UserHomeDir()
	return jsonModel(filepath.Join(home, ".gemini", "settings.json"))
}

var tomlModelLine = regexp.MustCompile(`^model\s*=\s*"([^"]+)"`)

// tomlTopLevelModel finds `model = "…"` before the first [table].
func tomlTopLevelModel(data string) string {
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			break
		}
		if m := tomlModelLine.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	}
	return ""
}

// jsonModel reads "model": "x" or "model": {"name": "x"} from a settings file.
func jsonModel(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var s struct {
		Model json.RawMessage `json:"model"`
	}
	if json.Unmarshal(data, &s) != nil || len(s.Model) == 0 {
		return ""
	}
	var name string
	if json.Unmarshal(s.Model, &name) == nil {
		return name
	}
	var obj struct {
		Name string `json:"name"`
	}
	json.Unmarshal(s.Model, &obj)
	return obj.Name
}
