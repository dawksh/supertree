package muxui

import (
	"slices"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/terminal"
)

// The attachment publishes a new immutable snapshot for every update. Retain
// only the last visible frame per pane, never a second grid of rendered cells.
type paneFrame struct {
	snapshot         *terminal.Snapshot
	rect             buffer.Rect
	cursorX, cursorY int
	err              error
	ready, reuse     bool
}

func (u *workspaceUI) prepareCanvas(screen *uv.TerminalScreen) {
	// Overlays can write inside the child grid. Repaint on both edges of
	// their lifetime, even if no output arrived while the pane was covered.
	clean := u.menu == nil && u.outer.drag == nil && u.draft == nil && u.motion.kind == 0 &&
		!(u.sidebarFocused && u.workspaceLeft() == 0)
	if len(u.painted) != len(u.geometry.Panes) {
		u.painted = make([]paneFrame, len(u.geometry.Panes))
	}
	u.grids = u.grids[:0]
	for i, place := range u.geometry.Panes {
		prev := u.painted[i]
		u.painted[i] = paneFrame{}
		p := u.panes[place.PaneID]
		if p == nil || place.Placeholder {
			continue
		}
		frame, want, err, ready := p.readFor(place)
		f := &u.painted[i]
		f.snapshot, f.err = frame, err
		f.ready = err == nil && ready && frame != nil && frame.Screen.Geometry >= want
		if !f.ready || p.scroll != nil {
			continue
		}
		rect := paneContentRect(place.Rect)
		rect.Width = min(rect.Width, frame.Screen.Columns)
		rect.Height = min(rect.Height, frame.Screen.Height)
		// Both retained and freshly painted grids cover the entire rectangle.
		// Clear padding separately so an exited or smaller grid cannot bleed.
		u.grids = append(u.grids, rect)
		f.rect = rect
		f.cursorX, f.cursorY = frame.Screen.CursorX, frame.Screen.CursorY
		f.reuse = clean && u.paintedScreen == screen && prev.snapshot == frame && prev.rect == rect &&
			prev.cursorX == f.cursorX && prev.cursorY == f.cursorY
	}
	u.paintedScreen = nil
	if clean {
		u.paintedScreen = screen
	}
	// Pane interiors are disjoint but splits need not be in column order.
	slices.SortFunc(u.grids, func(a, b buffer.Rect) int { return a.X - b.X })
	blank := uv.EmptyCell
	blank.Style = u.style("canvas")
	// Header, inline sidebar and footer each fill their own surface.
	left, bottom := u.workspaceLeft(), u.workspaceBottom()
	for y := u.headerRows(); y < u.height-1; y++ {
		x := left
		if y >= bottom {
			x = 0
		}
		for _, r := range u.grids {
			if y < r.Y || y >= r.Y+r.Height {
				continue
			}
			for ; x < r.X; x++ {
				screen.SetCell(x, y, &blank)
			}
			x = r.X + r.Width
		}
		for ; x < u.width; x++ {
			screen.SetCell(x, y, &blank)
		}
	}
}
