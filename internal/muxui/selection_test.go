package muxui

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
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

func TestDragScrollsContinuouslyFromFrozenPaneAndCopiesOffscreenAnchor(t *testing.T) {
	u, screen, p, wheel := wheelFixture(t)
	o := u.outer
	check := selectionClipboard(t, o)
	u.scrollPane(wheel)
	f := p.snapshot.Screen
	h := &terminal.History{Columns: f.Columns, Lines: make([]string, f.Height+6), Styles: make([][]terminal.HistorySpan, f.Height+6)}
	copy(h.Lines, []string{"a界é", "two", "three", "four", "five"})
	h.Styles[0] = []terminal.HistorySpan{{Start: 1, End: 3, Style: terminal.Cell{BGIndex: 204}}}
	u.finishScroll(&copyReply{paneID: "left", scroll: p.scroll, history: h})
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	x, y := wheel.X, wheel.Y
	o.selectionEvent(uv.MouseClickEvent{Button: uv.MouseLeft, X: x + 2, Y: y + 1})
	if o.selectionTick() != nil {
		t.Fatal("click triggered scrolling")
	}
	edge := uv.MouseMotionEvent{Button: uv.MouseLeft, X: x + 2, Y: y}
	o.selectionEvent(edge)
	for i := 0; i < 3; i++ {
		select {
		case <-o.selectionTick():
			if !o.scrollSelection("") {
				t.Fatal("stalled at edge")
			}
		case <-time.After(time.Second):
			t.Fatal("held drag did not keep ticking")
		}
	}
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if o.selectionTick() != nil || screen.CellAt(x+1, y).Content != "界" || screen.CellAt(x+1, y).Style.Bg != ansi.IndexedColor(203) || screen.CellAt(x+1, y).Style.Attrs&uv.AttrReverse == 0 {
		t.Fatal("did not stop on the first styled grapheme")
	}
	check("")
	o.selectionEvent(uv.MouseReleaseEvent(edge))
	check("界é\ntwo\nthree\nfour\nfiv")
	if u.focus != "right" || p.scroll.offset != 3 || o.selectionTick() != nil || len(u.requests) != 1 {
		t.Fatal("drag changed focus, moved the original viewport, or read history again")
	}
}

func TestDragLiveHistorySkipsRowsPrintedDuringGesture(t *testing.T) {
	u, screen, p, wheel := wheelFixture(t)
	o := u.outer
	check := selectionClipboard(t, o)
	f := &p.snapshot.Screen
	f.ScrollbackPushed = 12
	f.Cells[0].Text = "A"
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	x, y := wheel.X, wheel.Y
	press := uv.MouseClickEvent{Button: uv.MouseLeft, X: x + 4, Y: y + 1}
	edge := uv.MouseMotionEvent{Button: uv.MouseLeft, X: x, Y: y - 1}
	o.selectionEvent(press)
	o.selectionEvent(edge)
	if o.selectionTick() == nil {
		t.Fatal("live drag did not schedule an edge read")
	}
	h := &terminal.History{
		Columns: f.Columns, Sequence: f.Sequence + 1, ScrollbackPushed: 13,
		Lines: make([]string, f.Height+3), Styles: make([][]terminal.HistorySpan, f.Height+3),
	}
	copy(h.Lines, []string{"oldest", "previous", "A"})
	latest := *p.snapshot
	latest.Screen.Cells = append([]terminal.Cell(nil), f.Cells...)
	latest.Screen.Cells[0].Text = "!"
	p.snapshot = &latest
	o.drag.tick = nil
	o.selectionEvent(selectionHistory{o.drag, h})
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if screen.CellAt(x, y).Content != "p" || screen.CellAt(x, y+1).Content != "A" {
		t.Fatal("duplicated or replaced the frozen top row")
	}
	o.selectionEvent(uv.MouseMotionEvent{Button: uv.MouseLeft, X: x, Y: y + 2})
	if o.selectionTick() != nil {
		t.Fatal("drag kept scrolling inside pane")
	}
	o.selectionEvent(edge)
	if !o.scrollSelection("") {
		t.Fatal("drag did not resume")
	}
	o.selectionEvent(uv.MouseReleaseEvent(edge))
	check("oldest\nprevious\nA\n  You")
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if screen.CellAt(x, y).Content != "!" || p.scroll != nil || o.selectionTick() != nil {
		t.Fatal("release did not restore live pane")
	}
}

func TestDragCopyViewScrollsPastAnchorAndCanReverse(t *testing.T) {
	u, screen := visualFixture(t, 120, 32, "dark")
	o := u.outer
	check := selectionClipboard(t, o)
	u.copy = &copyView{}
	h := &terminal.History{Lines: make([]string, 70)}
	for i := range h.Lines {
		h.Lines[i] = "row"
	}
	u.copy.loaded(h)
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	o.selectionEvent(uv.MouseClickEvent{Button: uv.MouseLeft, X: 2, Y: 2})
	edge := uv.MouseMotionEvent{Button: uv.MouseLeft, X: 0, Y: 1}
	o.selectionEvent(edge)
	for range 35 {
		if !o.scrollSelection("") {
			t.Fatal("stalled before anchor moved offscreen")
		}
	}
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if screen.CellAt(0, 1).Content != "r" || screen.CellAt(0, u.height-2).Style.Attrs&uv.AttrReverse == 0 {
		t.Fatal("lost offscreen anchor")
	}
	o.selectionEvent(uv.MouseMotionEvent{Button: uv.MouseLeft, X: 0, Y: u.height - 1})
	if o.selectionTick() == nil || !o.scrollSelection("") {
		t.Fatal("could not reverse edge scroll")
	}
	o.selectionEvent(edge)
	o.selectionEvent(uv.MouseReleaseEvent(edge))
	check(strings.Repeat("row\n", 35) + "row")
}

func TestDragNeverFetchesAlternateHistoryOrAppliesLateReplies(t *testing.T) {
	u, _, p, wheel := wheelFixture(t)
	o := u.outer
	check := selectionClipboard(t, o)
	for _, alt := range []bool{true, false} {
		p.snapshot.Screen.AltScreen = alt
		if err := u.paint(); err != nil {
			t.Fatal(err)
		}
		o.selectionEvent(uv.MouseClickEvent{Button: uv.MouseLeft, X: wheel.X, Y: wheel.Y + 1})
		o.selectionEvent(uv.MouseMotionEvent{Button: uv.MouseLeft, X: wheel.X, Y: wheel.Y})
		if alt && o.selectionTick() != nil {
			t.Fatal("alternate screen exposed primary history")
		}
		old := o.drag
		o.selectionEvent(uv.BlurEvent{})
		o.selectionEvent(selectionHistory{old, &terminal.History{Columns: p.snapshot.Screen.Columns, Lines: []string{"late"}}})
		if o.drag != nil || o.selectionTick() != nil {
			t.Fatal("history revived cancelled drag")
		}
	}
	check("")
}

func TestClickFocusesSplitBeforeNextKey(t *testing.T) {
	u, _, left, wheel := wheelFixture(t)
	right := u.panes["right"]
	check := selectionClipboard(t, u.outer)
	left.queue, right.queue = make(chan paneInput, 4), make(chan paneInput, 4)
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	<-left.queue
	<-right.queue
	click := func(x, y int, want string) {
		t.Helper()
		press := uv.MouseClickEvent{Button: uv.MouseLeft, X: x, Y: y}
		if u.paneClickEvent(press) || u.focus == want {
			t.Fatal("press stole focus before release")
		}
		u.outer.selectionEvent(press)
		release := uv.MouseReleaseEvent(press)
		if !u.paneClickEvent(release) || u.focus != want {
			t.Fatalf("click focused %q instead of %q", u.focus, want)
		}
		u.outer.selectionEvent(release)
		check("")
	}
	click(wheel.X+2, wheel.Y+1, "left")
	u.key(uv.Key{Code: 'x'})
	if len(left.queue) != 2 || len(right.queue) != 1 || !*(<-left.queue).focused || *(<-right.queue).focused || (<-left.queue).key.Code != 'x' {
		t.Fatal("focus must precede typing without forwarding any mouse input")
	}
	r := right.placement.Rect
	click(r.X+3, r.Y, "right")
	if len(left.queue) != 1 || len(right.queue) != 1 || *(<-left.queue).focused || !*(<-right.queue).focused {
		t.Fatal("heading click did not switch focus back")
	}
}

func TestPaneFocusIgnoresDragsInterruptionsAndChrome(t *testing.T) {
	u, _, p, wheel := wheelFixture(t)
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	x, y := wheel.X+1, wheel.Y+1
	press := uv.MouseClickEvent{Button: uv.MouseLeft, X: x, Y: y}
	release := uv.MouseReleaseEvent(press)
	for _, event := range []uv.Event{
		uv.MouseMotionEvent{Button: uv.MouseLeft, X: x + 1, Y: y},
		uv.BlurEvent{}, uv.KeyPressEvent{Code: 'x'}, uv.PasteEvent{Content: "x"}, wheel,
	} {
		u.paneClickEvent(press)
		u.paneClickEvent(event)
		if u.paneClickEvent(release) || u.focus != "right" {
			t.Fatalf("%T left a click pending", event)
		}
	}
	for _, click := range []uv.MouseClickEvent{
		{Button: uv.MouseRight, X: x, Y: y},
		{Button: uv.MouseLeft, X: x, Y: y, Mod: uv.ModShift},
		{Button: uv.MouseLeft, X: 0, Y: y},
		{Button: uv.MouseLeft, X: p.placement.Rect.X + p.placement.Rect.Width, Y: y},
		{Button: uv.MouseLeft, X: x, Y: 0},
	} {
		u.paneClickEvent(click)
		if u.paneClickEvent(uv.MouseReleaseEvent(click)) || u.focus != "right" {
			t.Fatalf("unexpected focus for %+v", click)
		}
	}
	u.paneClickEvent(press)
	if u.paneClickEvent(uv.MouseReleaseEvent{Button: uv.MouseLeft, X: x + 1, Y: y}) {
		t.Fatal("fast drag changed focus")
	}
	u.paneClickEvent(press)
	u.menu = &picker{}
	if u.paneClickEvent(release) {
		t.Fatal("click passed through menu")
	}
	u.menu = nil
	u.paneClickEvent(press)
	u.panes["left"] = &livePane{placement: p.placement}
	if u.paneClickEvent(release) || u.focus != "right" {
		t.Fatal("stale click focused a replacement pane")
	}
}
