package muxui

import (
	"io"
	"slices"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/terminal"
)

// Measure a small live output update, including scanning the pane for links.
// Each paint receives a different immutable screen, just as on a key echo.
func BenchmarkNativeEchoCompose(b *testing.B) {
	u, _ := visualFixtureLayout(b, 160, 48, "terminal", true)
	screen := uv.NewTerminalScreen(io.Discard, uv.Environ{"TERM=xterm-256color", "COLORTERM=truecolor"})
	u.outer.screen = screen
	if err := screen.EnterAltScreen(); err != nil {
		b.Fatal(err)
	}
	if err := screen.Resize(u.width, u.height); err != nil {
		b.Fatal(err)
	}
	p := u.panes[u.focus]
	a := p.snapshot
	other := *a
	other.Screen.Cells = slices.Clone(a.Screen.Cells)
	other.Screen.Cells[other.Screen.Columns*16+5] = terminal.Cell{Text: "x", Width: 1}
	snapshots := []*terminal.Snapshot{a, &other}
	if err := u.paint(); err != nil {
		b.Fatal(err)
	}
	nativeBenchmark(b, func(i int) {
		p.snapshot = snapshots[(i+1)%2]
		if err := u.paint(); err != nil {
			b.Fatal(err)
		}
	})
}

func TestLivePaintMatchesFullPaneForWrappedAndExplicitLinks(t *testing.T) {
	u, screen := visualFixtureLayout(t, 120, 36, "terminal", true)
	p := u.panes[u.focus]
	rect := paneContentRect(p.placement.Rect)
	w := rect.Width
	// Begin at the end of a line so the URL spans two rows.
	start := 4*w - len("https://")
	printAt := func(i int, text string) {
		for _, r := range text {
			p.snapshot.Screen.Cells[i] = terminal.Cell{Text: string(r), Width: 1}
			i++
		}
	}
	const explicit = "https://example.test/named"
	p.snapshot.Screen.Links = []terminal.Hyperlink{{Row: 4, Start: 17, End: 20, URL: explicit}}
	printAt(start, "https://example.test     tag ")
	paint := func() {
		t.Helper()
		if err := u.paint(); err != nil {
			t.Fatal(err)
		}
		// The full paint remains the reference for links and cell styles.
		want := uv.NewScreen(w, rect.Height)
		grid := &p.snapshot.Screen
		paintCells(want, *grid, 0, 0, w, rect.Height)
		selectionSource{area: want.Bounds(), frame: grid}.paintLinks(want)
		for y := 0; y < rect.Height; y++ {
			for x := 0; x < w; x++ {
				got := screen.CellAt(rect.X+x, rect.Y+y)
				if !got.Equal(want.CellAt(x, y)) {
					t.Fatalf("row %d col %d: %+v, want %+v", y, x, got, want.CellAt(x, y))
				}
			}
		}
		if len(u.outer.selectable) != 1 || u.outer.selectable[0].area != uv.Rect(rect.X, rect.Y, w, rect.Height) || u.outer.selectable[0].frame != grid {
			t.Fatal("partial redraw lost the current selection viewport")
		}
	}
	advance := func() {
		next := *p.snapshot
		next.Screen.Cells = slices.Clone(next.Screen.Cells)
		p.snapshot = &next
	}
	paint()
	advance()
	printAt(4*w, "changed.test")
	paint()
	if f := u.painted[0]; f.skipTop != 3 || f.skipBottom != rect.Height-5 {
		t.Fatalf("expected to repaint only the wrapped link, skipped %d top and %d bottom rows", f.skipTop, f.skipBottom)
	}
	advance()
	printAt(start, "        ")
	paint()
	advance()
	printAt(start, "https://")
	paint()
	advance()
	p.snapshot.Screen.Links = nil
	paint()
	advance()
	p.snapshot.Screen.Cells[4*w] = terminal.Cell{Text: "界", Width: 2, FGIndex: 7}
	p.snapshot.Screen.Cells[4*w+1] = terminal.Cell{}
	paint()
	advance()
	p.snapshot.Screen.CursorX++
	paint()
	if !u.painted[0].reuse {
		t.Fatal("redrew a cursor-only update")
	}
}
