package muxui

import (
	"slices"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/buffer"
)

type paneMotionKind uint8

const (
	paneMotionMove paneMotionKind = iota + 1
	paneMotionJoin
	paneMotionReturn
)

type paneEdge uint8

const (
	edgeLeft paneEdge = iota
	edgeRight
	edgeTop
	edgeBottom
)

const paneMotionFrame = 30 * time.Millisecond
const paneMotionFrames = 4

type paneMotion struct {
	kind    paneMotionKind
	target  buffer.Placement
	edge    paneEdge
	shift   int
	started time.Time
	step    int
}

func motionForMutation(method, operation string) paneMotionKind {
	switch method {
	case "pane.edit":
		if operation == "move" {
			return paneMotionMove
		}
	case "pane.split", "tab.merge", "terminal.borrow":
		return paneMotionJoin
	case "terminal.return":
		return paneMotionReturn
	}
	return 0
}

func placementByID(geometry buffer.Geometry, id string) buffer.Placement {
	for _, place := range geometry.Panes {
		if place.PaneID == id {
			return place
		}
	}
	return buffer.Placement{}
}

func nearestEdge(rect, from buffer.Rect) paneEdge {
	x := 2*(from.X-rect.X) + from.Width - rect.Width
	y := 2*(from.Y-rect.Y) + from.Height - rect.Height
	if max(x, -x)*rect.Height >= max(y, -y)*rect.Width {
		if x > 0 {
			return edgeRight
		}
		return edgeLeft
	}
	if y > 0 {
		return edgeBottom
	}
	return edgeTop
}

// A cue refers only to an edge of a committed placement. PTY geometry, input
// routing and child cells all use the final placement from the first frame.
func (u *workspaceUI) beginPaneMotion(kind paneMotionKind, before buffer.Geometry, oldFocus string) {
	if kind == 0 || u.config.Theme.Motion != "subtle" || u.readOnly || u.outerBlurred || u.menu != nil || u.copy != nil || u.geometry.Narrow || u.zoom || before.Narrow {
		return
	}
	u.style("surface")
	if u.theme.Plain || slices.Equal(before.Panes, u.geometry.Panes) {
		return
	}
	place := placementByID(u.geometry, u.focus)
	if place.PaneID == "" || place.Placeholder || !framedPane(place.Rect) {
		return
	}
	previous := placementByID(before, oldFocus)
	motion := paneMotion{kind: kind, target: place, edge: edgeLeft}
	if previous.PaneID != "" {
		motion.edge = nearestEdge(place.Rect, previous.Rect)
	}
	if kind == paneMotionMove {
		if previous.PaneID != place.PaneID || previous.Rect.X == place.Rect.X && previous.Rect.Y == place.Rect.Y {
			return
		}
		if previous.Rect.X < place.Rect.X {
			motion.shift = -2
		} else if previous.Rect.X > place.Rect.X {
			motion.shift = 2
		}
	}
	u.motion = motion
}

func (m *paneMotion) advance(now time.Time, ready bool) {
	if m.kind == 0 {
		return
	}
	if m.started.IsZero() {
		if ready {
			m.started = now
		}
		return
	}
	m.step = int(now.Sub(m.started) / paneMotionFrame)
	if m.step >= paneMotionFrames {
		*m = paneMotion{}
	}
}

func (m paneMotion) untilNextFrame(now time.Time) time.Duration {
	return max(0, m.started.Add(time.Duration(m.step+1)*paneMotionFrame).Sub(now))
}

func (m paneMotion) headingOffset(place buffer.Placement) int {
	if m.started.IsZero() || m.target != place {
		return 0
	}
	return m.shift * max(0, 3-m.step) / 3
}

// Sweep a short accent up the destination seam without repainting any child
// content. The fixed outline remains recognizable under every palette.
func (u *workspaceUI) paintPaneMotion(screen uv.Screen, place buffer.Placement) {
	m := u.motion
	if m.started.IsZero() || m.target != place {
		return
	}
	r := place.Rect
	vertical := m.edge == edgeLeft || m.edge == edgeRight
	span := r.Width
	if vertical {
		span = r.Height
	}
	span -= 2 // Leave the corners intact.
	if span <= 0 {
		return
	}

	length := max(2, span/4)
	// Ease out across the destination edge in four bounded updates.
	progress := [paneMotionFrames]int{0, 5, 8, 9}
	begin := max(0, span-length) * progress[m.step] / 9
	accent := u.style("active").Fg
	glyph := u.ownedText("─")
	if vertical {
		glyph = u.ownedText("│")
	}
	for i := begin; i < min(span, begin+length); i++ {
		x, y := r.X+i+1, r.Y
		if vertical {
			x, y = r.X, r.Y+i+1
		}
		switch m.edge {
		case edgeRight:
			x = r.X + r.Width - 1
		case edgeBottom:
			y = r.Y + r.Height - 1
		}
		c := screen.CellAt(x, y)
		if c == nil || c.Content != glyph {
			continue
		}
		stroke := *c
		stroke.Style.Fg = accent
		stroke.Style.Attrs |= uv.AttrBold
		screen.SetCell(x, y, &stroke)
	}
}
