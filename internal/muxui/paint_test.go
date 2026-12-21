package muxui

import (
	"slices"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/uitheme"
)

func TestPaneCompositionRetainsOnlyUncoveredCurrentFrames(t *testing.T) {
	u, screen := visualFixture(t, 120, 36, "dark")
	paint := func() {
		t.Helper()
		if err := u.paint(); err != nil {
			t.Fatal(err)
		}
	}
	paint()
	place := u.geometry.Panes[0]
	rect := paneContentRect(place.Rect)
	p := u.panes[place.PaneID]
	snap := *p.snapshot
	snap.Screen.Cells = slices.Clone(snap.Screen.Cells)
	snap.Screen.Cells[0] = terminal.Cell{Width: 1, Text: "Q"}
	p.snapshot = &snap
	paint()
	if u.painted[0].reuse || !u.painted[1].reuse || screen.CellAt(rect.X, rect.Y).Content != "Q" {
		t.Fatal("updated one pane without retaining its neighbor")
	}
	u.menu = &picker{title: "Menu", items: []menuItem{{label: "Close"}}}
	paint()
	u.menu = nil
	paint()
	if u.painted[0].reuse || u.painted[1].reuse {
		t.Fatal("reused cells under a dismissed overlay")
	}
	paint()
	if !u.painted[0].reuse || !u.painted[1].reuse {
		t.Fatal("stable panes did not resume reuse")
	}
	p.desiredResize++
	paint()
	if u.painted[0].reuse || screen.CellAt(rect.X, rect.Y).Content == "Q" {
		t.Fatal("kept stale cells through an unacknowledged resize")
	}
}

func TestPickerFilterTracksEditedRowsAndQuery(t *testing.T) {
	p := picker{items: []menuItem{{label: "first"}, {label: "other"}}, query: "first"}
	if !slices.Equal(p.visible(), []int{0}) {
		t.Fatal("initial query")
	}
	p.items[0].label, p.items[1].detail = "changed", "first"
	if !slices.Equal(p.visible(), []int{1}) {
		t.Fatal("same-size item edit did not invalidate filter")
	}
	p.query = ""
	if !slices.Equal(p.visible(), []int{0, 1}) {
		t.Fatal("clearing query did not restore all rows")
	}
	p.query = "changed"
	if !slices.Equal(p.visible(), []int{0}) {
		t.Fatal("second query reused stale rows")
	}
}

func TestThemeChangeRefreshesCachedStyles(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	dark, plain := uitheme.Named("dark"), uitheme.Named("plain")
	u := workspaceUI{theme: &dark}
	if u.style("surface").Bg == nil {
		t.Fatal("dark surface missing color")
	}
	u.theme = &plain
	if u.style("surface").Bg != nil {
		t.Fatal("old palette survived config reload")
	}
}

func TestInputEchoAdvancesOnePaintOnly(t *testing.T) {
	p := livePane{snapshot: &terminal.Snapshot{}, echoAfter: 5, echoUntil: time.Now().Add(time.Second)}
	p.snapshot.Screen.Sequence = 5
	if p.takeEcho() {
		t.Fatal("unrelated notification consumed echo")
	}
	p.snapshot.Screen.Sequence++
	if !p.takeEcho() || p.takeEcho() {
		t.Fatal("expected exactly one urgent frame")
	}
	p.echoUntil = time.Now().Add(-time.Second)
	if p.takeEcho() {
		t.Fatal("expired echo bypassed background throttling")
	}
}
