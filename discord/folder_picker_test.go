package discord

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestSubfoldersByNameWithoutNoise(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"beta", "Alpha", ".hidden", "node_modules"} {
		os.Mkdir(filepath.Join(dir, name), 0o755)
	}
	os.WriteFile(filepath.Join(dir, "file.txt"), nil, 0o644)
	if got := strings.Join(subfolders(dir), ","); got != "Alpha,beta" {
		t.Fatalf("got %s", got)
	}
}

func TestFolderNotesTellWhatIsThere(t *testing.T) {
	dir := t.TempDir()
	if got := folderNotes(dir); got != "" {
		t.Fatalf("empty folder: %q", got)
	}
	os.WriteFile(filepath.Join(dir, "state.md"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "CLAUDE.md"), nil, 0o644)
	os.Mkdir(filepath.Join(dir, ".git"), 0o755)
	if got := folderNotes(dir); got != "📄 state.md · CLAUDE.md · git" {
		t.Fatalf("got %q", got)
	}
}

func TestResolveFolderInput(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	base := filepath.Join(home, "work")
	os.MkdirAll(filepath.Join(base, "app"), 0o755)

	cases := []struct{ text, want string }{
		{"~/work", base},
		{"app", filepath.Join(base, "app")},
		{base + "/app/", filepath.Join(base, "app")},
	}
	for _, c := range cases {
		if got, problem := resolveFolderInput(base, c.text); got != c.want || problem != "" {
			t.Errorf("%q: got %q (%s), want %q", c.text, got, problem, c.want)
		}
	}
	if _, problem := resolveFolderInput(base, "missing"); problem == "" {
		t.Error("a folder that is not there was taken")
	}
	if _, err := os.Stat(filepath.Join(base, "missing")); err == nil {
		t.Error("a typed path made a folder")
	}
}

// Discord rejects a whole message over a menu of more than 25 options, a
// repeated value, or a value or label past 100 characters.
func TestFolderPickerStaysWithinDiscordLimits(t *testing.T) {
	dir := t.TempDir()
	for n := 0; n < 40; n++ {
		os.Mkdir(filepath.Join(dir, fmt.Sprintf("folder-%02d", n)), 0o755)
	}
	os.Mkdir(filepath.Join(dir, strings.Repeat("x", 120)), 0o755)
	var recent []string
	for n := 0; n < 30; n++ {
		recent = append(recent, filepath.Join(dir, fmt.Sprintf("folder-%02d", n)))
	}
	content, rows := folderPicker(folderBrowse{agent: "claude-cli", dir: dir, recent: recent[:maxMenuOptions]})
	if !strings.Contains(content, "하위 폴더 40개 중 1–25") {
		t.Errorf("no note on the pages: %s", content)
	}
	if len(rows) > 5 {
		t.Fatalf("%d rows", len(rows))
	}
	for _, row := range rows {
		for _, c := range row.(discordgo.ActionsRow).Components {
			menu, ok := c.(discordgo.SelectMenu)
			if !ok {
				continue
			}
			if len(menu.Options) > maxMenuOptions {
				t.Errorf("%s: %d options", menu.CustomID, len(menu.Options))
			}
			seen := map[string]bool{}
			for _, o := range menu.Options {
				if seen[o.Value] || len(o.Value) > 100 || len([]rune(o.Label)) > 100 || len([]rune(o.Description)) > 100 {
					t.Errorf("%s: bad option %+v", menu.CustomID, o)
				}
				seen[o.Value] = true
			}
		}
	}
	nav := rows[1].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if nav.Options[0].Value != "d:folder-00" || len(nav.Options) != 25 {
		t.Errorf("the folders by name, a full page: %d, %+v", len(nav.Options), nav.Options[0])
	}
	buttons := rows[len(rows)-1].(discordgo.ActionsRow).Components
	if len(buttons) != 5 || !buttons[3].(discordgo.Button).Disabled || buttons[4].(discordgo.Button).Disabled {
		t.Errorf("first page: back off, next on: %+v", buttons)
	}

	// The last page has the rest, and no way further.
	_, rows = folderPicker(folderBrowse{agent: "claude-cli", dir: dir, page: 9})
	nav = rows[1].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if last := nav.Options[len(nav.Options)-1].Value; len(nav.Options) != 40-25 || last != "d:folder-39" {
		t.Errorf("last page: %d options ending %s", len(nav.Options), last)
	}
	buttons = rows[len(rows)-1].(discordgo.ActionsRow).Components
	if !buttons[4].(discordgo.Button).Disabled {
		t.Error("next is on at the last page")
	}

	// A folder that fits one page has no paging.
	small := t.TempDir()
	os.Mkdir(filepath.Join(small, "only"), 0o755)
	if _, rows := folderPicker(folderBrowse{agent: "claude-cli", dir: small}); len(rows[len(rows)-1].(discordgo.ActionsRow).Components) != 3 {
		t.Error("paging buttons on a single page")
	}
}

// The path bar goes up like Finder's: one button per folder above, the
// open one marked and not pressable, "…" when the path is longer than a row.
func TestPathBar(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	deep := filepath.Join(home, "a", "b", "c", "d", "e")
	os.MkdirAll(deep, 0o755)

	var labels []string
	for _, c := range pathCrumbs(filepath.Join(home, "a", "b")) {
		labels = append(labels, c.label)
	}
	if strings.Join(labels, "/") != "~/a/b" {
		t.Fatalf("crumbs %v", labels)
	}
	if c := pathCrumbs("/tmp"); c[0].label != "/" || c[len(c)-1].dir != "/tmp" {
		t.Fatalf("outside home: %+v", c)
	}

	content, rows := folderPicker(folderBrowse{agent: "claude-cli", dir: deep})
	if !strings.Contains(content, "~ › a › b › c › d › e") {
		t.Errorf("the open folder is not named: %s", content)
	}
	bar := rows[0].(discordgo.ActionsRow).Components
	if len(bar) != maxCrumbs {
		t.Fatalf("%d buttons on the path bar", len(bar))
	}
	firstBtn, last := bar[0].(discordgo.Button), bar[len(bar)-1].(discordgo.Button)
	if firstBtn.Label != "… a ›" || firstBtn.CustomID != crumbPrefix+"1" {
		t.Errorf("first: %+v", firstBtn)
	}
	if last.Label != "e" || !last.Disabled {
		t.Errorf("the open folder: %+v", last)
	}
	start := rows[len(rows)-1].(discordgo.ActionsRow).Components[0].(discordgo.Button)
	if start.Label != `"e"에서 시작` {
		t.Errorf("start button: %q", start.Label)
	}
}
