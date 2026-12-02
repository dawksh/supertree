package muxui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/workflow"
)

type selection struct {
	Tab   string
	Focus map[string]string
}
type bufferEntry struct{ ID, Repo, Label, Path, Branch, State string }

func (u *workspaceUI) bufferEntries() []bufferEntry {
	result := []bufferEntry{}
	for _, saved := range u.data.Buffers.Buffers {
		id := saved.Buffer.WorkspaceID
		e := bufferEntry{ID: id, Label: id, State: "unknown"}
		if w, ok := u.workspaces[id]; ok {
			e.Repo = w.RepositoryPath
			e.Path = w.Path
			e.Branch = w.Branch
			e.State = w.State
			e.Label = strings.TrimPrefix(w.Label, filepath.Base(w.RepositoryPath)+"/")
			if e.Label == "" {
				e.Label = filepath.Base(w.Path)
			}
		}
		result = append(result, e)
	}
	slices.SortFunc(result, func(a, b bufferEntry) int {
		for _, pair := range [][2]string{{a.Repo, b.Repo}, {a.Path, b.Path}, {a.ID, b.ID}} {
			if n := strings.Compare(pair[0], pair[1]); n != 0 {
				return n
			}
		}
		return 0
	})
	return result
}
func (u *workspaceUI) rememberSelection() {
	if u.selections == nil {
		u.selections = map[string]*selection{}
	}
	s := u.selections[u.workspace]
	if s == nil {
		if len(u.selections) >= 64 {
			for _, id := range u.history {
				if id != u.workspace {
					delete(u.selections, id)
					break
				}
			}
		}
		s = &selection{Focus: map[string]string{}}
		u.selections[u.workspace] = s
	}
	s.Tab = u.tab
	s.Focus[u.tab] = u.focus
}
func (u *workspaceUI) selectBuffer(id string) {
	if u.pending {
		u.message = "Finish the pending operation before switching buffers"
		return
	}
	if id == u.workspace {
		u.sidebarFocused = false
		return
	}
	known := false
	for _, b := range u.data.Buffers.Buffers {
		known = known || b.Buffer.WorkspaceID == id
	}
	if !known {
		u.message = "Buffer is no longer available"
		return
	}
	u.rememberSelection()
	old := u.workspace
	u.history = slices.DeleteFunc(u.history, func(previous string) bool { return previous == old || previous == id })
	u.history = append(u.history, old)
	if len(u.history) > 64 {
		u.history = u.history[len(u.history)-64:]
	}
	u.workspace = id
	u.recordAction("workspace.focus", workflow.WorkspaceArgs{WorkspaceID: id}, workflow.TreeResult{WorkspaceID: id, Path: u.workspaces[id].Path})
	u.saveRecent()
	u.tab, u.focus = "", ""
	u.sidebarSelection = id
	u.sidebarFocused = false
	tab := ""
	if s := u.selections[id]; s != nil {
		tab = s.Tab
	}
	u.chooseTab(tab)
	if u.ctx != nil && u.hostDir != "" {
		u.claimView()
	}
	u.reconcile()
}
func (u *workspaceUI) cycleBuffer(delta int) {
	entries := u.bufferEntries()
	if len(entries) == 0 {
		return
	}
	index := slices.IndexFunc(entries, func(e bufferEntry) bool { return e.ID == u.workspace })
	index = (index + delta + len(entries)) % len(entries)
	u.selectBuffer(entries[index].ID)
}
func (u *workspaceUI) lastBuffer() {
	for i := len(u.history) - 1; i >= 0; i-- {
		id := u.history[i]
		for _, b := range u.data.Buffers.Buffers {
			if b.Buffer.WorkspaceID == id {
				u.selectBuffer(id)
				return
			}
		}
	}
}
func (u *workspaceUI) cycleTab(delta int) {
	b := u.saved()
	if b == nil || len(b.Buffer.Tabs) == 0 {
		return
	}
	index := slices.IndexFunc(b.Buffer.Tabs, func(t buffer.Tab) bool { return t.ID == u.tab })
	index = (index + delta + len(b.Buffer.Tabs)) % len(b.Buffer.Tabs)
	u.chooseTab(b.Buffer.Tabs[index].ID)
	u.reconcile()
}

func (u *workspaceUI) sidebarKey(k uv.Key) {
	switch k.Code {
	case uv.KeyEscape:
		u.sidebarFocused = false
	case uv.KeyUp, 'k':
		u.moveSidebar(-1)
	case uv.KeyDown, 'j':
		u.moveSidebar(1)
	case uv.KeyEnter:
		u.selectBuffer(u.sidebarSelection)
	case '+':
		u.sidebarFocused = false
		u.dispatch("buffer.new")
	default:
		if k.Mod == uv.ModCtrl && (k.Code == 'g' || k.Code == 'c') {
			u.sidebarFocused = false
		}
	}
}
func (u *workspaceUI) moveSidebar(delta int) {
	rows := u.bufferEntries()
	if len(rows) == 0 {
		return
	}
	i := slices.IndexFunc(rows, func(e bufferEntry) bool { return e.ID == u.sidebarSelection })
	i = max(0, min(len(rows)-1, i+delta))
	u.sidebarSelection = rows[i].ID
}
func (u *workspaceUI) sidebarWidth() int {
	if !u.sidebarVisible {
		return 0
	}
	if u.width < 72 {
		if u.sidebarFocused {
			return min(32, u.width)
		}
		return 0
	}
	if u.config.Sidebar.Width > 0 {
		return min(u.config.Sidebar.Width, u.width/2)
	}
	return 27
}
func (u *workspaceUI) contentArea() buffer.Rect {
	x := 0
	if u.width >= 72 && u.sidebarVisible {
		x = u.sidebarWidth() + 1
	}
	y := min(u.headerRows(), max(0, u.height-1))
	return buffer.Rect{X: x, Y: y, Width: max(0, u.width-x), Height: max(0, u.height-y-1)}
}

// Picker rows are cached when opened. Filtering never discovers worktrees,
// commits state or changes the child's input target.
func (p *picker) visible() []int {
	if p.query == "" {
		result := make([]int, len(p.items))
		for i := range result {
			result[i] = i
		}
		return result
	}
	type match struct{ index, score int }
	matches := []match{}
	for i, item := range p.items {
		if score, ok := searchScore(p.query, item.label+" "+item.search+" "+item.meta+" "+item.detail); ok {
			matches = append(matches, match{i, score})
		}
	}
	slices.SortStableFunc(matches, func(a, b match) int { return a.score - b.score })
	result := make([]int, len(matches))
	for i, m := range matches {
		result[i] = m.index
	}
	return result
}
func searchScore(query, text string) (int, bool) {
	query, text = strings.ToLower(query), strings.ToLower(text)
	score := 0
	for _, word := range strings.Fields(query) {
		if i := strings.Index(text, word); i >= 0 {
			score += i
			continue
		}
		last := -1
		gap := 0
		for _, r := range word {
			found := false
			for i, c := range text {
				if i > last && c == r {
					gap += i - last - 1
					last = i
					found = true
					break
				}
			}
			if !found {
				return 0, false
			}
		}
		score += 1000 + gap
	}
	return score, true
}
func (u *workspaceUI) pickerKey(k uv.Key) {
	p := u.menu
	if p.inspect {
		switch k.Code {
		case uv.KeyEscape, uv.KeyTab:
			p.inspect = false
		case uv.KeyUp:
			p.inspectScroll = max(0, p.inspectScroll-1)
		case uv.KeyDown:
			p.inspectScroll++
		case uv.KeyPgUp:
			p.inspectScroll = max(0, p.inspectScroll-5)
		case uv.KeyPgDown:
			p.inspectScroll += 5
		default:
			if k.Mod == uv.ModCtrl && (k.Code == 'g' || k.Code == 'c') {
				u.cancelPicker()
			}
		}
		return
	}
	switch k.Code {
	case uv.KeyTab:
		p.inspect = true
		p.inspectScroll = 0
	case uv.KeyEscape:
		u.menu = nil
		if p.back != nil {
			p.back()
		} else if p.cancel != nil {
			p.cancel()
		}
	case uv.KeyUp:
		p.selected = max(0, p.selected-1)
		p.moved = true
	case uv.KeyDown:
		p.selected = min(max(0, len(p.visible())-1), p.selected+1)
		p.moved = true
	case uv.KeyEnter:
		visible := p.visible()
		// Typed text wins over a loose match unless the user arrowed to a row
		// or typed a row's exact label.
		exact := slices.ContainsFunc(p.items, func(i menuItem) bool { return i.label == p.query })
		if p.free != nil && (len(visible) == 0 || p.query != "" && !p.moved && !exact) {
			u.menu = nil
			p.free(p.query)
			return
		}
		if len(visible) > 0 && p.selected >= 0 && p.selected < len(visible) {
			item := p.items[visible[p.selected]]
			if item.disabled != "" {
				u.message = item.disabled
				return
			}
			u.menu = nil
			if item.action != "" {
				u.dispatch(item.action)
			} else if item.run != nil {
				item.run()
			}
		}
	case uv.KeyBackspace:
		if p.query != "" {
			_, n := utf8.DecodeLastRuneInString(p.query)
			p.query = p.query[:len(p.query)-n]
			p.selected = 0
			p.moved = false
		}
	default:
		if k.Mod == uv.ModCtrl {
			switch k.Code {
			case 'g', 'c':
				u.cancelPicker()
			case 'u':
				p.query = ""
				p.selected = 0
				p.moved = false
			case 'n':
				p.selected = min(max(0, len(p.visible())-1), p.selected+1)
				p.moved = true
			case 'p':
				p.selected = max(0, p.selected-1)
				p.moved = true
			}
		} else if k.Mod&^(uv.ModShift) == 0 && k.Text != "" {
			u.pickerQuery(k.Text)
		}
	}
}
func (u *workspaceUI) cancelPicker() {
	p := u.menu
	u.menu = nil
	if p != nil && p.cancel != nil {
		p.cancel()
	}
}
func (u *workspaceUI) pickerQuery(text string) {
	if u.menu == nil || u.menu.inspect {
		return
	}
	text = strings.Map(func(r rune) rune {
		if r < ' ' || r == 127 {
			return -1
		}
		return r
	}, text)
	if len(u.menu.query)+len(text) > 256 {
		u.message = "Search is limited to 256 bytes"
		return
	}
	u.menu.query += text
	u.menu.selected = 0
	u.menu.moved = false
}
func (u *workspaceUI) actionHelp() {
	items := []menuItem{}
	for _, a := range u.keys.actions {
		keys := strings.Join(a.Keys, ", ")
		if u.keys.prefix != "" && len(a.Keys) > 0 && strings.HasPrefix(a.Keys[0], "alt+") {
			keys += " / " + u.keys.prefix + " then " + strings.TrimPrefix(a.Keys[0], "alt+")
		}
		if keys == "" {
			keys = "palette"
		}
		label := a.Title
		disabled := ""
		if a.Mutates && (u.readOnly || u.view == nil) {
			disabled = "Writable view required"
			label += " (read only)"
		}
		items = append(items, menuItem{label: label, meta: keys, detail: string(a.ID), search: string(a.ID), action: a.ID, disabled: disabled})
	}
	if u.keys.prefix != "" {
		items = append(items, menuItem{label: "Prefix: " + u.keys.prefix + "; repeat it to pass through; Escape cancels", run: func() {}})
	}
	u.menu = &picker{title: "Actions / keys", items: items}
}

func (u *workspaceUI) restorePicker() {
	items := []menuItem{}
	if saved := u.saved(); saved != nil {
		for _, term := range saved.Buffer.Terminals {
			placed := false
			for _, tab := range saved.Buffer.Tabs {
				for _, node := range tab.Nodes {
					placed = placed || node.TerminalID == term.ID
				}
			}
			if placed {
				continue
			}
			id := term.ID
			label := u.programLabel(id)
			if label == "" {
				label = id
			}
			items = append(items, menuItem{label: "Restore " + label, run: func() {
				a := u.args()
				a.Change = u.placementChange()
				a.Change.Operation = "place"
				a.Change.TerminalID = id
				a.Change.PaneID = "pane_" + a.RequestID
				u.submit("pane.edit", a, a.Change.PaneID)
			}})
		}
	}
	u.menu = &picker{title: "Restore hidden program", items: items}
}
func (u *workspaceUI) reorderTab(delta int) {
	if saved := u.saved(); saved != nil {
		index := slices.IndexFunc(saved.Buffer.Tabs, func(t buffer.Tab) bool { return t.ID == u.tab })
		target := index + delta
		if index >= 0 && target >= 0 && target < len(saved.Buffer.Tabs) {
			a := u.args()
			a.Change.TabID = u.tab
			a.Position = target
			u.submit("tab.reorder", a, "")
		}
	}
}

// recentEntries orders the picker for switching back: the buffer used just
// before this one first, then older ones, then never-used buffers in sidebar
// order, and the current buffer last. The sidebar keeps its stable order.
func (u *workspaceUI) recentEntries() []bufferEntry {
	entries := u.bufferEntries()
	rank := map[string]int{}
	for i, id := range u.history {
		rank[id] = len(u.history) - i
	}
	position := func(e bufferEntry) int {
		switch {
		case e.ID == u.workspace:
			return 1 << 30
		case rank[e.ID] > 0:
			return rank[e.ID]
		}
		return 1 << 20
	}
	slices.SortStableFunc(entries, func(a, b bufferEntry) int { return position(a) - position(b) })
	return entries
}

// The recent order lives beside the host namespace, so it survives detach and
// reopen. It is only a convenience: a missing or unreadable file starts empty.
func (u *workspaceUI) recentPath() string {
	if u.hostDir == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(u.hostDir), "recent-buffers")
}

func (u *workspaceUI) loadRecent() {
	path := u.recentPath()
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err == nil {
		for _, id := range strings.Fields(string(data)) {
			if id != u.workspace && !slices.Contains(u.history, id) && len(u.history) < 64 {
				u.history = append(u.history, id)
			}
		}
	}
	u.saveRecent()
}

func (u *workspaceUI) saveRecent() {
	path := u.recentPath()
	if path == "" {
		return
	}
	ids := append(slices.Clone(u.history), u.workspace)
	// A private temp file per write keeps two clients from mixing their lists.
	temp, err := os.CreateTemp(filepath.Dir(path), ".recent-buffers-*")
	if err == nil {
		_, err = temp.WriteString(strings.Join(ids, "\n") + "\n")
		if closeErr := temp.Close(); err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(temp.Name(), path)
		}
		if err != nil {
			os.Remove(temp.Name())
		}
	}
	if err != nil {
		u.message = "Could not save recent buffers: " + err.Error()
	}
}
