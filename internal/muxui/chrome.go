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
	t := u.theme
	p := t.Workspace
	fg, bg := p.Text, p.Canvas
	switch kind {
	case "brand":
		bg = p.Surface
	case "surface", "tab":
		fg, bg = p.Muted, p.Surface
	case "raised", "disabled":
		fg, bg = p.Muted, p.Raised
	case "overlay":
		bg = p.Raised
	case "active", "tab-active":
		fg, bg = p.Accent, p.Selection
		if p.TerminalDefaults {
			fg = fmt.Sprint(t.Accent.GetForeground())
		}
	case "selection":
		bg = p.Selection
	case "repo":
		fg, bg = p.Text, p.Surface
	case "border":
		fg = p.Border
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
	case "muted":
		fg = p.Muted
	}
	s := uv.Style{}
	if !t.Plain {
		s.Fg, s.Bg = chromeColor(fg), chromeColor(bg)
	}
	switch kind {
	case "brand":
		s.Attrs = uv.AttrBold
	case "active", "tab-active", "selection", "danger-selected":
		s.Attrs = uv.AttrBold
		if p.TerminalDefaults {
			s.Attrs |= uv.AttrReverse
		}
	}
	if kind == "tab-active" {
		s.Underline = uv.UnderlineSingle
	}
	return s
}

func fillChrome(screen uv.Screen, rect buffer.Rect, style uv.Style) {
	bounds := screen.Bounds()
	for y := max(0, rect.Y); y < min(bounds.Dy(), rect.Y+rect.Height); y++ {
		for x := max(0, rect.X); x < min(bounds.Dx(), rect.X+rect.Width); x++ {
			c := uv.EmptyCell
			c.Style = style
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
	left, right = u.ownedText(left), u.ownedText(right)
	u.chrome(screen, rect.X, rect.Y, rect.Width, "", kind)
	room := rect.Width
	rw := ansi.StringWidth(right)
	// Identity leads; optional right metadata disappears before it squeezes the
	// primary label to a handful of cells.
	if right != "" && room >= rw+min(16, ansi.StringWidth(left))+3 {
		putStyledText(screen, rect.X+room-rw-1, rect.Y, rw, right, u.style(kind))
		room -= rw + 2
	}
	putStyledText(screen, rect.X, rect.Y, room, ansi.Truncate(left, max(0, room), u.ellipsis()), u.style(kind))
}
func (u *workspaceUI) ellipsis() string {
	if u.theme != nil && u.theme.ASCII {
		return "~"
	}
	return "…"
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
	case "nvim":
		return "Nvim"
	case "vim":
		return "Vim"
	case "sh", "bash", "zsh", "fish", "dash", "ksh":
		return "Shell"
	}
	return label
}
func (u *workspaceUI) tabLabel(tab buffer.Tab) string {
	// Named tabs are labels, not a summary of their panes. Resolve only the
	// default agent/editor roles to their program; adding a split never appends
	// another name or a pane count to the tab.
	switch strings.ToLower(tab.Name) {
	case "shell":
		return "Shell"
	case "agent", "editor":
		primary := firstLeaf(tab)
		for _, n := range tab.Nodes {
			if n.Kind != "split" && u.data.Recipes[n.TerminalID] == strings.ToLower(tab.Name) {
				if label := u.programLabel(n.TerminalID); label != "" {
					return label
				}
			}
		}
		for _, n := range tab.Nodes {
			if n.ID == primary {
				if label := u.programLabel(n.TerminalID); label != "" {
					return label
				}
			}
		}
		// Empty slots still have their recipe's label after a close or hide.
		if saved := u.saved(); saved != nil {
			for _, terminal := range saved.Buffer.Terminals {
				if u.data.Recipes[terminal.ID] == strings.ToLower(tab.Name) {
					if label := u.programLabel(terminal.ID); label != "" {
						return label
					}
				}
			}
		}
		if p, ok := u.config.Programs[strings.ToLower(tab.Name)]; ok && len(p.FreshArgv) > 0 {
			return programName(filepath.Base(p.FreshArgv[0]))
		}
		return "New"
	}
	return tab.Name
}
func (u *workspaceUI) headerRows() int {
	if u.height >= 12 {
		return 3
	}
	if u.height >= 6 {
		return 2
	}
	return min(1, u.height)
}
func (u *workspaceUI) tabRow() int { return max(0, u.headerRows()-1) }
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
					return label + " / " + tab.Name
				}
			}
		}
	}
	return label
}
func (u *workspaceUI) terminalCount() int { return len(u.data.Host.Terminals) }

func (u *workspaceUI) paintChrome(screen *uv.TerminalScreen) {
	area := u.contentArea()
	for y := 0; y < u.headerRows(); y++ {
		u.chrome(screen, 0, y, u.width, "", "surface")
	}
	if u.headerRows() > 1 {
		u.chromeRow(screen, buffer.Rect{Y: 0, Width: u.width}, " ✳ supertree", u.keyHint("help")+" keys  "+u.keyHint("detach")+" detach ", "surface")
		u.chrome(screen, 0, 0, min(15, u.width), " ✳ supertree", "brand")
	}
	if u.headerRows() > 2 {
		location := " " + u.workspaceLabel(u.workspace)
		if w, ok := u.workspaces[u.workspace]; ok {
			repo := filepath.Base(w.RepositoryPath)
			branch := w.Branch
			if branch == "" {
				branch = w.Label
			}
			location = " " + repo + " / " + branch
		}
		mode := "native"
		if u.readOnly {
			mode = "read only"
		}
		u.chromeRow(screen, buffer.Rect{X: area.X, Y: 1, Width: area.Width}, location, mode+" ", "surface")
	}
	u.paintTabs(screen, area)
	u.paintSidebar(screen)
	for _, pane := range u.geometry.Panes {
		r := pane.Rect
		if r.X > area.X {
			for y := r.Y; y < r.Y+r.Height; y++ {
				u.chrome(screen, r.X-1, y, 1, "│", "border")
			}
		}
		if r.Y > area.Y {
			u.chrome(screen, r.X, r.Y-1, r.Width, strings.Repeat("─", max(0, r.Width)), "border")
		}
	}
}
func (u *workspaceUI) paintTabs(screen uv.Screen, area buffer.Rect) {
	saved := u.saved()
	if saved == nil {
		return
	}
	labels := make([]string, len(saved.Buffer.Tabs))
	active := 0
	for i, t := range saved.Buffer.Tabs {
		labels[i] = u.ownedText(fmt.Sprintf(" %d %s ", i+1, u.tabLabel(t)))
		if t.ID == u.tab {
			active = i
		}
	}
	start := 0
	for start < active {
		n := 0
		for i := start; i <= active; i++ {
			n += ansi.StringWidth(labels[i])
		}
		if n <= area.Width-2 {
			break
		}
		start++
	}
	x := area.X
	y := u.tabRow()
	if start > 0 {
		u.chrome(screen, x, y, 2, "‹ ", "tab")
		x += 2
	}
	for i := start; i < len(labels) && x < u.width; i++ {
		kind := "tab"
		if i == active {
			kind = "tab-active"
		}
		width := min(u.width-x, ansi.StringWidth(labels[i]))
		u.chrome(screen, x, y, width, labels[i], kind)
		x += width
		if x >= u.width && i+1 < len(labels) {
			u.chrome(screen, u.width-1, y, 1, "›", "tab")
		}
	}
}

type sidebarRow struct{ text, right, id, kind string }

func (u *workspaceUI) sidebarRows() []sidebarRow {
	rows := []sidebarRow{}
	repo := ""
	for _, e := range u.bufferEntries() {
		if e.Repo != repo || len(rows) == 0 {
			if len(rows) > 0 {
				rows = append(rows, sidebarRow{kind: "surface"})
			}
			repo = e.Repo
			label := filepath.Base(repo)
			if label == "." || label == "" {
				label = "Repository"
			}
			rows = append(rows, sidebarRow{text: " " + label, kind: "repo"})
		}
		prefix, kind := "  ", "surface"
		if e.ID == u.workspace {
			prefix, kind = "▸ ", "active"
		}
		if u.sidebarFocused && e.ID == u.sidebarSelection {
			prefix, kind = "> ", "selection"
		}
		right := ""
		if e.State != "available" {
			right = "[" + e.State + "]"
		}
		rows = append(rows, sidebarRow{text: prefix + e.Label, right: right, id: e.ID, kind: kind})
	}
	return rows
}
func (u *workspaceUI) paintSidebar(screen uv.Screen) {
	width := u.sidebarWidth()
	if width == 0 || u.height < 3 {
		return
	}
	fillChrome(screen, buffer.Rect{Width: width, Height: u.height - 1}, u.style("surface"))
	title := "Buffers"
	if u.sidebarFocused {
		title = "[Buffers]"
	}
	startY := 0
	if u.headerRows() > 1 {
		u.chrome(screen, 0, 0, width, " ✳ supertree", "brand")
		startY = 1
	}
	u.chromeRow(screen, buffer.Rect{Y: startY, Width: width}, " "+title, fmt.Sprint(len(u.bufferEntries()))+" ", "surface")
	startY++
	if u.headerRows() > 2 {
		u.chrome(screen, 0, startY, width, " "+u.keyHint("buffer.pick")+" switch buffers", "surface")
		startY++
	}
	rows := u.sidebarRows()
	footer := 0
	if u.height >= 18 {
		footer = 3
	}
	if u.height >= 32 && len(rows)+startY+8 < u.height {
		footer = 8
	}
	room := max(0, u.height-1-footer-startY)
	selected := u.workspace
	if u.sidebarFocused {
		selected = u.sidebarSelection
	}
	index := slices.IndexFunc(rows, func(r sidebarRow) bool { return r.id == selected })
	start := max(0, index-room+1)
	if start > 0 && room >= 3 {
		// Keep the selected buffer's repository visible when scrolling moves
		// its group heading off screen. This never changes navigation order.
		for i := index; i >= 0; i-- {
			if rows[i].kind == "repo" {
				u.chrome(screen, 0, startY, width, rows[i].text, "repo")
				startY++
				room--
				start = max(0, index-room+1)
				break
			}
		}
	}
	// Retain the selected row and indicate both clipped ends of the list.
	for i := start; i < len(rows) && i-start < room; i++ {
		r := rows[i]
		u.chromeRow(screen, buffer.Rect{Y: startY + i - start, Width: width}, r.text, r.right, r.kind)
	}
	if start > 0 && room > 0 {
		u.chrome(screen, width-2, startY, 1, "↑", "surface")
	}
	if start+room < len(rows) && room > 0 {
		u.chrome(screen, width-2, startY+room-1, 1, "↓", "surface")
	}
	bottom := u.height - 1 - footer
	if footer == 8 {
		for i, line := range []string{"    ╭┬╮", "    ╰┼╯", "     │", " room to branch."} {
			u.chrome(screen, 0, bottom+i, width, line, "surface")
		}
	}
	if footer > 0 {
		u.chrome(screen, 0, u.height-3, width, fmt.Sprintf(" %d terminals · native", u.terminalCount()), "surface")
		u.chrome(screen, 0, u.height-2, width, " "+u.keyHint("sidebar.toggle")+" hide sidebar", "surface")
	}
	if u.width >= 72 {
		for y := 0; y < u.height-1; y++ {
			u.chrome(screen, width, y, 1, "│", "surface-border")
		}
	}
}

// A header consumes a reserved row, never the first row of the child screen.
// Tiny panes retain their entire content rectangle instead of unusable chrome.
func paneContentRect(rect buffer.Rect) buffer.Rect {
	if rect.Height >= 3 {
		rect.Y++
		rect.Height--
	}
	return rect
}
func (u *workspaceUI) terminalInfo(id string) terminal.Info {
	for _, info := range u.data.Host.Terminals {
		if info.TerminalID == id {
			return info
		}
	}
	return terminal.Info{}
}
func (u *workspaceUI) paneHeading(place buffer.Placement) (string, string) {
	name := u.programLabel(place.TerminalID)
	if name == "" {
		name = u.currentTab().Name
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
	origin := ""
	for _, b := range u.data.Buffers.Buffers {
		for _, loan := range b.Buffer.Loans {
			if loan.TerminalID == place.TerminalID && !place.Placeholder {
				origin = " ← " + u.workspaceLabel(loan.Source.WorkspaceID) + " · " + u.keyHint("pane.return") + " return"
			}
		}
	}
	state := info.State
	if state == "" {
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
	marker := "  "
	if place.PaneID == u.focus {
		marker = "▸ "
	}
	return marker + name + origin, state + " "
}
func (u *workspaceUI) paintPaneHeader(screen uv.Screen, place buffer.Placement) {
	if paneContentRect(place.Rect) == place.Rect {
		return
	}
	kind := "raised"
	if place.PaneID == u.focus && !u.sidebarFocused {
		kind = "active"
	}
	left, right := u.paneHeading(place)
	u.chromeRow(screen, buffer.Rect{X: place.Rect.X, Y: place.Rect.Y, Width: place.Rect.Width}, left, right, kind)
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
	lines := wrapChrome(u.ownedText(title), width)
	hints := wrapChrome(u.ownedText(detail), width)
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

func (u *workspaceUI) ownedText(text string) string {
	if u.theme == nil {
		u.style("muted")
	}
	text = strings.NewReplacer("\n", " ", "\t", " ").Replace(uitheme.Clean(text))
	if u.theme.ASCII {
		return strings.NewReplacer("·", "|", "↑", "^", "↓", "v", "…", "~", "–", "-", "›", ">", "‹", "<", "▸", ">", "✳", "*", "│", "|", "─", "-", "╭", "+", "╮", "+", "╰", "+", "╯", "+", "┬", "+", "┼", "+", "×", "x", "←", "<").Replace(text)
	}
	return text
}
