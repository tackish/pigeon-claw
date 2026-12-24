package discord

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/tackish/pigeon-claw/i18n"
)

// The folder picker: a new session starts in the folder it is about —
// where the work and its notes (a state.md) are — and this is how that
// folder is chosen. It takes the place of the !model message while open:
// one menu walks the folders from the current one, another jumps to the
// folders sessions recently worked in, and buttons start the session,
// take a typed path, or go back. It only picks folders that are there: a
// session in an empty folder has nothing to work on.

const (
	// browseValue is the session menu's "choose a folder" entry.
	browseValue = "__browse__"
	// newInDirPrefix marks a queued pick of a new session in a folder:
	// internalSession + agent + " " + newInDirPrefix + path, then
	// optionally nameSep + the session's name.
	newInDirPrefix = "\x00dir:"
	nameSep        = "\x00"

	folderSelectID = "folder:nav"
	recentSelectID = "folder:recent"
	folderStartID  = "folder:start"
	folderPathID   = "folder:path"
	folderBackID   = "folder:back"
	folderPrevID   = "folder:prev"
	folderNextID   = "folder:next"
	// Modals carry the picker message's ID after the prefix.
	folderPathModal = "foldermodal:path:"
	folderNameModal = "foldermodal:name:"
	folderInputID   = "folder:input"

	// maxSubfolders fills one menu; more go on further pages.
	maxSubfolders = maxMenuOptions
	// crumbPrefix marks a path bar button: crumbPrefix + its index in
	// pathCrumbs(dir).
	crumbPrefix = "folder:crumb:"
	// maxCrumbs is a row of buttons.
	maxCrumbs = 5
)

// folderBrowse is one open folder picker, by the ID of its message.
type folderBrowse struct {
	agent  string
	dir    string
	page   int      // which run of maxSubfolders subfolders is shown
	recent []string // folders sessions recently worked in, newest first
}

type folderBrowses struct {
	mu sync.Mutex
	m  map[string]*folderBrowse
}

func (b *folderBrowses) get(id string) (folderBrowse, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	fb, ok := b.m[id]
	if !ok {
		return folderBrowse{}, false
	}
	return *fb, true
}

func (b *folderBrowses) put(id string, fb folderBrowse) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		b.m = map[string]*folderBrowse{}
	}
	b.m[id] = &fb
}

func (b *folderBrowses) drop(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.m, id)
}

// skippedFolders are never offered: tools' caches, not anyone's work.
var skippedFolders = map[string]bool{
	"node_modules": true, "__pycache__": true, "venv": true, "vendor": true,
	"dist": true, "build": true, "target": true, "Library": true,
}

// subfolders lists dir's folders worth offering, by name as a file browser does.
func subfolders(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		// Discord caps an option's value at 100 characters.
		if strings.HasPrefix(name, ".") || skippedFolders[name] || len(name) > 90 {
			continue
		}
		fi, err := os.Stat(filepath.Join(dir, name)) // follows links
		if err != nil || !fi.IsDir() {
			continue
		}
		names = append(names, name)
	}
	sort.SliceStable(names, func(i, j int) bool { return strings.ToLower(names[i]) < strings.ToLower(names[j]) })
	return names
}

// folderNotes names what in dir tells what it is about: "📄 state.md · git".
func folderNotes(dir string) string {
	// By the names the folder has: the file system may not tell
	// state.md from STATE.md.
	have := map[string]string{}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Type().IsRegular() {
			have[strings.ToLower(e.Name())] = e.Name()
		}
	}
	var notes []string
	for _, f := range []string{"state.md", "claude.md", "agents.md"} {
		if name, ok := have[f]; ok {
			notes = append(notes, name)
		}
	}
	if len(notes) > 0 {
		notes[0] = "📄 " + notes[0]
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		notes = append(notes, "git")
	}
	return strings.Join(notes, " · ")
}

// recentFolders are the folders the agents' saved sessions worked in,
// newest first, without repeats or folders that are gone.
func (h *Handler) recentFolders() []string {
	type seen struct {
		dir string
		at  time.Time
	}
	latest := map[string]time.Time{}
	for _, p := range h.router.GetProviders() {
		for _, info := range h.agentSessions(p.Name(), 60) {
			if info.Cwd == "" {
				continue
			}
			dir := filepath.Clean(info.Cwd)
			if info.Updated.After(latest[dir]) {
				latest[dir] = info.Updated
			}
		}
	}
	var all []seen
	for dir, at := range latest {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			all = append(all, seen{dir, at})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at.After(all[j].at) })
	out := make([]string, 0, len(all))
	for _, s := range all {
		out = append(out, s.dir)
	}
	if len(out) > maxMenuOptions {
		out = out[:maxMenuOptions]
	}
	return out
}

// crumb is one folder on the path bar.
type crumb struct {
	label string
	dir   string
}

// pathCrumbs is dir's path from the top, as Finder's path bar shows it:
// "~", "work", "app" for ~/work/app; "/", "tmp" outside home.
func pathCrumbs(dir string) []crumb {
	dir = filepath.Clean(dir)
	home, _ := os.UserHomeDir()
	var out []crumb
	for d := dir; ; d = filepath.Dir(d) {
		switch {
		case home != "" && d == home:
			out = append(out, crumb{"~", d})
		case d == filepath.Dir(d):
			out = append(out, crumb{filepath.VolumeName(d) + string(filepath.Separator), d}) // "/", or C:\ on Windows
		default:
			out = append(out, crumb{filepath.Base(d), d})
			continue
		}
		break
	}
	slices.Reverse(out)
	return out
}

// folderPicker draws the picker for fb, as a Finder window: the folder
// open now on top, the path bar to go up, its subfolders to go in, and
// what to do with it.
func folderPicker(fb folderBrowse) (string, []discordgo.MessageComponent) {
	var sb strings.Builder
	sb.WriteString(i18n.F("New **%s** session — pick a folder", agentLabel(fb.agent)) + "\n")
	crumbs := pathCrumbs(fb.dir)
	names := make([]string, len(crumbs))
	for idx, c := range crumbs {
		names[idx] = c.label
	}
	fmt.Fprintf(&sb, "📂 **%s**", strings.Join(names, " › "))
	if notes := folderNotes(fb.dir); notes != "" {
		sb.WriteString(" · " + notes)
	}

	subs := subfolders(fb.dir)
	pages := (len(subs) + maxSubfolders - 1) / maxSubfolders
	page := min(max(fb.page, 0), max(pages-1, 0))
	shown := subs[min(page*maxSubfolders, len(subs)):min((page+1)*maxSubfolders, len(subs))]
	sb.WriteString("\n-# " + i18n.T("Press the path above to go up, open a subfolder to go in. ✅ once the folder you want is open."))
	if pages > 1 {
		sb.WriteString("\n-# " + i18n.F("Subfolders %[2]d–%[3]d of %[1]d (by name) — page with ◀ ▶.",
			len(subs), page*maxSubfolders+1, page*maxSubfolders+len(shown)))
	}

	var rows []discordgo.MessageComponent
	// The path bar: the last folders of the path, "…" for the ones above.
	first := max(len(crumbs)-maxCrumbs, 0)
	var bar []discordgo.MessageComponent
	for idx := first; idx < len(crumbs); idx++ {
		label := crumbs[idx].label
		if idx == first && first > 0 {
			label = "… " + label
		}
		if idx < len(crumbs)-1 {
			label += " ›"
		}
		b := discordgo.Button{Label: truncate(label, 80), Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%s%d", crumbPrefix, idx)}
		if idx == len(crumbs)-1 {
			b.Style, b.Disabled = discordgo.PrimaryButton, true // the folder open now
		}
		bar = append(bar, b)
	}
	rows = append(rows, discordgo.ActionsRow{Components: bar})

	var nav []discordgo.SelectMenuOption
	for _, name := range shown {
		desc := folderNotes(filepath.Join(fb.dir, name))
		nav = append(nav, discordgo.SelectMenuOption{
			Label: truncate("📁 "+name, 100), Value: "d:" + name, Description: truncate(desc, 100),
		})
	}
	if len(nav) > 0 {
		rows = append(rows, discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.SelectMenu{CustomID: folderSelectID, Placeholder: i18n.F("📁 Open a subfolder (%d)", len(subs)), Options: nav},
		}})
	}
	var recent []discordgo.SelectMenuOption
	for idx, dir := range fb.recent {
		desc := shortPath(filepath.Dir(dir))
		if notes := folderNotes(dir); notes != "" {
			desc = notes + " · " + desc
		}
		recent = append(recent, discordgo.SelectMenuOption{
			Label: truncate(filepath.Base(dir), 100), Value: fmt.Sprintf("r:%d", idx), Description: truncate(desc, 100),
		})
	}
	if len(recent) > 0 {
		rows = append(rows, discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.SelectMenu{CustomID: recentSelectID, Placeholder: i18n.T("🕘 Go to a recent work folder"), Options: recent},
		}})
	}
	rows = append(rows, discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: truncate(i18n.F("Start in \"%s\"", crumbs[len(crumbs)-1].label), 80), Style: discordgo.SuccessButton, CustomID: folderStartID, Emoji: &discordgo.ComponentEmoji{Name: "✅"}},
		discordgo.Button{Label: i18n.T("Type a path"), Style: discordgo.SecondaryButton, CustomID: folderPathID, Emoji: &discordgo.ComponentEmoji{Name: "✏️"}},
		discordgo.Button{Label: i18n.T("Back"), Style: discordgo.SecondaryButton, CustomID: folderBackID},
	}})
	if pages > 1 {
		buttons := rows[len(rows)-1].(discordgo.ActionsRow)
		buttons.Components = append(buttons.Components,
			discordgo.Button{Label: i18n.T("Previous"), Style: discordgo.SecondaryButton, CustomID: folderPrevID, Emoji: &discordgo.ComponentEmoji{Name: "◀️"}, Disabled: page == 0},
			discordgo.Button{Label: i18n.T("Next"), Style: discordgo.SecondaryButton, CustomID: folderNextID, Emoji: &discordgo.ComponentEmoji{Name: "▶️"}, Disabled: page == pages-1},
		)
		rows[len(rows)-1] = buttons
	}
	return sb.String(), rows
}

// openFolderPicker turns the !model message into the folder picker for a
// new session of agent, starting from the folder the channel works in.
func (h *Handler) openFolderPicker(s *discordgo.Session, i *discordgo.InteractionCreate, agent string) {
	// Listing the recent folders reads session files: answer first.
	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredMessageUpdate,
	}); err != nil {
		slog.Warn("interaction ack failed", "error", err)
	}
	dir := h.router.SessionDir(i.ChannelID, agent)
	if fi, err := os.Stat(dir); dir == "" || err != nil || !fi.IsDir() {
		dir, _ = os.UserHomeDir()
	}
	fb := folderBrowse{agent: agent, dir: dir, recent: h.recentFolders()}
	h.folders.put(i.Message.ID, fb)
	content, rows := folderPicker(fb)
	if _, err := s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &content, Components: &rows}); err != nil {
		slog.Warn("failed to open the folder picker", "error", err)
	}
}

// showFolder redraws the picker at fb. The click is answered first:
// reading a folder can outlast Discord's 3 seconds — macOS may hold the
// bot while it checks its access to Desktop or Documents — and an answer
// after that is refused, with the click shown as failed.
func (h *Handler) showFolder(s *discordgo.Session, i *discordgo.InteractionCreate, fb folderBrowse) {
	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredMessageUpdate,
	}); err != nil {
		slog.Warn("interaction ack failed", "error", err)
	}
	h.folders.put(i.Message.ID, fb)
	content, rows := folderPicker(fb)
	if _, err := s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &content, Components: &rows}); err != nil {
		slog.Warn("failed to redraw the folder picker", "error", err)
	}
}

// handleFolderPicker answers the picker's menus and buttons.
func (h *Handler) handleFolderPicker(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	data := i.MessageComponentData()
	if !strings.HasPrefix(data.CustomID, "folder:") {
		return false
	}
	fb, ok := h.folders.get(i.Message.ID)
	if !ok {
		h.respondToComponent(s, i, i18n.T("That menu is out of date. Open `!model` again."))
		return true
	}
	if idx, ok := strings.CutPrefix(data.CustomID, crumbPrefix); ok {
		var n int
		crumbs := pathCrumbs(fb.dir)
		if _, err := fmt.Sscanf(idx, "%d", &n); err == nil && n >= 0 && n < len(crumbs) {
			fb.dir, fb.page = crumbs[n].dir, 0
		}
		h.showFolder(s, i, fb)
		return true
	}
	switch data.CustomID {
	case folderSelectID, recentSelectID:
		if len(data.Values) == 0 {
			h.showFolder(s, i, fb)
			return true
		}
		v := data.Values[0]
		fb.page = 0
		switch {
		case strings.HasPrefix(v, "d:"):
			fb.dir = filepath.Join(fb.dir, strings.TrimPrefix(v, "d:"))
		case strings.HasPrefix(v, "r:"):
			var idx int
			if _, err := fmt.Sscanf(v, "r:%d", &idx); err == nil && idx >= 0 && idx < len(fb.recent) {
				fb.dir = fb.recent[idx]
			}
		}
		h.showFolder(s, i, fb)
	case folderPrevID, folderNextID:
		if data.CustomID == folderPrevID {
			fb.page--
		} else {
			fb.page++
		}
		fb.page = min(max(fb.page, 0), max((len(subfolders(fb.dir))-1)/maxSubfolders, 0))
		h.showFolder(s, i, fb)
	case folderStartID:
		if !namesSessions(fb.agent) {
			h.startInFolder(s, i, fb, "")
			return true
		}
		// Name it first; left empty, the agent names it as usual.
		if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseModal,
			Data: &discordgo.InteractionResponseData{
				CustomID: folderNameModal + i.Message.ID,
				Title:    truncate(i18n.F("New %s session", agentLabel(fb.agent)), 45),
				Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
					discordgo.TextInput{CustomID: folderInputID, Label: i18n.T("Session name (empty: no name)"), Style: discordgo.TextInputShort,
						Placeholder: i18n.T("e.g. fix the iPhone bug"), Required: false, MaxLength: 100},
				}}},
			},
		}); err != nil {
			slog.Warn("failed to ask for the session name", "error", err)
		}
	case folderPathID:
		if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseModal,
			Data: &discordgo.InteractionResponseData{
				CustomID: folderPathModal + i.Message.ID,
				Title:    i18n.T("Folder path"),
				Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
					discordgo.TextInput{CustomID: folderInputID, Label: i18n.T("Path (~ works)"), Style: discordgo.TextInputShort, Value: shortPath(fb.dir), Required: true, MaxLength: 400},
				}}},
			},
		}); err != nil {
			slog.Warn("failed to open the folder input", "error", err)
		}
	case folderBackID:
		h.folders.drop(i.Message.ID)
		// The picker reads the saved sessions: answer first.
		if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseDeferredMessageUpdate,
		}); err != nil {
			slog.Warn("interaction ack failed", "error", err)
		}
		h.redrawPicker(s, i)
	default:
		h.respondToComponent(s, i, i18n.T("Unknown action."))
	}
	return true
}

// namesSessions reports whether agent takes a name for a new session.
func namesSessions(agent string) bool {
	return agent == "claude-cli" || agent == "codex-cli"
}

// startInFolder queues a new session of fb's agent in fb's folder and puts
// the !model picker back.
func (h *Handler) startInFolder(s *discordgo.Session, i *discordgo.InteractionCreate, fb folderBrowse, name string) {
	h.folders.drop(i.Message.ID)
	if err := s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredMessageUpdate,
	}); err != nil {
		slog.Warn("interaction ack failed", "error", err)
	}
	value := newInDirPrefix + fb.dir
	if name = strings.Join(strings.Fields(name), " "); name != "" {
		value += nameSep + name
	}
	h.queueSessionPick(s, i.ChannelID, fb.agent, value)
	h.redrawPicker(s, i)
}

// handleFolderModal takes a typed path, or the new session's name.
func (h *Handler) handleFolderModal(s *discordgo.Session, i *discordgo.InteractionCreate) bool {
	data := i.ModalSubmitData()
	msgID, ok := strings.CutPrefix(data.CustomID, folderPathModal)
	naming := false
	if !ok {
		if msgID, ok = strings.CutPrefix(data.CustomID, folderNameModal); !ok {
			return false
		}
		naming = true
	}
	fb, ok := h.folders.get(msgID)
	if !ok || i.Message == nil {
		h.respondToComponent(s, i, i18n.T("That menu is out of date. Open `!model` again."))
		return true
	}
	text := strings.TrimSpace(modalValue(data.Components, folderInputID))
	if naming {
		h.startInFolder(s, i, fb, text)
		return true
	}
	dir, problem := resolveFolderInput(fb.dir, text)
	if problem != "" {
		h.respondToComponent(s, i, problem)
		return true
	}
	fb.dir = dir
	h.showFolder(s, i, fb)
	return true
}

// resolveFolderInput turns a typed path (~, or relative to the folder
// shown) into a folder that is there. problem says what is wrong, if
// anything.
func resolveFolderInput(base, text string) (dir, problem string) {
	if text == "" {
		return "", i18n.T("It is empty.")
	}
	home, _ := os.UserHomeDir()
	switch {
	case text == "~":
		dir = home
	case strings.HasPrefix(text, "~/") || strings.HasPrefix(text, "~"+string(filepath.Separator)):
		dir = filepath.Join(home, text[2:])
	case filepath.IsAbs(text):
		dir = filepath.Clean(text)
	default:
		dir = filepath.Join(base, text)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return "", i18n.F("There is no folder `%s`.", shortPath(dir))
	}
	return dir, ""
}

// modalValue finds a text input's value in a modal's rows.
func modalValue(rows []discordgo.MessageComponent, id string) string {
	for _, row := range rows {
		r, ok := row.(*discordgo.ActionsRow)
		if !ok {
			continue
		}
		for _, c := range r.Components {
			if in, ok := c.(*discordgo.TextInput); ok && in.CustomID == id {
				return in.Value
			}
		}
	}
	return ""
}
