package muxui

import (
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/terminal"
)

func TestPaneMotionKeepsFinalContentAndSettles(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	u, screen := visualFixture(t, 141, 32, "dark")
	final := placementByID(u.geometry, u.focus)
	other := u.geometry.Panes[0]
	old := final
	old.Rect = other.Rect
	before := buffer.Geometry{Panes: []buffer.Placement{old}}

	u.beginPaneMotion(paneMotionMove, before, old.PaneID)
	if u.motion.kind != 0 {
		t.Fatal("motion should be opt-in")
	}
	u.config.Theme.Motion = "subtle"
	u.beginPaneMotion(paneMotionMove, before, old.PaneID)
	if u.motion.target != final || u.motion.edge != edgeLeft {
		t.Fatalf("move cue did not use the final placement and direction: %+v", u.motion)
	}

	start := time.Now()
	u.motion.advance(start, false)
	if !u.motion.started.IsZero() {
		t.Fatal("animation started before the final child frame was ready")
	}
	u.motion.advance(start, true)
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	rect := final.Rect
	edgeX, centerY := rect.X, rect.Y+rect.Height/2
	startCell := screen.CellAt(edgeX, centerY)
	accent := chromeColor(u.theme.Workspace.Accent)
	if startCell.Content != "│" || !sameColor(startCell.Style.Fg, accent) || screen.CellAt(edgeX-1, centerY).Content == "│" {
		t.Fatal("motion must highlight the outline without drawing another line")
	}
	child := paneContentRect(rect)
	text, style := screen.CellAt(child.X, child.Y+1).Content, screen.CellAt(child.X, child.Y+1).Style

	u.motion.advance(start.Add(3*paneMotionFrame), true)
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if !sameColor(screen.CellAt(edgeX, centerY).Style.Fg, accent) ||
		sameColor(screen.CellAt(edgeX, rect.Y+rect.Height/4).Style.Fg, accent) {
		t.Fatal("outline accent did not settle toward the same center")
	}
	cell := screen.CellAt(child.X, child.Y+1)
	if cell.Content != text || cell.Style != style {
		t.Fatal("motion changed the child frame")
	}
	for _, frame := range u.painted {
		if !frame.reuse {
			t.Fatal("outline motion repainted an unchanged child grid")
		}
	}
	u.motion.advance(start.Add(paneMotionFrames*paneMotionFrame), true)
	if u.motion != (paneMotion{}) {
		t.Fatal("motion did not become idle after four updates")
	}
}

func TestMotionWaitsForItsTargetAndKeepsSoloCueInsideHeading(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	u, screen := visualFixture(t, 120, 32, "dark")
	place := placementByID(u.geometry, u.focus)
	p := u.panes[place.PaneID]
	before := u.geometry
	place.Rect = u.contentArea()
	u.geometry.Panes = []buffer.Placement{place}
	u.config.Theme.Motion = "subtle"
	u.beginPaneMotion(paneMotionReturn, before, u.focus)
	if u.motionFrameReady() {
		t.Fatal("motion accepted an old pane rectangle")
	}
	p.placement = place
	if !u.motionFrameReady() {
		t.Fatal("ready target should be sufficient for motion")
	}
	u.motion.advance(time.Now(), true)
	u.paintPaneMotion(screen, place, false)
	if screen.CellAt(place.Rect.X+8, place.Rect.Y).Style.Underline == 0 ||
		screen.CellAt(place.Rect.X+place.Rect.Width-1, place.Rect.Y+2).Content == "│" {
		t.Fatal("solo return must use the heading and leave outer edges clear")
	}
	p.snapshot.Info.State = "exited"
	if u.motionFrameReady() || u.motion.kind != 0 {
		t.Fatal("stopped target should cancel its cue")
	}
}

func TestPositionOnlyMoveSendsNoPTYResize(t *testing.T) {
	u, _ := visualFixture(t, 141, 32, "dark")
	u.view = &terminal.View{}
	u.data.Host.Epoch = "fixture"
	for i := range u.data.Host.Terminals {
		u.data.Host.Terminals[i].HostEpoch = "fixture"
	}
	for _, place := range u.geometry.Panes {
		binding := terminal.Binding{TerminalID: place.TerminalID, Location: buffer.Location{WorkspaceID: u.workspace, TabID: u.tab, PaneID: place.PaneID}}
		u.data.Bindings = append(u.data.Bindings, binding)
		p := u.panes[place.PaneID]
		p.binding = binding
		p.target = terminal.Target{TerminalID: place.TerminalID, Generation: 1}
		p.queue = make(chan paneInput, 2)
	}
	tab := u.currentTab()
	split := &tab.Nodes[2]
	split.Children = []string{"right", "left"}
	u.draft = &tab
	u.reconcile()
	for _, place := range u.geometry.Panes {
		p := u.panes[place.PaneID]
		if p.placement != place || len(p.queue) != 0 {
			t.Fatalf("move did not update placement without resizing: %+v", place)
		}
	}
	blocked := u.panes["left"]
	oldPlacement := blocked.placement
	for range cap(blocked.queue) {
		blocked.queue <- paneInput{text: "queued input"}
	}
	split.Ratio = 61
	u.reconcile()
	if blocked.placement != oldPlacement || !blocked.resizeRetry.Load() || blocked.desiredResize != 0 {
		t.Fatal("full queue advanced the placement or failed to request a resize retry")
	}
	if _, _, _, ready := blocked.readFor(placementByID(u.geometry, "left")); ready {
		t.Fatal("full queue left the old frame marked ready for new geometry")
	}
	for range cap(blocked.queue) {
		<-blocked.queue
	}
	u.reconcile()
	for _, place := range u.geometry.Panes {
		p := u.panes[place.PaneID]
		if len(p.queue) != 1 {
			t.Fatalf("expected one resize for final dimensions, got %d", len(p.queue))
		}
		cmd, want := <-p.queue, paneContentRect(place.Rect)
		if cmd.width != want.Width || cmd.height != want.Height || cmd.resizeID != 1 {
			t.Fatalf("resize used intermediate geometry: %+v, want %+v", cmd, want)
		}
	}
}
