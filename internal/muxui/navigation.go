package muxui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/workflow"
	"github.com/dawksh/supertree/internal/workspace"
)

type selection struct {
	Tab   string
	Focus map[string]string
}
type bufferEntry struct {
	ID, Repo, Label, Path, Branch, State string
	Activity                             string
	Unopened                             bool
}

func worktreeEntry(w workspace.Workspace) bufferEntry {
	label := strings.TrimPrefix(w.Label, filepath.Base(w.RepositoryPath)+"/")
	if label == "" {
		label = filepath.Base(w.Path)
	}
	return bufferEntry{ID: w.ID, Repo: w.RepositoryPath, Label: label, Path: w.Path, Branch: w.Branch, State: w.State}
}

func (u *workspaceUI) bufferEntries() []bufferEntry {
	return u.sortedEntries(false)
}

func (u *workspaceUI) worktreeEntries() []bufferEntry {
	return u.sortedEntries(true)
}

// The sidebar and picker include unopened worktrees. Build the complete list
// before sorting, and join the latest activity by ID once per refresh.
func (u *workspaceUI) sortedEntries(includeUnopened bool) []bufferEntry {
	size := len(u.data.Buffers.Buffers)
	var indices map[string]int
	if includeUnopened {
		size = max(size, len(u.workspaces))
		indices = make(map[string]int, size)
	}
	result := make([]bufferEntry, 0, size)
	for _, saved := range u.data.Buffers.Buffers {
		id := saved.Buffer.WorkspaceID
		if id == u.removingID {
			continue
		}
		e := bufferEntry{ID: id, Label: id, State: "unknown"}
		if w, ok := u.workspaces[id]; ok {
			e = worktreeEntry(w)
		}
		if includeUnopened {
			indices[id] = len(result)
		}
		result = append(result, e)
	}
	if includeUnopened {
		for id, w := range u.workspaces {
			_, open := indices[id]
			if id != u.removingID && !open && !u.settingUp(w) && w.Managed && w.State == "available" && w.Kind != "bare" {
				e := worktreeEntry(w)
				e.Unopened = true
				indices[id] = len(result)
				result = append(result, e)
			}
		}
		for _, a := range slices.Backward(u.data.Activity) {
			if i, ok := indices[a.WorkspaceID]; ok && result[i].State == "available" {
				result[i].Activity = a.State
			}
		}
	}
	slices.SortFunc(result, compareWorktrees)
	return result
}

func compareWorktrees(a, b bufferEntry) int {
	for _, pair := range [][2]string{{a.Repo, b.Repo}, {a.Path, b.Path}, {a.ID, b.ID}} {
		if n := strings.Compare(pair[0], pair[1]); n != 0 {
			return n
		}
	}
	return 0
}

func (u *workspaceUI) openWorktree(entry bufferEntry) {
	u.openWorktreeWithAgent(entry, slices.Contains(u.history, entry.ID) && u.config.ResumeAgent() != "")
}

func (u *workspaceUI) openWorktreeWithAgent(entry bufferEntry, resume bool) {
	if entry.ID == u.removingID {
		u.message = "Worktree removal in progress"
		return
	}
	// An explicit selection may initialize an unopened tree. The cycling
	// shortcuts and MRU continue to switch only between cached buffers.
	for _, saved := range u.data.Buffers.Buffers {
		if saved.Buffer.WorkspaceID == entry.ID {
			u.selectBuffer(entry.ID)
			return
		}
	}
	w, ok := u.workspaces[entry.ID]
	if !ok || !w.Managed || w.State != "available" || w.Kind == "bare" {
		u.message = "Worktree unavailable"
		return
	}
	if u.readOnly || u.view == nil {
		u.message = "Writable view required to open worktree"
		return
	}
	ctx, socket, cfg := u.ctx, u.socket, u.config
	tabs := cfg.TabOrder()
	var partial error
	var existing bool
	u.background("Opening "+entry.Label+"…", func() (core.NativeSession, error) {
		var err error
		if existing, err = OpenConfiguredBuffer(ctx, socket, rpc.Meta{Directory: w.Path}, w, cfg, resume); IsPartialOpen(err) {
			partial = err
		} else if err != nil {
			return core.NativeSession{}, err
		}
		return readNativeSession(ctx, socket)
	}, func(err error) {
		if err != nil {
			return
		}
		u.recordAction("workspace.open", workflow.OpenArgs{WorkspaceID: w.ID, Tabs: tabs}, workflow.TreeResult{WorkspaceID: w.ID, Path: w.Path})
		u.recordInhibit = true
		u.switchBuffer(w.ID, existing)
		u.recordInhibit = false
		if partial != nil {
			u.message = partial.Error()
		}
	})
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
	u.switchBuffer(id, true)
}

func (u *workspaceUI) switchBuffer(id string, restore bool) {
	if id == u.removingID {
		u.message = "Worktree removal in progress"
		return
	}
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
	u.clearWorktreeNotice()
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
		if restore && u.workflowRun == nil {
			u.restoreEpoch = u.viewEpoch
		}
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
		if id == u.removingID {
			continue
		}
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
		for _, entry := range u.worktreeEntries() {
			if entry.ID == u.sidebarSelection {
				u.openWorktree(entry)
				break
			}
		}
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
	rows := u.worktreeEntries()
	if len(rows) == 0 {
		return
	}
	i := slices.IndexFunc(rows, func(e bufferEntry) bool { return e.ID == u.sidebarSelection })
	i = max(0, min(len(rows)-1, i+delta))
	u.sidebarSelection = rows[i].ID
}

const minPaneColumns = 30

func (u *workspaceUI) inlineSidebarWidth() int {
	if !u.sidebarVisible {
		return 0
	}
	width := 27
	if u.config.Sidebar.Width > 0 {
		width = min(u.config.Sidebar.Width, u.width/2)
	}
	// Opening the rail automatically should never collapse a two-pane split.
	if u.width < width+2*minPaneColumns+2 || u.height < 8 {
		return 0
	}
	return width
}

func (u *workspaceUI) sidebarWidth() int {
	width := u.inlineSidebarWidth()
	if width == 0 && u.sidebarVisible && u.sidebarFocused {
		return min(32, u.width)
	}
	return width
}
func (u *workspaceUI) workspaceLeft() int {
	if width := u.inlineSidebarWidth(); width > 0 {
		return width + 1
	}
	return 0
}

func (u *workspaceUI) contentArea() buffer.Rect {
	x := u.workspaceLeft()
	bottom := u.workspaceBottom()
	y := min(u.headerRows(), bottom)
	return buffer.Rect{X: x, Y: y, Width: max(0, u.width-x), Height: bottom - y}
}

// Reserve a blank row above the footer when there is room for it.
func (u *workspaceUI) workspaceBottom() int {
	if u.height >= 20 {
		return u.height - 2
	}
	return max(0, u.height-1)
}

// Keep results local to a picker. Match inputs are compared directly so
// replacing or editing a row without changing the list length is safe.
type pickerFilter struct {
	query   string
	rows    [][4]string
	indices []int
}

func (item menuItem) filterFields() [4]string {
	return [4]string{item.label, item.search, item.meta, item.detail}
}

func (p *picker) visible() []int {
	f := &p.filter
	if f.query == p.query && len(f.indices) == len(p.items) && p.query == "" {
		return f.indices
	}
	if p.query != "" && f.query == p.query && len(f.rows) == len(p.items) {
		if slices.EqualFunc(f.rows, p.items, func(row [4]string, item menuItem) bool {
			return row == item.filterFields()
		}) {
			return f.indices
		}
	}
	f.query = p.query
	f.rows = f.rows[:0]
	f.indices = f.indices[:0]
	if p.query == "" {
		for i := range p.items {
			f.indices = append(f.indices, i)
		}
		return f.indices
	}
	type match struct{ index, score int }
	matches := []match{}
	for i, item := range p.items {
		f.rows = append(f.rows, item.filterFields())
		if score, ok := searchScore(p.query, item.label+" "+item.search+" "+item.meta+" "+item.detail); ok {
			matches = append(matches, match{i, score})
		}
	}
	slices.SortStableFunc(matches, func(a, b match) int { return a.score - b.score })
	for _, m := range matches {
		f.indices = append(f.indices, m.index)
	}
	return f.indices
}
func searchScore(query, text string) (int, bool) {
	query, text = strings.ToLower(query), strings.ToLower(text)
	score := 0
	for _, word := range strings.Fields(query) {
		if i := strings.Index(text, word); i >= 0 {
			score += i
			continue
		}
		// Search each suffix once. Keep the original byte-offset score so
		// multibyte branch names rank the same as before.
		last, next, gap := -1, 0, 0
		for _, r := range word {
			offset := strings.IndexRune(text[next:], r)
			if offset < 0 {
				return 0, false
			}
			i := next + offset
			gap += i - last - 1
			last = i
			_, size := utf8.DecodeRuneInString(text[i:])
			next = i + size
		}
		score += 1000 + gap
	}
	return score, true
}
func (u *workspaceUI) pickerKey(k uv.Key) {
	p := u.menu
	if !p.inspect && p.shortcut != "" && u.keys != nil && u.keys.keys[keyName(k)] == p.shortcut {
		for _, item := range p.items {
			if item.action == p.shortcut && item.disabled == "" {
				u.menu = nil
				u.dispatch(p.shortcut)
				return
			}
		}
	}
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
				return
			}
			if item.action == "" && item.run == nil && item.detail != "" {
				p.inspect, p.inspectScroll = true, 0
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
			p.notice = ""
		}
	default:
		if k.Mod == uv.ModCtrl {
			switch k.Code {
			case 'g', 'c':
				u.cancelPicker()
			case 'r':
				visible := p.visible()
				if p.selected >= 0 && p.selected < len(visible) {
					item := p.items[visible[p.selected]]
					if item.disabled == "" && item.resume != nil {
						// Recorded opens and splits replay fresh commands only.
						if u.recording != nil {
							p.notice = "Finish recording before resuming an agent"
							return
						}
						u.menu = nil
						item.resume()
					}
				}
			case 'u':
				p.query = ""
				p.selected = 0
				p.moved = false
				p.notice = ""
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
	if u.menu == nil || u.menu.inspect || u.menu.choicesOnly {
		return
	}
	text = strings.Map(func(r rune) rune {
		if r < ' ' || r == 127 {
			return -1
		}
		return r
	}, text)
	if len(u.menu.query)+len(text) > 256 {
		u.menu.notice = "Search is limited to 256 bytes"
		return
	}
	u.menu.query += text
	u.menu.notice = ""
	u.menu.selected = 0
	u.menu.moved = false
}
func (u *workspaceUI) actionMenu(shortcutsFirst bool) {
	items := []menuItem{}
	actions := u.keys.actions
	if shortcutsFirst {
		actions = slices.Clone(actions)
		slices.SortStableFunc(actions, func(a, b clientAction) int {
			switch {
			case len(a.Keys) != 0 && len(b.Keys) == 0:
				return -1
			case len(a.Keys) == 0 && len(b.Keys) != 0:
				return 1
			default:
				return 0
			}
		})
	}
	for _, a := range actions {
		keys := strings.Join(a.Keys, ", ")
		if u.keys.prefix != "" && len(a.Keys) > 0 && strings.HasPrefix(a.Keys[0], "alt+") {
			keys += " / " + u.keys.prefix + " then " + strings.TrimPrefix(a.Keys[0], "alt+")
		}
		label := a.Title
		disabled := ""
		if a.Mutates && (u.readOnly || u.view == nil) {
			disabled = "Writable view required"
		}
		items = append(items, menuItem{label: label, meta: keys, detail: string(a.ID), search: string(a.ID), action: a.ID, disabled: disabled})
	}
	title := "Actions"
	if shortcutsFirst {
		title = "Keys & actions"
		if u.keys.prefix != "" {
			items = append(items, menuItem{label: "Prefix", meta: u.keys.prefix, detail: "Repeat the prefix to pass it through to the program. Escape cancels it."})
		}
	}
	u.menu = &picker{title: title, items: items}
}

// Apply asynchronous picker results only to the view that requested them.
func (u *workspaceUI) loadPicker(title string, load func(context.Context) (func(), error)) {
	id := u.workspace
	loading := &picker{title: title, choicesOnly: true, notice: "Loading…"}
	select {
	case u.requests <- func() workspaceReply {
		ctx, cancel := context.WithTimeout(u.ctx, 5*time.Second)
		defer cancel()
		show, err := load(ctx)
		return workspaceReply{workspace: id, picker: loading, err: err, then: func(err error) {
			if err != nil {
				u.message = err.Error()
				return
			}
			show()
		}}
	}:
		u.menu = loading
	default:
		u.message = "Control request pending"
	}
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
// before this one first, then older ones, then never-used buffers and the
// current buffer. Imported history also ranks worktrees without a native buffer.
func (u *workspaceUI) recentEntries() []bufferEntry {
	entries := u.worktreeEntries()
	rank := map[string]int{}
	for i, id := range u.history {
		rank[id] = len(u.history) - i
	}
	position := func(e bufferEntry) int {
		switch {
		case e.ID == u.workspace:
			return (1 << 30) - 1
		case rank[e.ID] > 0:
			return rank[e.ID]
		case e.Unopened:
			return 1 << 30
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
		ids := strings.Fields(string(data))
		for _, id := range ids[max(0, len(ids)-65):] {
			if id != u.workspace && !slices.Contains(u.history, id) {
				u.history = append(u.history, id)
			}
		}
		u.history = u.history[max(0, len(u.history)-64):]
	}
	u.saveRecent()
}

func (u *workspaceUI) saveRecent() {
	path := u.recentPath()
	if path == "" {
		return
	}
	ids := append(slices.Clone(u.history), u.workspace)
	if u.recents != nil {
		u.recents.save(ids)
		return
	}
	if err := writeRecent(path, ids); err != nil {
		u.message = "Could not save recent buffers: " + err.Error()
	}
}
