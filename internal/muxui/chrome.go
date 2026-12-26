package muxui

import (
	"fmt"
	"image/color"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/uitheme"
)

func chromeColor(value string) color.Color {
	if value == "" {
		return nil
	}
	if index, err := strconv.Atoi(value); err == nil && index >= 0 && index <= 255 {
		return ansi.IndexedColor(index)
	}
	return ansi.HexColor(value)
}

func (u *workspaceUI) style(kind string) uv.Style {
	if u.theme == nil {
		t := uitheme.Named(u.config.ThemeName())
		u.theme = &t
	}
	// Config reload installs a new theme. Resolve each role lazily once.
	if u.styleTheme != u.theme {
		u.styleTheme, u.styles = u.theme, make(map[string]uv.Style)
	}
	if style, ok := u.styles[kind]; ok {
		return style
	}
	style := chromeStyle(u.theme, kind)
	u.styles[kind] = style
	return style
}

func chromeStyle(t *uitheme.Theme, kind string) uv.Style {
	p := t.Workspace
	fg, bg := p.Text, p.Canvas
	switch kind {
	case "brand", "location", "picker-header":
		bg = p.Surface
	case "surface", "tab":
		fg, bg = p.Muted, p.Surface
	case "rail":
		fg, bg = p.Muted, p.Rail
	case "rail-title":
		bg = p.Rail
	case "raised", "disabled":
		fg, bg = p.Muted, p.Raised
	case "overlay", "overlay-title":
		bg = p.Raised
	case "tab-active":
		fg, bg = p.Canvas, p.Accent
	case "worktree-current":
		fg, bg = p.Accent, p.Selection
	case "active", "pane-heading-active":
		fg, bg = p.Accent, p.Selection
		if p.TerminalDefaults {
			fg = fmt.Sprint(t.Accent.GetForeground())
		}
	case "selection":
		bg = p.Selection
	case "pane-heading":
		fg, bg = p.Muted, p.Raised
	case "repo":
		fg, bg = p.Muted, p.Rail
	case "divider":
		fg = p.Border
	case "pane-frame-active":
		fg = p.Focus
	case "pane-title-active":
		fg = p.Accent
		if p.TerminalDefaults {
			fg = fmt.Sprint(t.Accent.GetForeground())
		}
	case "surface-border":
		fg, bg = p.Border, p.Surface
	case "overlay-border":
		fg, bg = p.Border, p.Raised
	case "error":
		fg, bg = fmt.Sprint(t.Error.GetForeground()), p.Raised
	case "danger-selected":
		fg, bg = fmt.Sprint(t.Error.GetForeground()), p.Selection
	case "warning":
		fg, bg = fmt.Sprint(t.Warning.GetForeground()), p.Surface
	case "success":
		fg, bg = fmt.Sprint(t.Success.GetForeground()), p.Surface
	case "running":
		fg, bg = fmt.Sprint(t.Running.GetForeground()), p.Surface
	case "muted", "picker-placeholder":
		fg = p.Muted
	}
	s := uv.Style{}
	if !t.Plain {
		s.Fg, s.Bg = chromeColor(fg), chromeColor(bg)
	}
	switch kind {
	case "brand", "location", "rail-title", "overlay-title", "picker-header", "pane-heading-active", "pane-title-active":
		s.Attrs = uv.AttrBold
	case "pane-frame-active":
		if p.TerminalDefaults {
			s.Attrs = uv.AttrBold
		}
	case "active", "tab-active", "selection", "danger-selected", "worktree-current":
		s.Attrs = uv.AttrBold
		if p.TerminalDefaults {
			s.Attrs |= uv.AttrReverse
		}
	}
	if (kind == "divider" || kind == "surface-border") && p.TerminalDefaults && !t.Plain {
		s.Attrs = uv.AttrFaint
	}
	return s
}

func fillChrome(screen uv.Screen, rect buffer.Rect, style uv.Style) {
	bounds := screen.Bounds()
	// UV copies cells into its buffer. Reuse one blank instead of making an
	// escaping cell allocation for every coordinate on every composed frame.
	c := uv.EmptyCell
	c.Style = style
	for y := max(0, rect.Y); y < min(bounds.Dy(), rect.Y+rect.Height); y++ {
		for x := max(0, rect.X); x < min(bounds.Dx(), rect.X+rect.Width); x++ {
			screen.SetCell(x, y, &c)
		}
	}
}
func (u *workspaceUI) chrome(screen uv.Screen, x, y, width int, text, kind string) {
	if width <= 0 {
		return
	}
	style := u.style(kind)
	fillChrome(screen, buffer.Rect{X: x, Y: y, Width: width, Height: 1}, style)
	putStyledText(screen, x, y, width, u.ownedText(text), style)
}
func (u *workspaceUI) chromeRow(screen uv.Screen, rect buffer.Rect, left, right, kind string) {
	fillChrome(screen, buffer.Rect{X: rect.X, Y: rect.Y, Width: rect.Width, Height: 1}, u.style(kind))
	u.writeChromeRow(screen, rect, left, right, kind)
}

func (u *workspaceUI) choiceRow(screen uv.Screen, rect buffer.Rect, left, right, kind string) {
	style := u.style(kind)
	fillChrome(screen, buffer.Rect{X: rect.X, Y: rect.Y, Width: rect.Width, Height: 1}, style)
	left = u.ownedText(left)
	meta := style
	if kind == "overlay" && right != "" {
		meta = u.style("raised")
	}
	room := u.paintRight(screen, rect, left, right, meta)
	putStyledText(screen, rect.X, rect.Y, room, u.fitName(left, room), style)
}

func (u *workspaceUI) writeChromeRow(screen uv.Screen, rect buffer.Rect, left, right, kind string) {
	left = u.ownedText(left)
	style := u.style(kind)
	room := u.paintRight(screen, rect, left, right, style)
	putStyledText(screen, rect.X, rect.Y, room, ansi.Truncate(left, max(0, room), u.ellipsis()), style)
}

func (u *workspaceUI) paintRight(screen uv.Screen, rect buffer.Rect, left, right string, style uv.Style) int {
	room := rect.Width
	if right == "" {
		return room
	}
	right = u.ownedText(right)
	rw := ansi.StringWidth(right)
	// Identity leads; optional right metadata disappears before it squeezes the
	// primary label to a handful of cells.
	if room >= rw+min(16, ansi.StringWidth(left))+3 {
		putStyledText(screen, rect.X+room-rw-1, rect.Y, rw, right, style)
		room -= rw + 2
	}
	return room
}
func (u *workspaceUI) ellipsis() string {
	if u.theme != nil && u.theme.ASCII {
		return "~"
	}
	return "…"
}

// Names often differ only in a ticket number or the last part of a branch.
// Keep both ends visible, measuring whole graphemes in terminal cells.
func (u *workspaceUI) fitName(name string, width int) string {
	length := ansi.StringWidth(name)
	if length <= width {
		return name
	}
	if width < 7 {
		return ansi.Truncate(name, max(0, width), u.ellipsis())
	}
	tail := textTail(name, length-width/3)
	return ansi.Truncate(name, width-ansi.StringWidth(tail), u.ellipsis()) + tail
}

// Drop whole graphemes through the cut, including a wide glyph spanning it.
// The remaining text must fit even when the cursor needs the very last cell.
func textTail(text string, drop int) string {
	for len(text) > 0 && drop > 0 {
		cluster, width := ansi.FirstGraphemeCluster(text, ansi.GraphemeWidth)
		text = text[len(cluster):]
		drop -= width
	}
	return text
}

func (u *workspaceUI) programLabel(id string) string {
	for _, p := range u.data.Programs {
		if p.TerminalID == id {
			return programName(p.Label)
		}
	}
	return ""
}
func programName(label string) string {
	switch strings.ToLower(label) {
	case "codex":
		return "Codex"
	case "claude":
		return "Claude"
	case "opencode":
		return "OpenCode"
	case "nvim":
		return "Nvim"
	case "vim":
		return "Vim"
	case "sh", "bash", "zsh", "fish", "dash", "ksh":
		return "Shell"
	}
	return label
}
func (u *workspaceUI) configuredProgramLabel(name string) string {
	switch strings.ToLower(name) {
	case "agent", "editor", "shell":
		if p, ok := u.config.Programs[name]; ok && len(p.FreshArgv) > 0 {
			return programName(filepath.Base(p.FreshArgv[0]))
		}
	}
	return name
}
func (u *workspaceUI) tabLabel(tab buffer.Tab) string {
	// Named tabs are labels, not a summary of their panes. Resolve only the
	// default agent/editor roles to their program; adding a split never appends
	// another name or a pane count to the tab.
	switch strings.ToLower(tab.Name) {
	case "shell":
		return "Shell"
	case "agent", "editor":
		role := strings.ToLower(tab.Name)
		original := initialPaneID(tab.ID)
		for _, n := range tab.Nodes {
			if n.ID == original {
				if label := u.programLabel(n.TerminalID); label != "" {
					return label
				}
			}
		}
		for _, n := range tab.Nodes {
			if n.Kind != "split" && u.data.Recipes[n.TerminalID] == role {
				if label := u.programLabel(n.TerminalID); label != "" {
					return label
				}
			}
		}
		// Empty slots still have their recipe's label after a close or hide.
		if saved := u.saved(); saved != nil {
			for _, terminal := range saved.Buffer.Terminals {
				if u.data.Recipes[terminal.ID] == role {
					if label := u.programLabel(terminal.ID); label != "" {
						return label
					}
				}
			}
		}
		if label := u.configuredProgramLabel(role); label != role {
			return label
		}
		primary := firstLeaf(tab)
		for _, n := range tab.Nodes {
			if n.ID == primary {
				if label := u.programLabel(n.TerminalID); label != "" {
					return label
				}
			}
		}
		return "New"
	}
	return tab.Name
}
func (u *workspaceUI) headerRows() int {
	if u.height < 6 {
		return min(1, u.height)
	}
	if u.compactBar() {
		if u.height >= 32 && u.width-u.workspaceLeft() >= 96 {
			return 3
		}
		return 1
	}
	return 2
}
func (u *workspaceUI) tabRow() int { return u.headerRows() / 2 }

// Only valid during paint. Layout queries outside a paint see current data.
type chromeLayout struct {
	bar   tabBar
	loans map[string]buffer.Location
}

type tabBar struct {
	labels               []tabCell
	start, active, total int
}

func (u *workspaceUI) tabBar() tabBar {
	if u.layout != nil {
		return u.layout.bar
	}
	bar := tabBar{start: ansi.StringWidth(u.ownedText(u.breadcrumb())) + 3}
	if saved := u.saved(); saved != nil {
		bar.labels = make([]tabCell, len(saved.Buffer.Tabs))
		for i, tab := range saved.Buffer.Tabs {
			bar.labels[i] = u.tabCell(tab, i)
			bar.total += bar.labels[i].width
			if tab.ID == u.tab {
				bar.active = i
			}
		}
	}
	return bar
}

func (u *workspaceUI) compactBar() bool {
	if u.layout != nil {
		bar := u.layout.bar
		return len(bar.labels) == 0 || bar.start+bar.total <= u.width-u.workspaceLeft()
	}
	// During resize and navigation only the fit matters. Stop at the first
	// overflowing tab without allocating a layout that will never be drawn.
	if saved := u.saved(); saved != nil {
		room := u.width - u.workspaceLeft() - ansi.StringWidth(u.ownedText(u.breadcrumb())) - 3
		for i, tab := range saved.Buffer.Tabs {
			room -= u.tabCell(tab, i).width
			if room < 0 {
				return false
			}
		}
	}
	return true
}

func (u *workspaceUI) breadcrumb() string {
	if w, ok := u.workspaces[u.workspace]; ok && w.RepositoryPath != "" {
		branch := w.Branch
		if branch == "" {
			branch = w.Label
		}
		return " " + filepath.Base(w.RepositoryPath) + " / " + branch
	}
	return " " + u.workspaceLabel(u.workspace)
}
func (u *workspaceUI) workspaceLabel(id string) string {
	if w, ok := u.workspaces[id]; ok {
		if w.Label != "" {
			return w.Label
		}
		if w.Branch != "" {
			return w.Branch
		}
		if w.Path != "" {
			return filepath.Base(w.Path)
		}
	}
	return "another buffer"
}
func (u *workspaceUI) locationLabel(location buffer.Location) string {
	label := u.workspaceLabel(location.WorkspaceID)
	for _, saved := range u.data.Buffers.Buffers {
		if saved.Buffer.WorkspaceID == location.WorkspaceID {
			for _, tab := range saved.Buffer.Tabs {
				if tab.ID == location.TabID {
					return label + " / " + u.tabLabel(tab)
				}
			}
		}
	}
	return label
}
func (u *workspaceUI) paintChrome(screen *uv.TerminalScreen) {
	x := u.workspaceLeft()
	width := max(0, u.width-x)
	rows := u.headerRows()
	tabY := rows / 2
	fillChrome(screen, buffer.Rect{Width: u.width, Height: rows}, u.style("surface"))
	if rows != 2 && u.height >= 6 {
		start := min(width, u.tabBar().start)
		u.paintBreadcrumb(screen, buffer.Rect{X: x, Y: tabY, Width: start})
		u.paintTabs(screen, buffer.Rect{X: x + start, Width: width - start}, tabY)
	} else {
		if rows == 2 {
			u.paintBreadcrumb(screen, buffer.Rect{X: x, Width: width})
		}
		u.paintTabs(screen, buffer.Rect{X: x, Width: width}, tabY)
	}
	if x > 0 {
		u.paintSidebar(screen)
	}
}

func (u *workspaceUI) paintBreadcrumb(screen uv.Screen, area buffer.Rect) {
	label := u.ownedText(u.breadcrumb())
	repo, branch, ok := strings.Cut(label, " / ")
	if !ok || area.Width < 12 {
		u.chrome(screen, area.X, area.Y, area.Width, u.fitName(label, area.Width), "location")
		return
	}
	if ansi.StringWidth(label) > area.Width {
		repo = u.fitName(repo, area.Width-3-min(area.Width/2, ansi.StringWidth(branch)))
	}
	prefix := repo + " / "
	width := ansi.StringWidth(prefix)
	putStyledText(screen, area.X, area.Y, width, prefix, u.style("surface"))
	putStyledText(screen, area.X+width, area.Y, area.Width-width, u.fitName(branch, area.Width-width), u.style("location"))
}

type tabCell struct {
	label, slot, suffix string
	width               int
}

func (u *workspaceUI) tabCell(tab buffer.Tab, index int) tabCell {
	label, slot := u.ownedText(u.tabLabel(tab)), ""
	if index < 9 {
		slot = strconv.Itoa(index+1) + " "
	}
	suffix := ""
	if slices.ContainsFunc(tab.Nodes, func(n buffer.Node) bool { return n.Kind == "placeholder" }) {
		suffix = u.ownedText(" ↗")
	}
	return tabCell{label, slot, suffix, min(22, 2+len(slot)+ansi.StringWidth(label+suffix))}
}

func (u *workspaceUI) paintTabs(screen uv.Screen, area buffer.Rect, y int) {
	bar := u.tabBar()
	labels, active, total := bar.labels, bar.active, bar.total
	if len(labels) == 0 || area.Width == 0 {
		return
	}
	// Anchor the strip to the active tab. Keep complete neighbors and reserve
	// the overflow marks up front so neither mark overwrites the active tab.
	start, stop := bar.visible(area.Width)
	gap, padding := 0, 1
	if area.Width > total+len(labels)-1 {
		gap = 1
		total += len(labels) - 1
		if area.Width > total+2*len(labels) {
			padding = 2
			total += 2 * len(labels)
		}
	}
	x := area.X + max(0, area.Width-total-1)
	end := area.X + area.Width
	if area.Width >= 8 {
		if start > 0 {
			u.chrome(screen, x, y, 1, "‹", "tab")
			x++
		}
		if stop < len(labels) {
			end--
			u.chrome(screen, end, y, 1, "›", "tab")
		}
	}
	for i := start; i < stop && x < end; i++ {
		kind := "tab"
		if i == active {
			kind = "tab-active"
		}
		label := labels[i]
		width := min(end-x, label.width+2*(padding-1))
		slot := label.slot
		if width < len(slot)+4 {
			slot = ""
		}
		suffix := label.suffix
		if width-len(slot) < 7 {
			suffix = ""
		}
		pad := min(padding, max(0, (width-1)/2))
		text := strings.Repeat(" ", pad) + slot + u.fitName(label.label, width-2*pad-len(slot)-ansi.StringWidth(suffix)) + suffix
		u.chrome(screen, x, y, width, text, kind)
		x += width + gap
	}
}

func (bar tabBar) visible(width int) (int, int) {
	if width >= bar.total {
		return 0, len(bar.labels)
	}
	start, stop := bar.active, bar.active+1
	fits := func(start, stop, used int) bool {
		if start > 0 {
			used++
		}
		if stop < len(bar.labels) {
			used++
		}
		return used <= width
	}
	used := bar.labels[start].width
	for start > 0 && fits(start-1, stop, used+bar.labels[start-1].width) {
		start--
		used += bar.labels[start].width
	}
	for stop < len(bar.labels) && fits(start, stop+1, used+bar.labels[stop].width) {
		used += bar.labels[stop].width
		stop++
	}
	return start, stop
}

type sidebarRow struct{ text, right, id, kind, activity string }

func (u *workspaceUI) sidebarRows() []sidebarRow {
	entries := u.worktreeEntries()
	rows := make([]sidebarRow, 0, len(entries)+1)
	repo := ""
	for _, e := range entries {
		if e.Repo != repo || len(rows) == 0 {
			if len(rows) > 0 {
				rows = append(rows, sidebarRow{kind: "rail"})
			}
			repo = e.Repo
			label := filepath.Base(repo)
			if label == "." || label == "" {
				label = "Repository"
			}
			rows = append(rows, sidebarRow{text: " " + label, kind: "repo"})
		}
		prefix, kind := "    ", "rail"
		if e.Unopened && e.State == "available" {
			prefix = "  · "
		}
		if e.ID == u.workspace {
			prefix = "  ● "
			if !u.sidebarFocused {
				kind = "worktree-current"
			}
		}
		if u.sidebarFocused && e.ID == u.sidebarSelection {
			prefix, kind = "  ▸ ", "selection"
		}
		right := ""
		if e.State != "available" {
			right = "[" + e.State + "]"
		}
		rows = append(rows, sidebarRow{text: prefix + e.Label, right: right, id: e.ID, kind: kind, activity: e.Activity})
	}
	return rows
}
func (u *workspaceUI) paintSidebar(screen uv.Screen) {
	width := u.sidebarWidth()
	if width == 0 || u.height < 3 {
		return
	}
	bottom := u.workspaceBottom()
	fillChrome(screen, buffer.Rect{Width: width, Height: bottom}, u.style("rail"))
	title, hint := "Worktrees", ""
	if u.sidebarFocused {
		title = "[Worktrees]"
		if !u.readOnly {
			hint = "+"
		}
	}
	titleY := 0
	if u.workspaceLeft() > 0 && u.headerRows() == 3 {
		titleY = 1
	}
	u.chromeRow(screen, buffer.Rect{Y: titleY, Width: width}, " "+title, hint, "rail-title")
	startY := titleY + 1
	if u.height >= 28 {
		startY++
	}
	rows := u.sidebarRows()
	room := max(0, bottom-startY)
	if hints := u.sidebarHints(width); len(hints) > 0 && sidebarHeight(rows)+1+len(hints) <= room {
		for i, hint := range hints {
			u.paintShortcut(screen, 1, bottom-len(hints)+i, hint, "rail")
		}
		room -= len(hints)
	}
	selected := u.workspace
	if u.sidebarFocused {
		selected = u.sidebarSelection
	}
	index := slices.IndexFunc(rows, func(r sidebarRow) bool { return r.id == selected })
	if room == 1 && index >= 0 {
		r := rows[index]
		u.choiceRow(screen, buffer.Rect{Y: startY, Width: width}, r.text, r.right, r.kind)
		return
	}
	start := sidebarStart(rows, index, room)
	if heading := sidebarHeading(rows, index); heading >= 0 && heading < start && room >= 3 {
		// Keep the selected buffer's repository visible when scrolling moves
		// its group heading off screen. This never changes navigation order.
		u.chrome(screen, 0, startY, width, rows[heading].text, "repo")
		startY++
		room--
		start = sidebarStart(rows, index, room)
	}
	// Retain the selected row and indicate both clipped ends of the list.
	used, end := 0, start
	for ; end < len(rows) && used+rows[end].height() <= room; end++ {
		u.paintSidebarRow(screen, rows[end], startY+used, width)
		used += rows[end].height()
	}
	if start > 0 && room > 0 {
		u.chrome(screen, width-1, startY, 1, "↑", "rail")
	}
	if end < len(rows) && room > 0 {
		u.chrome(screen, width-1, startY+room-1, 1, "↓", "rail")
	}
	if u.workspaceLeft() != 0 {
		line := uv.Cell{Content: u.ownedText("│"), Width: 1, Style: u.style("surface-border")}
		for y := 0; y < bottom; y++ {
			screen.SetCell(width, y, &line)
		}
	}
}

// Every worktree prefix is four cells wide, so labels and activity share a column.
const sidebarLabelColumn = 4

func (r sidebarRow) height() int {
	if r.id == "" {
		return 1
	}
	return 2
}

func sidebarHeight(rows []sidebarRow) int {
	total := 0
	for _, r := range rows {
		total += r.height()
	}
	return total
}

// First row to paint so the selected worktree's lines end inside room.
func sidebarStart(rows []sidebarRow, index, room int) int {
	if index < 0 {
		return 0
	}
	start, used := index, rows[index].height()
	for start > 0 && used+rows[start-1].height() <= room {
		start--
		used += rows[start].height()
	}
	return start
}

func sidebarHeading(rows []sidebarRow, index int) int {
	for i := index; i >= 0; i-- {
		if rows[i].kind == "repo" {
			return i
		}
	}
	return -1
}

func (u *workspaceUI) sidebarHints(width int) []shortcutHint {
	var hints []shortcutHint
	for _, h := range []struct {
		id   actionID
		text string
	}{{"sidebar.focus", "focus sidebar"}, {"sidebar.toggle", "hide sidebar"}} {
		if hint := u.shortcut(h.id, h.text); hint.width > 0 && hint.width+1 < width {
			hints = append(hints, hint)
		}
	}
	return hints
}

func (u *workspaceUI) paintSidebarRow(screen uv.Screen, r sidebarRow, y, width int) {
	// Reserve the outermost cell for scroll marks. Names then fit identically
	// on either side of a focus change, even when a row is highlighted.
	x, w := 0, max(1, width-1)
	if width >= 16 && r.id != "" {
		x, w = 1, width-2
		r.text = strings.TrimPrefix(r.text, " ")
	}
	u.choiceRow(screen, buffer.Rect{X: x, Y: y, Width: w}, r.text, r.right, r.kind)
	if r.id == "" {
		return
	}
	u.chrome(screen, x, y+1, w, "", r.kind)
	room := x + w - sidebarLabelColumn - 1
	if r.activity == "" || room <= 0 {
		return
	}
	label, mark := activityLabel(r.activity)
	text := u.ownedText(mark + " " + label)
	if ansi.StringWidth(text) > room {
		text = u.ownedText(mark)
	}
	putStyledText(screen, sidebarLabelColumn, y+1, room, text, u.activityStyle(r.activity, r.kind))
}

// Terminal-default themes mark highlighted rows with reverse video, where a
// tone foreground would become an unreadable background.
func (u *workspaceUI) activityStyle(state, kind string) uv.Style {
	s := u.style(kind)
	if u.theme.Workspace.TerminalDefaults && kind != "rail" {
		return s
	}
	s.Fg = u.style(activityTone(state)).Fg
	return s
}

func insetPane(rect buffer.Rect) bool { return rect.Width >= 26 && rect.Height >= 8 }

// Leave room for a heading and inset larger panes. Painting, cursor placement,
// pointer coordinates and PTY sizing share this calculation.
func paneContentRect(rect buffer.Rect) buffer.Rect {
	inset := insetPane(rect)
	if rect.Height >= 3 {
		rect.Y++
		rect.Height--
	}
	if inset {
		rect.X++
		rect.Width -= 2
		rect.Height--
	}
	return rect
}

func paneTerminalSize(rect buffer.Rect, columns int) buffer.Size {
	content := paneContentRect(rect)
	return buffer.Size{Width: max(2, min(content.Width, columns)), Height: max(2, min(content.Height, terminal.MaxRows))}
}
func (u *workspaceUI) terminalInfo(id string) terminal.Info {
	for _, info := range u.data.Host.Terminals {
		if info.TerminalID == id {
			return info
		}
	}
	return terminal.Info{}
}
func (u *workspaceUI) loanSources() map[string]buffer.Location {
	if u.layout != nil {
		return u.layout.loans
	}
	var sources map[string]buffer.Location
	for _, b := range u.data.Buffers.Buffers {
		for _, loan := range b.Buffer.Loans {
			if sources == nil {
				sources = make(map[string]buffer.Location)
			}
			sources[loan.TerminalID] = loan.Source
		}
	}
	return sources
}

func (u *workspaceUI) paneHeading(place buffer.Placement) (label, state, origin string) {
	name := u.programLabel(place.TerminalID)
	if name == "" {
		name = u.tabLabel(u.currentTab())
	}
	if name == "" {
		name = "terminal"
	}
	info := u.terminalInfo(place.TerminalID)
	disconnected := false
	if p := u.panes[place.PaneID]; p != nil {
		frame, _, err, _ := p.read()
		disconnected = err != nil
		if frame != nil {
			info = frame.Info
		}
	}
	if source, ok := u.loanSources()[place.TerminalID]; ok && !place.Placeholder {
		if source.WorkspaceID == u.workspace {
			origin = "same worktree"
			if saved := u.saved(); saved != nil {
				for i, tab := range saved.Buffer.Tabs {
					if tab.ID == source.TabID {
						origin = fmt.Sprintf("tab %d", i+1)
						break
					}
				}
			}
		} else {
			origin = u.workspaceLabel(source.WorkspaceID)
		}
	}
	state = info.State
	if state == "running" {
		state = ""
	}
	if info.State == "" {
		state = "not started"
	}
	if state == "exited" {
		state = "exited " + exitLabel(info)
		if place.Rect.Width >= 48 && !u.readOnly {
			state += " · " + u.keyHint("pane.actions") + " restart"
		}
	}
	if place.Placeholder {
		state = "away"
	}
	if disconnected {
		state = "disconnected"
	}
	marker := "○ "
	if place.PaneID == u.focus && !u.sidebarFocused {
		marker = "● "
	}
	return marker + name, state, origin
}

func (u *workspaceUI) paneDetail(width int, label, state, origin, action string) string {
	if state == "" && origin == "" && action == "" {
		return ""
	}
	room := max(0, width-min(16, ansi.StringWidth(u.ownedText(label)))-3)
	state = u.ownedText(state)
	separator := u.ownedText(" · ")
	sepWidth := ansi.StringWidth(separator)
	stateWidth, actionWidth := ansi.StringWidth(state), ansi.StringWidth(action)
	if actionWidth > 0 && actionWidth+stateWidth+sepWidth <= room {
		room -= actionWidth + sepWidth
	} else {
		action = ""
	}
	parts := make([]string, 0, 3)
	if state != "" {
		parts = append(parts, ansi.Truncate(state, room, u.ellipsis()))
		room -= stateWidth + sepWidth
	}
	if origin != "" && room >= 5 {
		parts = append(parts, ansi.Truncate(u.ownedText("↳ "+origin), room, u.ellipsis()))
	}
	if action != "" {
		parts = append(parts, action)
	}
	return strings.Join(parts, separator)
}

// Roomy layouts can outline panes using their existing reserved cells.
// Keep the single shared divider when any pane cannot fit an outline.
func (u *workspaceUI) framePanes() bool {
	if u.width < 72 || u.geometry.Narrow {
		return false
	}
	return !slices.ContainsFunc(u.geometry.Panes, func(p buffer.Placement) bool { return !insetPane(p.Rect) })
}

func (u *workspaceUI) paintPaneDividers(screen uv.Screen) {
	area := u.contentArea()
	stroke := uv.Cell{Content: u.ownedText("│"), Width: 1, Style: u.style("divider")}
	for _, pane := range u.geometry.Panes {
		r := pane.Rect
		right, bottom := r.X+r.Width, r.Y+r.Height
		if right < area.X+area.Width {
			for y := r.Y; y < bottom; y++ {
				screen.SetCell(right, y, &stroke)
			}
		}
		if bottom < area.Y+area.Height {
			u.chrome(screen, r.X, bottom, r.Width, strings.Repeat("─", r.Width), "divider")
		}
	}
}

func (u *workspaceUI) paintPaneHeading(screen uv.Screen, place buffer.Placement, framed bool) {
	r := place.Rect
	if paneContentRect(r) == r {
		return
	}
	focused := place.PaneID == u.focus && !u.sidebarFocused
	if framed {
		kind := "divider"
		if focused {
			kind = "pane-frame-active"
		}
		u.paintBox(screen, r, kind)
	}
	left, state, origin := u.paneHeading(place)
	// An ordinary solo pane already has a tab label above it.
	if len(u.geometry.Panes) == 1 && state == "" && origin == "" && !u.zoom && !u.geometry.Narrow {
		return
	}
	kind, action := "pane-heading", ""
	if focused {
		kind = "pane-heading-active"
		if origin != "" && !u.readOnly {
			if key := u.keyHint("pane.return"); key != "palette" {
				action = key + " return"
			}
		}
	}
	if framed {
		kind = "muted"
		if focused {
			kind = "pane-title-active"
		}
		inner := buffer.Rect{X: r.X + 1, Y: r.Y, Width: r.Width - 2}
		title := " " + left + " "
		u.writeChromeRow(screen, inner, title, u.paneDetail(inner.Width, title, state, origin, action), kind)
		return
	}
	pad := 0
	if insetPane(r) {
		pad = 1
	}
	u.chromeRow(screen, buffer.Rect{X: r.X, Y: r.Y, Width: r.Width}, strings.Repeat(" ", pad+1)+left,
		u.paneDetail(r.Width-pad-1, left, state, origin, action), kind)
}
func (u *workspaceUI) paintEmptyPane(screen uv.Screen, rect buffer.Rect, title, detail string) {
	u.paintPaneNotice(screen, rect, title, detail, "muted")
}
func (u *workspaceUI) paintPaneNotice(screen uv.Screen, rect buffer.Rect, title, detail, kind string) {
	if rect.Width <= 0 || rect.Height <= 0 {
		return
	}
	x := rect.X + min(3, max(0, rect.Width/12))
	width := max(0, rect.Width-(x-rect.X)*2)
	lines := wrapChrome(ansi.Wrap(u.ownedText(title), width, ""), width)
	var hints []string
	if detail != "" {
		hints = wrapChrome(ansi.Wrap(u.ownedText(detail), width, ""), width)
	}
	// Keep an action hint visible even when a diagnostic needs several lines.
	lineCount := min(len(lines), max(1, rect.Height-2))
	hintCount := min(len(hints), max(0, rect.Height-lineCount-1))
	total := lineCount + hintCount
	if hintCount > 0 {
		total++
	}
	y := rect.Y + max(0, (rect.Height-total)/2)
	for i := 0; i < lineCount; i++ {
		u.chrome(screen, x, y+i, width, lines[i], kind)
	}
	for i := 0; i < hintCount; i++ {
		u.chrome(screen, x, y+lineCount+1+i, width, hints[i], "muted")
	}
}

func (u *workspaceUI) footerInstructions(full, compact string) string {
	if ansi.StringWidth(u.ownedText(full))+u.footerHelp().width+4 > u.width {
		return compact
	}
	return full
}

func (u *workspaceUI) placeholderText(id string) (string, string) {
	for _, b := range u.data.Buffers.Buffers {
		for _, loan := range b.Buffer.Loans {
			if loan.TerminalID == id {
				hint := "Enter returns this same program here · " + u.keyHint("buffer.pick") + " switch buffers"
				if u.readOnly {
					hint = "Read only · " + u.keyHint("buffer.pick") + " switch buffers"
				}
				return "Working in " + u.locationLabel(loan.Destination), hint
			}
		}
	}
	return "This program is beside another pane", "Enter returns it here"
}

var chromeWhitespace = strings.NewReplacer("\n", " ", "\t", " ")
var chromeASCII = strings.NewReplacer("·", "|", "↑", "^", "↓", "v", "…", "~", "–", "-", "›", ">", "‹", "<", "▸", ">", "✳", "*", "│", "|", "─", "-", "╭", "+", "╮", "+", "╰", "+", "╯", "+", "┬", "+", "┼", "+", "×", "x", "←", "<", "↗", ">", "↳", ">", "⑂", "-", "▱", "+", "○", "o", "●", "*")

func (u *workspaceUI) ownedText(text string) string {
	if u.theme == nil {
		u.style("muted")
	}
	text = chromeWhitespace.Replace(uitheme.Clean(text))
	if u.theme.ASCII {
		return chromeASCII.Replace(text)
	}
	return text
}
