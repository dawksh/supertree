package muxui

import (
	"image/color"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/terminal"
)

func TestDirectPanePaintPreservesBoundsColorsAndWideCells(t *testing.T) {
	screen := uv.NewScreen(8, 4)
	marker := uv.Cell{Content: "#", Width: 1}
	for y := 0; y < 4; y++ {
		for x := 0; x < 8; x++ {
			screen.SetCell(x, y, &marker)
		}
	}
	red, blue := color.RGBA{R: 255, A: 255}, color.RGBA{B: 255, A: 255}
	frame := terminal.Screen{Columns: 4, Height: 2, Cells: []terminal.Cell{
		{Text: "A", Width: 1, FG: &red, BG: &blue}, {Text: "界", Width: 2}, {}, {Text: "Z", Width: 1},
		{Text: "\x1b]52;c;private\a", Width: 1}, {Text: "B", Width: 1}, {Text: "界", Width: 2}, {},
	}}
	paintCells(screen, frame, 2, 1, 3, 2)
	for y := 0; y < 4; y++ {
		for x := 0; x < 8; x++ {
			if (x < 2 || x >= 5 || y < 1 || y >= 3) && screen.CellAt(x, y).Content != "#" {
				t.Fatalf("pane paint changed neighbor at %d,%d", x, y)
			}
		}
	}
	if screen.CellAt(2, 1).Content != "A" || !sameColor(screen.CellAt(2, 1).Style.Fg, red) || !sameColor(screen.CellAt(2, 1).Style.Bg, blue) {
		t.Fatal("program colors or offset changed")
	}
	if screen.CellAt(3, 1).Content != "界" || screen.CellAt(4, 1).Width != 0 {
		t.Fatal("wide glyph lost its continuation")
	}
	if screen.CellAt(2, 2).Content != " " || screen.CellAt(3, 2).Content != "B" || screen.CellAt(4, 2).Content != " " || screen.CellAt(3, 2).Style.Fg != nil {
		t.Fatal("controls, clipped wide glyph, or prior cell style leaked")
	}
}

func TestFirstFrameWaitsForResizeAndCurrentSnapshot(t *testing.T) {
	u, _ := visualFixture(t, 120, 36, "terminal")
	if !u.framesReady() {
		t.Fatal("current frames were not ready")
	}
	p := u.panes[u.geometry.Panes[0].PaneID]
	p.desiredResize = 1
	if u.framesReady() {
		t.Fatal("unacknowledged resize treated as current")
	}
	p.ackedResize, p.geometry = 1, 2
	if u.framesReady() {
		t.Fatal("old geometry treated as current")
	}
	p.snapshot.Screen.Geometry = 2
	if !u.framesReady() {
		t.Fatal("acknowledged current frame still delayed")
	}
	p.snapshot = nil
	if u.framesReady() {
		t.Fatal("missing snapshot treated as current")
	}
}

func TestPaneRepaintClearsOldWideCellsControlsAndPadding(t *testing.T) {
	screen := uv.NewScreen(8, 4)
	marker := uv.Cell{Content: "#", Width: 1}
	for y := 0; y < 4; y++ {
		for x := 0; x < 8; x++ {
			screen.SetCell(x, y, &marker)
		}
	}
	red := color.RGBA{R: 255, A: 255}
	first := terminal.Screen{Columns: 4, Height: 2, Cells: []terminal.Cell{
		{Text: "界", Width: 2}, {}, {Text: "C", Width: 1}, {Text: "D", Width: 1},
		{Text: " ", Width: 1, BG: &red}, {Text: " ", Width: 1, BG: &red}, {Text: " ", Width: 1, BG: &red}, {Text: " ", Width: 1, BG: &red},
	}}
	paintCells(screen, first, 2, 1, 4, 2)
	second := terminal.Screen{Columns: 4, Height: 1, Cells: []terminal.Cell{
		{Text: "A", Width: 1}, {Text: "B", Width: 1}, {Text: "\x1b", Width: 2}, {},
	}}
	paintCells(screen, second, 2, 1, 4, 2)
	if screen.CellAt(2, 1).Content != "A" || screen.CellAt(3, 1).Content != "B" {
		t.Fatal("replacing a wide cell lost its neighboring characters")
	}
	for y := 1; y < 3; y++ {
		for x := 2; x < 6; x++ {
			cell := screen.CellAt(x, y)
			if (y == 2 || x >= 4) && (cell.Content != " " || cell.Width != 1 || cell.Style.Bg != nil) {
				t.Fatalf("repaint retained a wide continuation, control or old style at %d,%d: %+v", x, y, cell)
			}
		}
	}
	if screen.CellAt(1, 1).Content != "#" || screen.CellAt(6, 2).Content != "#" {
		t.Fatal("repaint crossed the pane boundary")
	}
}
