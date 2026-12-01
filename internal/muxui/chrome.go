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
	"github.com/dawksh/supertree/internal/uitheme"
)

func (u *workspaceUI) style(kind string) uv.Style {
	t := u.theme
	if t == nil {
		value := uitheme.New()
		u.theme = &value
		t = &value
	}
	if t.Plain {
		return uv.Style{}
	}
	source := t.Muted
	switch kind {
	case "active":
		source = t.Accent
	case "repo":
		source = t.Repo
	case "error":
		source = t.Error
	}
	foreground := source.GetForeground()
	var c color.Color = foreground
	// Preserve ANSI indices instead of baking the terminal's palette into RGB.
	if index, err := strconv.Atoi(fmt.Sprint(foreground)); err == nil && index >= 0 && index <= 255 {
		c = ansi.IndexedColor(index)
	}
	return uv.Style{Fg: c}
}
func (u *workspaceUI) chrome(screen uv.Screen, x, y, width int, text, kind string) {
	putStyledText(screen, x, y, width, text, u.style(kind))
}
func (u *workspaceUI) programLabel(id string) string {
	for _, p := range u.data.Programs {
		if p.TerminalID == id {
			switch strings.ToLower(p.Label) {
			case "codex":
				return "Codex"
			case "claude":
				return "Claude"
			case "nvim":
				return "Nvim"
			case "vim":
				return "Vim"
			}
			return p.Label
		}
	}
	return ""
}
func (u *workspaceUI) tabCaption(tab buffer.Tab) string {
	labels := []string{}
	away := false
	for _, n := range tab.Nodes {
		if n.Kind == "placeholder" {
			away = true
		}
		if n.Kind != "pane" {
			continue
		}
		label := u.programLabel(n.TerminalID)
		if label != "" && !strings.EqualFold(label, tab.Name) && !slices.Contains(labels, label) {
			labels = append(labels, label)
		}
	}
	caption := ""
	if len(labels) > 0 {
		caption = " " + strings.Join(labels, "+")
	}
	if away {
		caption += " (away)"
	}
	return caption
}
func (u *workspaceUI) paintChrome(screen *uv.TerminalScreen) {
	area := u.contentArea()
	x := area.X
	if saved := u.saved(); saved != nil {
		labels := make([]string, len(saved.Buffer.Tabs))
		active := 0
		for i, tab := range saved.Buffer.Tabs {
			labels[i] = fmt.Sprintf(" %d %s%s ", i+1, tab.Name, u.tabCaption(tab))
			if tab.ID == u.tab {
				active = i
				labels[i] = fmt.Sprintf(" %d [%s]%s ", i+1, tab.Name, u.tabCaption(tab))
			}
		}
		start := 0
		for start < active {
			width := 0
			for i := start; i <= active; i++ {
				width += ansi.StringWidth(labels[i])
			}
			if width <= area.Width-2 {
				break
			}
			start++
		}
		if start > 0 && x < u.width {
			u.chrome(screen, x, 0, 2, "< ", "muted")
			x += 2
		}
		for i := start; i < len(labels) && x < u.width; i++ {
			kind := "muted"
			if i == active {
				kind = "active"
			}
			width := min(u.width-x, ansi.StringWidth(labels[i]))
			u.chrome(screen, x, 0, width, labels[i], kind)
			x += width
			if x >= u.width && i+1 < len(labels) {
				u.chrome(screen, u.width-1, 0, 1, ">", "muted")
			}
		}
	}

	u.paintSidebar(screen)
	// Dividers occupy the geometry module's reserved cells; no child cell is
	// replaced by pane chrome. Active focus also has a textual footer cue.
	for _, pane := range u.geometry.Panes {
		kind := "muted"
		if pane.PaneID == u.focus {
			kind = "active"
		}
		r := pane.Rect
		if r.X > area.X {
			for y := r.Y; y < r.Y+r.Height; y++ {
				u.chrome(screen, r.X-1, y, 1, "|", kind)
			}
		}
		if r.Y > area.Y {
			for x := r.X; x < r.X+r.Width; x++ {
				u.chrome(screen, x, r.Y-1, 1, "-", kind)
			}
		}
	}
}
func (u *workspaceUI) paintSidebar(screen uv.Screen) {
	width := u.sidebarWidth()
	if width == 0 || u.height < 3 {
		return
	}
	for y := 0; y < u.height-1; y++ {
		for x := 0; x < width; x++ {
			screen.SetCell(x, y, &uv.EmptyCell)
		}
	}
	title := "Buffers"
	if u.sidebarFocused {
		title = "[Buffers]"
	}
	u.chrome(screen, 0, 0, width, title, "active")
	type row struct{ text, id, kind string }
	rows := []row{}
	repo := ""
	for _, e := range u.bufferEntries() {
		if e.Repo != repo {
			repo = e.Repo
			label := filepath.Base(repo)
			if label == "." || label == "" {
				label = "Repository"
			}
			rows = append(rows, row{text: label, kind: "repo"})
		}
		prefix := "  "
		kind := "muted"
		if e.ID == u.workspace {
			prefix = "* "
			kind = "active"
		}
		if u.sidebarFocused && e.ID == u.sidebarSelection {
			prefix = "> "
			kind = "active"
		}
		label := prefix + e.Label
		if e.State != "available" {
			label += " [" + e.State + "]"
		}
		rows = append(rows, row{text: label, id: e.ID, kind: kind})
	}
	selected := u.workspace
	if u.sidebarFocused {
		selected = u.sidebarSelection
	}
	index := slices.IndexFunc(rows, func(r row) bool { return r.id == selected })
	room := u.height - 2
	start := max(0, index-room+1)
	for i := start; i < len(rows) && i-start < room; i++ {
		r := rows[i]
		u.chrome(screen, 0, 1+i-start, width, r.text, r.kind)
	}
	if u.width >= 72 {
		for y := 0; y < u.height-1; y++ {
			u.chrome(screen, width, y, 1, "|", "muted")
		}
	}
}
func (u *workspaceUI) paintPicker(screen *uv.TerminalScreen) {
	p := u.menu
	if p == nil {
		return
	}
	visible := p.visible()
	height := min(len(visible)+3, max(1, u.height-2))
	width := min(u.width, 100)
	x, y := (u.width-width)/2, max(0, (u.height-height)/2)
	for row := 0; row < height; row++ {
		for col := 0; col < width; col++ {
			screen.SetCell(x+col, y+row, &uv.EmptyCell)
		}
	}
	u.chrome(screen, x, y, width, u.ownedText(p.title), "active")
	if height > 1 {
		u.chrome(screen, x, y+1, width, "> "+p.query, "active")
	}
	room := max(0, height-2)
	start := max(0, p.selected-room+1)
	if len(visible) == 0 && height > 2 {
		u.chrome(screen, x, y+2, width, "No matches; Backspace edits, Escape cancels", "muted")
	}
	for i := start; i < len(visible) && i-start < room; i++ {
		item := p.items[visible[i]]
		prefix := "  "
		kind := "muted"
		if i == p.selected {
			prefix = "> "
			kind = "active"
		}
		u.chrome(screen, x, y+2+i-start, width, prefix+item.label, kind)
	}
	if height > 1 {
		cursor := min(width-1, 2+ansi.StringWidth(p.query))
		_ = screen.SetCursorPosition(x+cursor, y+1)
		_ = screen.SetCursorStyle(uv.CursorBar, false)
		_ = screen.ShowCursor()
	}
}

func (u *workspaceUI) ownedText(text string) string {
	if u.theme == nil {
		u.style("muted")
	}
	if u.theme.ASCII {
		return strings.NewReplacer("·", "|", "↑", "up", "↓", "down", "…", "...", "›", ">").Replace(text)
	}
	return text
}
