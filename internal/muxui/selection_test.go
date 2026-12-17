package muxui

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/terminal"
)

func selectionClipboard(t *testing.T, o *outer) func(string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "clipboard")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	o.output = f
	return func(want string) {
		t.Helper()
		data, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		if want != "" {
			want = "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(want)) + "\a"
		}
		if string(data) != want {
			t.Fatalf("clipboard request = %q, want %q", data, want)
		}
	}
}

func TestDragFreezesOnlyTheSelectedPaneUntilRelease(t *testing.T) {
	u, screen, p, wheel := wheelFixture(t)
	check := selectionClipboard(t, u.outer)
	p.snapshot.Screen.AltScreen, p.snapshot.Screen.MouseTracking = true, true
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	x, y := wheel.X+2, wheel.Y+1
	start := uv.Mouse{Button: uv.MouseLeft, X: x, Y: y}
	end := uv.Mouse{Button: uv.MouseLeft, X: u.width - 1, Y: y}
	u.outer.selectionEvent(uv.MouseClickEvent(start))
	u.outer.selectionEvent(uv.MouseMotionEvent(end))
	for _, pane := range u.panes {
		frame := &pane.snapshot.Screen
		frame.Cells[frame.Columns+2] = terminal.Cell{Width: 1, Text: "!"}
	}
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	check("")
	c := screen.CellAt(x, y)
	if c.Content != "Y" || c.Style.Attrs&uv.AttrReverse == 0 || !strings.Contains(screenLine(screen, y), "!") || !screen.CursorVisible() {
		t.Fatal("drag lost the highlighted frame or froze the neighboring pane")
	}
	u.outer.selectionEvent(uv.MouseReleaseEvent(end))
	check("You: Make switching feel instant.")
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if u.focus != "right" || screen.CellAt(x, y).Content != "!" || len(u.requests) != 0 {
		t.Fatal("release changed focus, requested history or hid the latest frame")
	}
}

func TestDragCopiesVisibleScrollbackInReverseAcrossWholeGraphemes(t *testing.T) {
	u, _, p, wheel := wheelFixture(t)
	check := selectionClipboard(t, u.outer)
	u.scrollPane(wheel)
	frame := p.snapshot.Screen
	h := &terminal.History{Columns: frame.Columns, Lines: make([]string, frame.Height+3)}
	copy(h.Lines, []string{"a界é👩‍💻", "", "  last"})
	u.finishScroll(&copyReply{paneID: "left", scroll: p.scroll, history: h})
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	u.outer.selectionEvent(uv.MouseClickEvent{Button: uv.MouseLeft, X: wheel.X + 3, Y: wheel.Y + 2})
	// Even a fast gesture with no intermediate motion stops on the second half of 界.
	u.outer.selectionEvent(uv.MouseReleaseEvent{Button: uv.MouseLeft, X: wheel.X + 2, Y: wheel.Y})
	check("界é👩‍💻\n\n  la")
	if p.scroll == nil || u.copy != nil {
		t.Fatal("drag changed the scroll position or opened an overlay")
	}
}

func TestDragIgnoresClicksChromeAndInterruptedGestures(t *testing.T) {
	u, _, _, wheel := wheelFixture(t)
	check := selectionClipboard(t, u.outer)
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	press := uv.MouseClickEvent{Button: uv.MouseLeft, X: wheel.X + 2, Y: wheel.Y + 1}
	release := uv.MouseReleaseEvent{Button: uv.MouseLeft, X: press.X + 4, Y: press.Y}
	u.outer.selectionEvent(press)
	u.outer.selectionEvent(uv.MouseReleaseEvent(press))
	for _, click := range []uv.MouseClickEvent{
		{Button: uv.MouseRight, X: press.X, Y: press.Y},
		{Button: uv.MouseLeft, X: press.X, Y: press.Y, Mod: uv.ModShift},
		{Button: uv.MouseLeft, X: 0, Y: press.Y},
		{Button: uv.MouseLeft, X: press.X, Y: 0},
	} {
		u.outer.selectionEvent(click)
		u.outer.selectionEvent(release)
	}
	for _, interrupt := range []uv.Event{uv.BlurEvent{}, uv.PasteEvent{Content: "text"}, uv.KeyPressEvent{Code: 'a'}, wheel} {
		u.outer.selectionEvent(press)
		u.outer.selectionEvent(interrupt)
		u.outer.selectionEvent(release)
	}
	check("")
}

func TestDragCopiesFrozenViewWithoutTheHeaderOrFooter(t *testing.T) {
	u, _ := visualFixture(t, 120, 32, "dark")
	check := selectionClipboard(t, u.outer)
	u.copy = &copyView{}
	u.copy.loaded(&terminal.History{Lines: []string{"first", "second"}})
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	u.outer.selectionEvent(uv.MouseClickEvent{Button: uv.MouseLeft, X: 2, Y: 1})
	u.outer.selectionEvent(uv.MouseReleaseEvent{Button: uv.MouseLeft, X: 5, Y: u.height - 1})
	check("rst\nsecond")
}
