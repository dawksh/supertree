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
	case "rail":
		fg, bg = p.Muted, p.Rail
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
		fg, bg = p.Muted, p.Rail
	case "border":
		fg, bg = p.Border, p.Surface
	case "pane-focus":
		fg, bg = p.Focus, p.Surface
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
	if u.height < 6 {
		return min(1, u.height)
	}
	if u.compactBar() {
		return 1
	}
	return 2
}
func (u *workspaceUI) tabRow() int { return max(0, u.headerRows()-1) }

// Keep the header height stable as program names are discovered or changed.
func (u *workspaceUI) compactBar() bool {
	saved := u.saved()
	return saved != nil && len(saved.Buffer.Tabs) <= 4 && u.width-u.workspaceLeft() >= 32+16*len(saved.Buffer.Tabs)
}

func (u *workspaceUI) breadcrumb() string {
	if w, ok := u.workspaces[u.workspace]; ok && w.RepositoryPath != "" {
		branch := w.Branch
		if branch == "" {
			branch = w.Label
		}
		return " ⑂ " + filepath.Base(w.RepositoryPath) + " / " + branch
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
					return label + " / " + tab.Name
				}
			}
		}
	}
	return label
}
func (u *workspaceUI) paintChrome(screen *uv.TerminalScreen) {
	x := u.workspaceLeft()
	width := max(0, u.width-x)
	fillChrome(screen, buffer.Rect{Width: u.width, Height: u.headerRows()}, u.style("surface"))
	if u.compactBar() {
		tabs := u.paintTabs(screen, buffer.Rect{X: x + 24, Width: width - 24}, true)
		u.chrome(screen, x, 0, tabs-x-1, u.breadcrumb(), "surface")
	} else {
		if u.headerRows() > 1 {
			u.chrome(screen, x, 0, width, u.breadcrumb(), "surface")
		}
		u.paintTabs(screen, buffer.Rect{X: x, Width: width}, false)
	}
	u.paintSidebar(screen)
}

func (u *workspaceUI) paintTabs(screen uv.Screen, area buffer.Rect, rightAlign bool) int {
	saved := u.saved()
	if saved == nil || area.Width == 0 {
		return area.X
	}
	type tabCell struct {
		label, slot string
		width       int
	}
	labels := make([]tabCell, len(saved.Buffer.Tabs))
	active, total := 0, 0
	for i, t := range saved.Buffer.Tabs {
		label, slot := u.ownedText(u.tabLabel(t)), fmt.Sprintf(" [%d] ", i+1)
		labels[i] = tabCell{label, slot, min(22, 1+len(slot)+ansi.StringWidth(label))}
		total += labels[i].width
		if t.ID == u.tab {
			active = i
		}
	}
	if rightAlign && total < area.Width {
		area.X += area.Width - total
		area.Width = total
	}
	start := 0
	for start < active {
		n := 0
		for i := start; i <= active; i++ {
			n += labels[i].width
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
	end := area.X + area.Width
	for i := start; i < len(labels) && x < end; i++ {
		kind := "tab"
		if i == active {
			kind = "tab-active"
		}
		label := labels[i]
		width := min(end-x, label.width)
		text := " " + label.label
		if room := width - len(label.slot) - 1; room > 0 {
			text = " " + ansi.Truncate(label.label, room, u.ellipsis()) + label.slot
		}
		u.chrome(screen, x, y, width, text, kind)
		x += width
		if x >= end && i+1 < len(labels) && i != active {
			u.chrome(screen, end-1, y, 1, "›", "tab")
		}
	}
	return area.X
}

type sidebarRow struct{ text, right, id, kind string }

func (u *workspaceUI) sidebarRows() []sidebarRow {
	rows := []sidebarRow{}
	repo := ""
	for _, e := range u.bufferEntries() {
		if e.Repo != repo || len(rows) == 0 {
			if len(rows) > 0 {
				rows = append(rows, sidebarRow{kind: "rail"})
			}
			repo = e.Repo
			label := filepath.Base(repo)
			if label == "." || label == "" {
				label = "Repository"
			}
			rows = append(rows, sidebarRow{text: " ▱ " + label, kind: "repo"})
		}
		prefix, kind := "  ⑂ ", "rail"
		if e.ID == u.workspace {
			kind = "active"
		}
		if u.sidebarFocused && e.ID == u.sidebarSelection {
			prefix, kind = "  ▸ ", "selection"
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
	fillChrome(screen, buffer.Rect{Width: width, Height: u.height - 1}, u.style("rail"))
	title := "Worktrees"
	if u.sidebarFocused {
		title = "[Worktrees]"
	}
	u.chrome(screen, 0, 0, width, " "+title, "rail")
	startY := 1
	rows := u.sidebarRows()
	room := max(0, u.height-1-startY)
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
		u.chrome(screen, width-2, startY, 1, "↑", "rail")
	}
	if start+room < len(rows) && room > 0 {
		u.chrome(screen, width-2, startY+room-1, 1, "↓", "rail")
	}
	if u.width >= 72 {
		for y := 0; y < u.height-1; y++ {
			u.chrome(screen, width, y, 1, "│", "surface-border")
		}
	}
}

func framedPane(rect buffer.Rect) bool { return rect.Width >= 26 && rect.Height >= 8 }

// Pane chrome owns its perimeter. Compact panes keep their usable rows and
// columns. Painting, cursor placement and PTY sizing share this calculation.
func paneContentRect(rect buffer.Rect) buffer.Rect {
	frame := framedPane(rect)
	if rect.Height >= 3 {
		rect.Y++
		rect.Height--
	}
	if frame {
		rect.X++
		rect.Width -= 2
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
	origin := ""
	for _, b := range u.data.Buffers.Buffers {
		for _, loan := range b.Buffer.Loans {
			if loan.TerminalID == place.TerminalID && !place.Placeholder && loan.Source.WorkspaceID != u.workspace {
				origin = u.workspaceLabel(loan.Source.WorkspaceID)
			}
		}
	}
	state := info.State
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
	if origin != "" {
		if state != "" {
			state += " · "
		}
		state += origin
	}
	marker := "○ "
	if place.PaneID == u.focus && !u.sidebarFocused {
		marker = "● "
	}
	return marker + name, state
}
func (u *workspaceUI) paintPaneFrame(screen uv.Screen, place buffer.Placement) {
	r := place.Rect
	if paneContentRect(r) == r {
		return
	}
	kind, edge := "raised", "border"
	if place.PaneID == u.focus && !u.sidebarFocused {
		kind, edge = "active", "pane-focus"
	}
	left, right := u.paneHeading(place)
	if !framedPane(r) {
		u.chromeRow(screen, r, left, right, kind)
		return
	}
	line := strings.Repeat("─", r.Width-2)
	u.chrome(screen, r.X, r.Y, r.Width, "╭"+line+"╮", edge)
	u.chrome(screen, r.X, r.Y+r.Height-1, r.Width, "╰"+line+"╯", edge)
	stroke := uv.Cell{Content: u.ownedText("│"), Width: 1, Style: u.style(edge)}
	for y := r.Y + 1; y < r.Y+r.Height-1; y++ {
		screen.SetCell(r.X, y, &stroke)
		screen.SetCell(r.X+r.Width-1, y, &stroke)
	}
	// An ordinary solo pane already has a tab label above it.
	if len(u.geometry.Panes) == 1 && right == "" {
		return
	}
	width := r.Width - 4
	if right != "" {
		u.chromeRow(screen, buffer.Rect{X: r.X + 2, Y: r.Y, Width: width}, left, right, kind)
		return
	}
	shift := u.motion.headingOffset(place)
	u.chrome(screen, r.X+3+shift, r.Y, min(r.Width-4-shift, ansi.StringWidth(left)+2), " "+left+" ", kind)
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
		return strings.NewReplacer("·", "|", "↑", "^", "↓", "v", "…", "~", "–", "-", "›", ">", "‹", "<", "▸", ">", "✳", "*", "│", "|", "─", "-", "╭", "+", "╮", "+", "╰", "+", "╯", "+", "┬", "+", "┼", "+", "×", "x", "←", "<", "⑂", "-", "▱", "+", "○", "o", "●", "*").Replace(text)
	}
	return text
}
