package muxui

import (
	"strings"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/dawksh/supertree/internal/terminal"
)

// A wheel gesture freezes only the hovered pane. Keep receiving live frames
// behind it so returning to the bottom never needs a second host request.
type paneScroll struct {
	frame   terminal.Screen
	history *terminal.History
	offset  int // rows above the live screen, including ticks during the read
}

func (p *livePane) resumeLive() bool {
	changed := p.scroll != nil
	p.scroll = nil
	return changed
}

// scrollPane reports whether the workspace needs repainting.
func (u *workspaceUI) scrollPane(wheel uv.MouseWheelEvent) bool {
	rows := 0
	switch wheel.Button {
	case uv.MouseWheelUp:
		rows = -3
	case uv.MouseWheelDown:
		rows = 3
	}
	if u.copy != nil {
		u.scrollCopy(rows)
		return true
	}
	if u.readOnly || u.pending || u.menu != nil || u.draft != nil || u.sidebarFocused || u.prefixPending || u.workflowRun != nil {
		return false
	}
	for _, place := range u.geometry.Panes {
		pane := u.panes[place.PaneID]
		if pane == nil || place.Placeholder {
			continue
		}
		area := paneContentRect(place.Rect)
		local := wheel
		local.X, local.Y = wheel.X-area.X, wheel.Y-area.Y
		if local.X < 0 || local.Y < 0 || local.X >= area.Width || local.Y >= area.Height {
			continue
		}
		if u.data.Host.Version != 0 && terminal.RequireCapabilities(u.data.Host, "wheel-events-v1") != nil {
			u.message = "Scroll needs a newer terminal host · " + u.keyHint("pane.copy") + " history"
			return true
		}
		frame, geometry, err, ready := pane.readFor(place)
		if err != nil || !ready || frame == nil || frame.Info.State != "running" || frame.Screen.Geometry < geometry ||
			local.X >= frame.Screen.Columns || local.Y >= frame.Screen.Height {
			return false
		}
		if terminal.RequireCapabilities(u.data.Host, "screen-mouse-tracking-v1") == nil && !frame.Screen.MouseTracking {
			if frame.Screen.AltScreen || rows == 0 {
				return false
			}
			if pane.scroll == nil {
				if rows > 0 {
					return false
				}
				v := &paneScroll{frame: frame.Screen}
				if !u.requestHistory(pane, frame, &copyReply{scroll: v, paneID: place.PaneID}) {
					return false
				}
				pane.scroll = v
			}
			pane.scroll.offset -= rows
			pane.clampScroll()
			return true
		}
		// Mouse-aware applications and older hosts own the wheel stream.
		select {
		case pane.queue <- paneInput{wheel: &local}:
		default:
		}
		return pane.resumeLive()
	}
	return false
}

func (p *livePane) clampScroll() {
	v := p.scroll
	if v.history != nil {
		v.offset = min(v.offset, len(v.history.Lines)-v.frame.Height)
	}
	if v.offset <= 0 {
		p.scroll = nil
	}
}

func (u *workspaceUI) finishScroll(r *copyReply) {
	p := u.panes[r.paneID]
	// A key, a reversed gesture or a replacement pane can retire a pending read.
	if p == nil || p.scroll != r.scroll {
		return
	}
	if r.err != nil {
		p.scroll = nil
		u.message = r.err.Error()
		return
	}
	if r.history.AltScreen || r.history.Columns != p.scroll.frame.Columns {
		p.scroll = nil
		return
	}
	p.scroll.history = r.history
	p.clampScroll()
}

func (p *livePane) paintScroll(screen uv.Screen, live terminal.Screen, x, y, width, height int) bool {
	v := p.scroll
	if v == nil {
		return false
	}
	if live.AltScreen || live.MouseTracking || live.Geometry != v.frame.Geometry ||
		live.Height != v.frame.Height || live.Columns != v.frame.Columns {
		p.scroll = nil
		return false
	}
	if v.history == nil {
		return false
	}
	start := len(v.history.Lines) - v.frame.Height - v.offset
	// Older hosts only send text. Reuse the live cells wherever they
	// overlap a history snapshot of the same frame.
	rows := height
	if v.history.Sequence == v.frame.Sequence {
		rows = min(height, v.offset)
		paintCells(screen, v.frame, x, y+rows, width, height-rows)
	}
	line := make(uv.Line, width)
	for row := range rows {
		historyRow(line, v.history, start+row, 0)
		paintHistoryRow(screen, x, y+row, line)
	}
	return true
}

// Reconstruct a clipped row from plain text and display-column spans.
// Keep styled padding out of the searchable and copied text.
func historyRow(line uv.Line, h *terminal.History, row, left int) {
	for i := range line {
		line[i] = uv.EmptyCell
	}
	text := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, h.Lines[row])
	for x := -left; len(text) > 0 && x < len(line); {
		g, w := ansi.FirstGraphemeCluster(text, ansi.GraphemeWidth)
		if len(g) == 0 {
			break
		}
		text = text[len(g):]
		if w < 1 {
			continue
		}
		if w > 2 || len(g) > 256 {
			g, w = "?", 1
		}
		if x >= 0 && x+w <= len(line) {
			line[x] = uv.Cell{Content: g, Width: w}
			if w == 2 {
				line[x+1] = uv.Cell{}
			}
		}
		x += w
	}
	if row >= len(h.Styles) {
		return
	}
	for _, span := range h.Styles[row] {
		if span.Start < 0 || span.End > terminal.MaxColumns {
			continue
		}
		style := span.Style.Style()
		for x := max(0, span.Start-left); x < min(len(line), span.End-left); x++ {
			if line[x].Width > 0 {
				line[x].Style = style
			}
		}
	}
}

func paintHistoryRow(screen uv.Screen, x, y int, line uv.Line) {
	for i := range line {
		if line[i].Width > 0 {
			screen.SetCell(x+i, y, &line[i])
		}
	}
}
