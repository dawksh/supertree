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
	snapshot            *terminal.Snapshot
	rect                buffer.Rect
	cursorX, cursorY    int
	skipTop, skipBottom int
	err                 error
	ready, reuse        bool
}

// A key echo usually changes a single row. Retain matching rows above and
// below it, but never split a wrapped URL or file reference across paints.
// A trailing space in both frames is a safe boundary for the link scanner.
func unchangedRows(before, after *terminal.Screen, width, height int) (top, bottom int) {
	if width < 1 || before.Columns != width || after.Columns != width || !slices.Equal(before.Links, after.Links) {
		return 0, 0
	}
	same := func(y int) bool {
		start, end := y*width, (y+1)*width
		return slices.Equal(before.Cells[start:end], after.Cells[start:end])
	}
	for top < height && same(top) {
		top++
	}
	if top == height {
		return top, 0
	}
	for bottom < height-top-1 && same(height-bottom-1) {
		bottom++
	}
	endsInSpace := func(frame *terminal.Screen, row int) bool {
		i := (row+1)*width - 1
		return frame.Cells[i].Text == " " && (width == 1 || frame.Cells[i-1].Width != 2)
	}
	for top > 0 && !endsInSpace(before, top-1) {
		top--
	}
	for bottom > 0 && (!endsInSpace(before, height-bottom-1) || !endsInSpace(after, height-bottom-1)) {
		bottom--
	}
	return top, bottom
}

func (u *workspaceUI) prepareCanvas(screen *uv.TerminalScreen) {
	// Overlays can write inside the child grid. Repaint on both edges of
	// their lifetime, even if no output arrived while the pane was covered.
	// Pane motion only accents the frame, divider or heading outside the grid.
	clean := u.menu == nil && u.outer.drag == nil && u.draft == nil &&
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
		if clean && u.paintedScreen == screen && prev.snapshot != nil && prev.rect == rect {
			if prev.snapshot == frame {
				f.reuse = prev.cursorX == f.cursorX && prev.cursorY == f.cursorY
			} else {
				f.skipTop, f.skipBottom = unchangedRows(&prev.snapshot.Screen, &frame.Screen, rect.Width, rect.Height)
				f.reuse = f.skipTop == rect.Height
			}
		}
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
