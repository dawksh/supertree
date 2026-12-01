package muxui

import (
	"fmt"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/dawksh/supertree/internal/buffer"
)

func (u *workspaceUI) paintPicker(screen *uv.TerminalScreen) {
	p := u.menu
	if p == nil || u.width < 1 || u.height < 1 {
		return
	}
	visible := p.visible()
	if p.inspect {
		u.paintPickerDetails(screen, visible)
		return
	}
	// At genuinely tiny sizes, preserve the query and selected action rather
	// than spending the remaining cells on a border.
	if u.width < 28 || u.height < 8 {
		u.paintCompactPicker(screen, visible)
		return
	}
	width := min(90, u.width-4)
	height := min(max(1, len(visible))+8, u.height-2)
	x, y := (u.width-width)/2, max(0, (u.height-height)/2)
	r := buffer.Rect{X: x, Y: y, Width: width, Height: height}
	fillChrome(screen, r, u.style("overlay"))
	u.paintBox(screen, r)
	inner := buffer.Rect{X: x + 2, Y: y + 1, Width: width - 4}
	meta := fmt.Sprintf("%d choices", len(visible))
	if p.free != nil {
		meta = "type an answer"
	}
	u.chromeRow(screen, inner, p.title, meta, "overlay")
	u.paintPickerQuery(screen, inner.X, y+2, inner.Width)
	u.chrome(screen, x+1, y+3, width-2, strings.Repeat("─", width-2), "overlay-border")
	room := max(1, height-7)
	start := max(0, p.selected-room+1)
	for i := start; i < len(visible) && i-start < room; i++ {
		item := p.items[visible[i]]
		prefix, kind := pickerRowStyle(item, i == p.selected)
		u.chromeRow(screen, buffer.Rect{X: x + 1, Y: y + 4 + i - start, Width: width - 2}, prefix+item.label, item.meta+" ", kind)
	}
	detail := "Type to filter · ↑/↓ select · Enter opens · Esc cancels"
	if len(visible) == 0 {
		detail = "No matches · Backspace edits · Esc cancels"
		if p.free != nil {
			detail = "Enter uses your answer · Esc goes back"
		}
	}
	if len(visible) > 0 && p.selected < len(visible) {
		item := p.items[visible[p.selected]]
		if item.disabled != "" {
			detail = item.disabled
		} else if item.detail != "" {
			detail = item.detail
		} else if ansi.StringWidth(u.ownedText(item.label)) > width-4 {
			detail = item.label
		}
	}
	if start > 0 {
		u.chrome(screen, x+width-3, y+4, 1, "↑", "overlay")
	}
	if start+room < len(visible) {
		u.chrome(screen, x+width-3, y+3+room, 1, "↓", "overlay")
	}
	u.chrome(screen, inner.X, y+height-3, inner.Width, detail, "raised")
	hint := "↑/↓ move  Enter choose  Tab details  Esc back  C-g cancel"
	if p.free != nil {
		hint = "Enter continue · Tab details · Esc back · C-g cancel"
	}
	if inner.Width < 45 {
		hint = "Tab details · Esc back"
	}
	u.chrome(screen, inner.X, y+height-2, inner.Width, hint, "raised")

}
func (u *workspaceUI) paintBox(screen uv.Screen, r buffer.Rect) {
	u.chrome(screen, r.X, r.Y, r.Width, "╭"+strings.Repeat("─", max(0, r.Width-2))+"╮", "overlay-border")
	u.chrome(screen, r.X, r.Y+r.Height-1, r.Width, "╰"+strings.Repeat("─", max(0, r.Width-2))+"╯", "overlay-border")
	for y := r.Y + 1; y < r.Y+r.Height-1; y++ {
		u.chrome(screen, r.X, y, 1, "│", "overlay-border")
		u.chrome(screen, r.X+r.Width-1, y, 1, "│", "overlay-border")
	}
}
func (u *workspaceUI) paintCompactPicker(screen *uv.TerminalScreen, visible []int) {
	p := u.menu
	y := 0
	fillChrome(screen, buffer.Rect{Width: u.width, Height: u.height}, u.style("overlay"))
	if u.height >= 3 {
		u.chrome(screen, 0, y, u.width, p.title, "overlay")
		y++
	}
	u.paintPickerQuery(screen, 0, y, u.width)
	if y+1 < u.height && len(visible) > 0 {
		item := p.items[visible[min(p.selected, len(visible)-1)]]
		prefix, kind := pickerRowStyle(item, true)
		u.chrome(screen, 0, y+1, u.width, prefix+item.label, kind)
	}
	if u.height >= 4 {
		u.chrome(screen, 0, u.height-1, u.width, "Tab info · Esc back", "raised")
	}

}
func wrapChrome(text string, width int) []string {
	if width < 1 {
		return nil
	}
	lines := []string{}
	for _, paragraph := range strings.Split(text, "\n") {
		row := ""
		used := 0
		for len(paragraph) > 0 {
			cluster, w := ansi.FirstGraphemeCluster(paragraph, ansi.GraphemeWidth)
			if len(cluster) == 0 {
				break
			}
			paragraph = paragraph[len(cluster):]
			if w > width {
				cluster = "?"
				w = 1
			}
			if used+w > width {
				lines = append(lines, row)
				row = ""
				used = 0
			}
			row += cluster
			used += w
		}
		lines = append(lines, row)
	}
	return lines
}
func (u *workspaceUI) paintPickerDetails(screen *uv.TerminalScreen, visible []int) {
	p := u.menu
	width, height := u.width, u.height
	x, y := 0, 0
	framed := width >= 28 && height >= 8
	if framed {
		width = min(90, width-4)
		height -= 2
		x = (u.width - width) / 2
		y = 1
	}
	r := buffer.Rect{X: x, Y: y, Width: width, Height: height}
	fillChrome(screen, r, u.style("overlay"))
	if framed {
		u.paintBox(screen, r)
		r.X += 2
		r.Y++
		r.Width -= 4
		r.Height -= 2
	}
	parts := []string{u.ownedText(p.title)}
	if len(visible) > 0 {
		item := p.items[visible[min(p.selected, len(visible)-1)]]
		parts = append(parts, u.ownedText(item.label), u.ownedText(item.meta), u.ownedText(item.detail))
		if item.disabled != "" {
			parts = append(parts, u.ownedText(item.disabled))
		}
	}
	lines := wrapChrome(strings.Join(parts, "\n\n"), max(1, r.Width))
	room := max(1, r.Height-2)
	p.inspectScroll = min(max(0, len(lines)-room), p.inspectScroll)
	for i := p.inspectScroll; i < len(lines) && i-p.inspectScroll < room; i++ {
		u.chrome(screen, r.X, r.Y+i-p.inspectScroll, r.Width, lines[i], "overlay")
	}
	if r.Height > 1 {
		u.chrome(screen, r.X, r.Y+r.Height-1, r.Width, "Tab / Esc back · ↑/↓ scroll · C-g cancel", "raised")
	}
	if r.Height > 2 {
		u.chromeRow(screen, buffer.Rect{X: r.X, Y: r.Y + r.Height - 2, Width: r.Width}, "Details", fmt.Sprintf("%d–%d / %d", p.inspectScroll+1, min(len(lines), p.inspectScroll+room), len(lines)), "raised")
	}
	_ = screen.HideCursor()
}

func pickerRowStyle(item menuItem, selected bool) (string, string) {
	danger := item.danger || item.action == "pane.stop" || item.action == "pane.force-stop" || item.action == "buffer.remove"
	kind := "overlay"
	if danger {
		kind = "error"
	}
	if item.disabled != "" {
		kind = "disabled"
	}
	if selected {
		kind = "selection"
		if danger && item.disabled == "" {
			kind = "danger-selected"
		}
		return "▸ ", kind
	}
	return "  ", kind
}
func (u *workspaceUI) paintPickerQuery(screen *uv.TerminalScreen, x, y, width int) {
	query := u.ownedText(u.menu.query)
	length := ansi.StringWidth(query)
	prompt := "› "
	budget := max(0, width-3)
	if length > budget {
		query = ansi.Cut(query, length-budget, length)
		prompt = "‹ "
	}
	if query == "" {
		placeholder := "type to filter…"
		if u.menu.free != nil {
			placeholder = "type an answer…"
		}
		u.chrome(screen, x, y, width, prompt+placeholder, "raised")
	} else {
		u.chrome(screen, x, y, width, prompt+query, "overlay")
	}
	_ = screen.SetCursorPosition(x+max(0, min(width-1, 2+ansi.StringWidth(query))), y)
	_ = screen.SetCursorStyle(uv.CursorBar, false)
	_ = screen.ShowCursor()
}
