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
	if place.PaneID == "" || place.Placeholder || !insetPane(place.Rect) {
		return
	}
	previous := placementByID(before, oldFocus)
	motion := paneMotion{kind: kind, target: place, edge: edgeLeft}
	if previous.PaneID != "" {
		motion.edge = nearestEdge(place.Rect, previous.Rect)
	}
	if kind == paneMotionMove && (previous.PaneID != place.PaneID || previous.Rect.X == place.Rect.X && previous.Rect.Y == place.Rect.Y) {
		return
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

// A settled target can acknowledge the gesture even while another pane waits
// for its first screen. A failed or stopped target has no motion cue.
func (u *workspaceUI) motionFrameReady() bool {
	if u.motion.kind == 0 {
		return false
	}
	p := u.panes[u.motion.target.PaneID]
	if p == nil {
		return false
	}
	frame, geometry, err, ready := p.readFor(u.motion.target)
	if err != nil || frame != nil && frame.Info.State == "exited" {
		u.motion = paneMotion{}
		return false
	}
	return ready && frame != nil && frame.Screen.Geometry >= geometry
}

func (u *workspaceUI) motionSeam(rect buffer.Rect, preferred paneEdge) (paneEdge, bool) {
	area := u.contentArea()
	available := [4]bool{rect.X > area.X, rect.X+rect.Width < area.X+area.Width,
		rect.Y > area.Y, rect.Y+rect.Height < area.Y+area.Height}
	if available[preferred] {
		return preferred, true
	}
	for edge, exists := range available {
		if exists {
			return paneEdge(edge), true
		}
	}
	return preferred, false
}

// Pulse the frame edge or shared divider in place. A solo return uses the
// reserved heading row.
func (u *workspaceUI) paintPaneMotion(screen uv.Screen, place buffer.Placement, framed bool) {
	m := u.motion
	if m.started.IsZero() || m.target != place {
		return
	}
	r := place.Rect
	edge, shared := u.motionSeam(r, m.edge)
	vertical := shared && (edge == edgeLeft || edge == edgeRight)
	span, glyph := r.Width, u.ownedText("─")
	if vertical {
		span, glyph = r.Height, u.ownedText("│")
	}
	accent := chromeColor(u.theme.Workspace.Focus)
	if framed {
		accent = u.style("pane-title-active").Fg
	}
	if accent == nil {
		accent = u.style("active").Fg
	}
	if !shared {
		span = min(span, 16)
	}
	spread := [paneMotionFrames]int{3, 4, 2, 1}
	length := min(span, max(2, span*spread[m.step]/5))
	begin := (span - length) / 2
	inset := 0
	if framed {
		inset = 1
	}
	for i := begin; i < begin+length; i++ {
		x, y := r.X+i, r.Y
		if vertical {
			x, y = r.X-1+inset, r.Y+i
		}
		if shared {
			switch edge {
			case edgeRight:
				x = r.X + r.Width - inset
			case edgeTop:
				y = r.Y - 1 + inset
			case edgeBottom:
				y = r.Y + r.Height - inset
			}
		}
		c := screen.CellAt(x, y)
		if c == nil || (shared || framed) && c.Content != glyph {
			continue
		}
		stroke := *c
		stroke.Style.Fg = accent
		if !framed {
			stroke.Style.Attrs &^= uv.AttrFaint
			stroke.Style.Attrs |= uv.AttrBold
			if !shared {
				stroke.Style.Underline = uv.UnderlineSingle
			}
		}
		screen.SetCell(x, y, &stroke)
	}
}
