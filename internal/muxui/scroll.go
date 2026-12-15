package muxui

import (
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/buffer"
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
	// History is text-only. Preserve the styles of visible rows when the
	// captured screen and the host's history describe the same frame.
	plain := height
	if v.history.Sequence == v.frame.Sequence {
		plain = min(height, v.offset)
		paintCells(screen, v.frame, x, y+plain, width, height-plain)
	}
	// Empty columns should use the same terminal defaults as the live grid.
	fillChrome(screen, buffer.Rect{X: x, Y: y, Width: width, Height: plain}, uv.Style{})
	for row, line := range v.history.Lines[start : start+plain] {
		putText(screen, x, y+row, width, line)
	}
	return true
}
