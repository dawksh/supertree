package muxui

import (
	"fmt"
	"slices"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/dawksh/supertree/internal/buffer"
)

// A typed or pasted query must never filter Cancel out of a confirmation.
func confirmation(title string, summary []string, cancel func(), accept menuItem) *picker {
	return &picker{
		title: title, summary: summary, choicesOnly: true, cancel: cancel,
		items: []menuItem{{label: "Cancel", run: cancel}, accept},
	}
}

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
	if p.choicesOnly {
		hideCursor(screen)
	}
	// At genuinely tiny sizes, preserve the query and selected action rather
	// than spending the remaining cells on a border.
	if u.width < 28 || u.height < 8 {
		u.paintCompactPicker(screen, visible)
		return
	}
	width := min(68, u.width-4)
	notice := p.notice
	if notice == "" && p.selected < len(visible) {
		notice = u.pickerNotice(p.items[visible[p.selected]])
	}
	// Reserve the same detail line while moving through these results. A
	// disabled action or resume hint should never shift the list by a row.
	reserveNotice := notice != "" || slices.ContainsFunc(visible, func(i int) bool {
		return u.pickerNotice(p.items[i]) != ""
	})
	// Reserve the row for the selected action before adding context. Tab
	// exposes every line in the inspection view at any terminal size.
	summaryRows := u.height - 7
	baseRows := 4
	if !p.choicesOnly {
		baseRows++
		summaryRows--
	}
	summary := p.summary[:min(len(p.summary), max(0, summaryRows))]
	baseRows += len(summary)
	// Keep the picker high in the workspace and anchor its prompt to the
	// unfiltered list so typing does not move the input.
	x := (u.width - width) / 2
	y := min(max(1, u.height/8), (u.height-min(baseRows+max(1, len(p.items)), u.height-2))/2)
	rows := baseRows + max(1, len(visible))
	// A free-form prompt already has a blank row for validation.
	freeRow := len(visible) == 0 && p.free != nil
	if reserveNotice && !freeRow {
		rows++
	}
	height := min(rows, u.height-y-1)
	r := buffer.Rect{X: x, Y: y, Width: width, Height: height}
	fillChrome(screen, r, u.style("overlay"))
	u.paintBox(screen, r, "overlay-border")
	inner := buffer.Rect{X: x + 2, Y: y + 1, Width: width - 4}
	u.choiceRow(screen, inner, p.title, p.step, "picker-header")
	row := inner.Y + 1
	for _, line := range summary {
		u.chromeRow(screen, buffer.Rect{X: inner.X, Y: row, Width: inner.Width}, line, "", "raised")
		row++
	}
	if !p.choicesOnly {
		u.paintPickerQuery(screen, inner.X, row, inner.Width)
		row++
	}
	footer := y + height - 2
	showNotice := reserveNotice && (footer-row >= 2 || freeRow)
	room := footer - row
	if showNotice {
		room--
	}
	start := max(0, min(p.selected-room+1, len(visible)-room))
	for i := start; i < len(visible) && i-start < room; i++ {
		item := p.items[visible[i]]
		prefix, kind := pickerRowStyle(item, i == p.selected)
		u.choiceRow(screen, buffer.Rect{X: inner.X, Y: row + i - start, Width: inner.Width}, prefix+item.label, item.meta, kind)
	}
	if len(visible) == 0 && p.free == nil && !p.choicesOnly {
		u.chrome(screen, inner.X, row, inner.Width, pickerEmptyText(p), "raised")
	}
	if start > 0 {
		u.chrome(screen, x+width-2, row, 1, "↑", "overlay")
	}
	if start+room < len(visible) {
		u.chrome(screen, x+width-2, row+room-1, 1, "↓", "overlay")
	}
	hint := pickerHint(p, inner.Width, len(visible))
	if showNotice {
		u.chrome(screen, inner.X, footer-1, inner.Width, notice, "raised")
	} else if notice != "" {
		hint = notice
	}
	u.chrome(screen, inner.X, footer, inner.Width, hint, "raised")
}

func (u *workspaceUI) pickerNotice(item menuItem) string {
	switch {
	case item.disabled != "":
		return item.disabled
	case item.resumeHint != "":
		return item.resumeHint
	case item.resume != nil:
		return "Enter start fresh · Ctrl-R resume agent"
	case u.menu.preview && item.meta != "" && u.height >= 12:
		return item.detail
	}
	return ""
}

func pickerEmptyText(p *picker) string {
	if p.query == "" && p.empty != "" {
		return p.empty
	}
	return "No matches"
}

func pickerHint(p *picker, width, matches int) string {
	escape := "Esc cancel"
	if p.back != nil {
		escape = "Esc back"
	}
	if width < ansi.StringWidth("Enter · Esc") {
		return "Esc"
	}
	if matches == 0 {
		if p.free != nil {
			if hint := "Enter continue · " + escape; ansi.StringWidth(hint) <= width {
				return hint
			}
			return "Enter · Esc"
		}
		if hint := "Ctrl-U clear · " + escape; p.query != "" && ansi.StringWidth(hint) <= width {
			return hint
		}
		return escape
	}
	for _, hint := range []string{"↑/↓ select · Enter choose · Tab info · " + escape, "Enter · Tab info · " + escape, "Enter · Tab · Esc"} {
		if ansi.StringWidth(hint) <= width {
			return hint
		}
	}
	return "Enter · Esc"
}

func (u *workspaceUI) paintBox(screen uv.Screen, r buffer.Rect, kind string) {
	style := u.style(kind)
	line := strings.Repeat(u.ownedText("─"), max(0, r.Width-2))
	putStyledText(screen, r.X, r.Y, r.Width, u.ownedText("╭")+line+u.ownedText("╮"), style)
	putStyledText(screen, r.X, r.Y+r.Height-1, r.Width, u.ownedText("╰")+line+u.ownedText("╯"), style)
	stroke := uv.Cell{Content: u.ownedText("│"), Width: 1, Style: style}
	for y := r.Y + 1; y < r.Y+r.Height-1; y++ {
		screen.SetCell(r.X, y, &stroke)
		screen.SetCell(r.X+r.Width-1, y, &stroke)
	}
}
func (u *workspaceUI) paintCompactPicker(screen *uv.TerminalScreen, visible []int) {
	p := u.menu
	fillChrome(screen, buffer.Rect{Width: u.width, Height: u.height}, u.style("overlay"))
	y := 0
	if u.height >= 3 {
		u.choiceRow(screen, buffer.Rect{Width: u.width}, p.title, p.step, "picker-header")
		y++
	}
	if p.choicesOnly && len(p.summary) > 0 && u.height-y >= 2 {
		u.chromeRow(screen, buffer.Rect{Y: y, Width: u.width}, p.summary[0], "", "raised")
		y++
	}
	if !p.choicesOnly {
		u.paintPickerQuery(screen, 0, y, u.width)
		y++
	}
	if y < u.height && len(visible) > 0 {
		item := p.items[visible[min(p.selected, len(visible)-1)]]
		prefix, kind := pickerRowStyle(item, true)
		u.choiceRow(screen, buffer.Rect{Y: y, Width: u.width}, prefix+item.label, item.meta, kind)
		y++
		notice := p.notice
		if notice == "" {
			notice = u.pickerNotice(item)
		}
		if notice != "" && y < u.height {
			u.chrome(screen, 0, y, u.width, notice, "raised")
			y++
		}
	} else if y < u.height {
		text := p.notice
		if text == "" && p.free == nil && !p.choicesOnly {
			text = pickerEmptyText(p)
		}
		if text != "" {
			u.chrome(screen, 0, y, u.width, text, "raised")
			y++
		}
	}
	if y < u.height {
		u.chrome(screen, 0, u.height-1, u.width, pickerHint(p, u.width, len(visible)), "raised")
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
		width = min(68, width-4)
		height -= 2
		x = (u.width - width) / 2
	}
	r := buffer.Rect{X: x, Width: width, Height: height}
	if framed {
		r.X += 2
		r.Width -= 4
	}
	title := p.title
	parts := slices.Clone(p.summary)
	if ansi.StringWidth(u.ownedText(title)) > r.Width || height == 1 {
		parts = append([]string{title}, parts...)
		title = "Details"
	}
	if len(visible) > 0 {
		item := p.items[visible[min(p.selected, len(visible)-1)]]
		parts = append(parts, item.label)
		for _, text := range []string{item.meta, item.detail} {
			if text != "" {
				parts = append(parts, text)
			}
		}
		if item.disabled != "" {
			parts = append(parts, item.disabled)
		}
	} else if p.notice != "" {
		parts = append(parts, p.notice)
	}
	if len(parts) == 0 {
		parts = append(parts, "No details")
	}
	var lines []string
	for _, part := range parts {
		for _, line := range strings.Split(part, "\n") {
			lines = append(lines, wrapChrome(u.ownedText(line), r.Width)...)
		}
	}
	if framed {
		height = min(height, max(8, len(lines)+4))
		y = (u.height - height) / 2
		box := buffer.Rect{X: x, Y: y, Width: width, Height: height}
		fillChrome(screen, box, u.style("overlay"))
		u.paintBox(screen, box, "overlay-border")
		r.Y, r.Height = y+1, height-2
	} else {
		fillChrome(screen, r, u.style("overlay"))
	}
	room := max(1, r.Height-2)
	p.inspectScroll = min(max(0, len(lines)-room), p.inspectScroll)
	contentY := r.Y
	if r.Height >= 2 {
		u.chrome(screen, r.X, r.Y, r.Width, title, "overlay-title")
		contentY++
	}
	for i := p.inspectScroll; i < len(lines) && i-p.inspectScroll < room; i++ {
		u.chrome(screen, r.X, contentY+i-p.inspectScroll, r.Width, lines[i], "overlay")
	}
	if r.Height >= 3 {
		hint := "Tab / Esc back"
		scroll := ""
		if len(lines) > room {
			if r.Width >= 35 {
				hint += " · ↑/↓ scroll"
			}
			scroll = fmt.Sprintf("%d–%d / %d", p.inspectScroll+1, min(len(lines), p.inspectScroll+room), len(lines))
		}
		u.chromeRow(screen, buffer.Rect{X: r.X, Y: r.Y + r.Height - 1, Width: r.Width}, hint, scroll, "raised")
	}
	hideCursor(screen)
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
		query = textTail(query, length-budget)
		prompt = "‹ "
	}
	if length == 0 {
		placeholder := "type to filter…"
		if u.menu.free != nil {
			placeholder = "type an answer…"
		}
		u.chrome(screen, x, y, width, prompt+placeholder, "picker-placeholder")
	} else {
		u.chrome(screen, x, y, width, prompt+query, "text")
	}
	showCursor(screen, x+max(0, min(width-1, 2+ansi.StringWidth(query))), y, uv.CursorBar, false)
}
