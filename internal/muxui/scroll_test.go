package muxui

import (
	"errors"
	"image/color"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/dawksh/supertree/internal/terminal"
)

func wheelFixture(t *testing.T) (*workspaceUI, *uv.TerminalScreen, *livePane, uv.MouseWheelEvent) {
	t.Helper()
	u, screen := visualFixture(t, 120, 32, "dark")
	u.data.Host.Version = terminal.ProtocolVersion
	u.data.Host.Capabilities = []string{"wheel-events-v1", "screen-mouse-tracking-v1", "history-snapshot-v1"}
	p := u.panes["left"]
	area := paneContentRect(p.placement.Rect)
	return u, screen, p, uv.MouseWheelEvent{X: area.X, Y: area.Y, Button: uv.MouseWheelUp}
}

func TestWheelKeepsHistoryInHoveredPane(t *testing.T) {
	u, screen, p, wheel := wheelFixture(t)
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	top := screenLine(screen, 0)
	area := paneContentRect(p.placement.Rect)
	leftStyle := screen.CellAt(area.X+2, area.Y+8).Style
	u.scrollPane(wheel)
	u.scrollPane(wheel)
	if u.copy != nil || len(u.requests) != 1 || u.focus != "right" || p.scroll == nil {
		t.Fatal("wheel opened copy mode, stole focus, or read history repeatedly")
	}
	frame := p.snapshot.Screen
	h := &terminal.History{Columns: frame.Columns, Lines: make([]string, frame.Height+5)}
	h.Lines[0] = "older 界é" + strings.Repeat("X", u.width)
	u.finishScroll(&copyReply{paneID: "left", scroll: p.scroll, history: h})
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(screenLine(screen, area.Y), "older 界é") || screenLine(screen, 0) != top ||
		!strings.Contains(screenLine(screen, area.Y+2), "package workspace") || !screen.CursorVisible() {
		t.Fatal("history hid the adjacent program, its cursor, or the workspace header")
	}
	if leftStyle.Fg == nil || screen.CellAt(area.X+2, area.Y+8+5).Style.Fg != leftStyle.Fg {
		t.Fatal("scrolling discarded the visible screen's colors")
	}
	u.panes["right"].queue = make(chan paneInput, 1)
	u.key(uv.Key{Code: 'x'})
	if p.scroll == nil || len(u.panes["right"].queue) != 1 {
		t.Fatal("scrolling interfered with keyboard input in another pane")
	}
	wheel.Button = uv.MouseWheelDown
	u.scrollPane(wheel)
	u.scrollPane(wheel)
	if p.scroll != nil {
		t.Fatal("did not return to live output at the bottom")
	}
}

func TestWheelCancelsPendingHistoryOnInput(t *testing.T) {
	for _, action := range []string{"typing", "paste", "escape", "reverse"} {
		t.Run(action, func(t *testing.T) {
			u, _, p, wheel := wheelFixture(t)
			u.focus = "left"
			p.queue = make(chan paneInput, 1)
			u.scrollPane(wheel)
			pending := p.scroll
			if pending == nil {
				t.Fatal("wheel did not request history")
			}
			switch action {
			case "typing":
				u.key(uv.Key{Code: 'x'})
				if len(p.queue) != 1 || (<-p.queue).key.Code != 'x' {
					t.Fatal("first key lost")
				}
			case "paste":
				u.send(paneInput{text: "hello", paste: true})
				if len(p.queue) != 1 || (<-p.queue).text != "hello" {
					t.Fatal("paste lost")
				}
			case "escape":
				u.key(uv.Key{Code: uv.KeyEscape})
			case "reverse":
				wheel.Button = uv.MouseWheelDown
				u.scrollPane(wheel)
			}
			u.finishScroll(&copyReply{paneID: "left", scroll: pending, err: errors.New("stale reply")})
			if p.scroll != nil || len(p.queue) != 0 || u.message != "" {
				t.Fatal("stale history affected live pane", u.message)
			}
		})
	}
}

func TestWheelRespectsProgramMouseModeAndAlternateScreen(t *testing.T) {
	u, _, p, wheel := wheelFixture(t)
	p.queue = make(chan paneInput, 1)
	p.snapshot.Screen.AltScreen = true
	u.scrollPane(wheel)
	if p.scroll != nil || len(p.queue) != 0 || len(u.requests) != 0 {
		t.Fatal("alternate screen exposed primary history or got unrequested input")
	}
	p.snapshot.Screen.MouseTracking = true
	u.scrollPane(wheel)
	if len(p.queue) != 1 || (<-p.queue).wheel == nil || len(u.requests) != 0 {
		t.Fatal("wheel did not go to the mouse-aware program")
	}
}

func TestWheelLeavesLiveOutputAloneWithoutUsableHistory(t *testing.T) {
	for _, mode := range []string{"empty", "alternate", "resized", "failed"} {
		t.Run(mode, func(t *testing.T) {
			u, _, p, wheel := wheelFixture(t)
			u.scrollPane(wheel)
			frame := p.snapshot.Screen
			h := &terminal.History{Columns: frame.Columns, Lines: make([]string, frame.Height+1)}
			reply := &copyReply{paneID: "left", scroll: p.scroll, history: h}
			switch mode {
			case "empty":
				h.Lines = h.Lines[:frame.Height]
			case "alternate":
				h.AltScreen = true
			case "resized":
				h.Columns++
			case "failed":
				reply.err = errors.New("history unavailable")
			}
			u.finishScroll(reply)
			if p.scroll != nil || u.copy != nil || (u.message != "") != (mode == "failed") {
				t.Fatal("unusable history obscured the live pane or gave the wrong status", u.message)
			}
		})
	}
}

func TestWheelHoldsPositionAcrossOutputAndResumesLatestFrame(t *testing.T) {
	u, screen, p, wheel := wheelFixture(t)
	u.focus = "left"
	u.scrollPane(wheel)
	frame := p.snapshot.Screen
	h := &terminal.History{Columns: frame.Columns, Lines: make([]string, frame.Height+3)}
	h.Lines[0] = "earlier"
	u.finishScroll(&copyReply{paneID: "left", scroll: p.scroll, history: h})

	latest := *p.snapshot
	latest.Screen.Sequence++
	latest.Screen.Cells = append([]terminal.Cell(nil), frame.Cells...)
	for i, ch := range "latest" {
		latest.Screen.Cells[i] = terminal.Cell{Text: string(ch), Width: 1}
	}
	p.snapshot = &latest
	area := paneContentRect(p.placement.Rect)
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(screenLine(screen, area.Y), "earlier") || screen.CursorVisible() {
		t.Fatal("incoming frames displaced scrollback or showed the live cursor")
	}
	wheel.Button = uv.MouseWheelDown
	u.scrollPane(wheel)
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(screenLine(screen, area.Y), "latest") || !screen.CursorVisible() {
		t.Fatal("returning to the bottom did not show the most recent output and cursor")
	}
}

func TestHistoryKeepsProgramColorsInWheelAndKeyboardViews(t *testing.T) {
	u, screen, p, wheel := wheelFixture(t)
	f := p.snapshot.Screen
	h := &terminal.History{Columns: f.Columns, Sequence: f.Sequence + 1, Lines: make([]string, f.Height+3), Styles: make([][]terminal.HistorySpan, f.Height+3)}
	h.Lines[0], h.Lines[1], h.Lines[3] = "界You", "answer", "prompt"
	bg := color.RGBA{31, 43, 59, 255}
	h.Styles[0] = []terminal.HistorySpan{
		{Start: 0, End: 2, Style: terminal.Cell{FGIndex: 203 + 1}},
		{Start: 2, End: f.Columns, Style: terminal.Cell{BG: &bg, Attrs: uv.AttrBold}},
	}
	h.Styles[3] = []terminal.HistorySpan{{Start: 0, End: f.Columns, Style: terminal.Cell{BG: &bg}}}
	check := func(x, y int) {
		t.Helper()
		if screen.CellAt(x, y).Style.Fg != ansi.IndexedColor(203) || screen.CellAt(x+2, y).Style.Bg != bg ||
			screen.CellAt(x+f.Columns-1, y).Style.Bg != bg || screen.CellAt(x, y+1).Style.Bg != nil || screen.CellAt(x, y+3).Style.Bg != bg {
			t.Fatal("lost palette, RGB background or trailing spaces, or colored an unstyled reply")
		}
	}
	u.scrollPane(wheel)
	u.finishScroll(&copyReply{paneID: "left", scroll: p.scroll, history: h})
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	check(wheel.X, wheel.Y)
	u.copy = &copyView{}
	u.copy.loaded(h)
	u.copy.query = "You"
	u.copy.search()
	u.copy.cursor = copyPoint{row: 1, col: 1}
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	check(0, 1)
	if c := screen.CellAt(2, 1); c.Style.Underline != uv.UnderlineSingle || c.Style.Attrs&uv.AttrBold == 0 {
		t.Fatal("search lost style or did not underline the result")
	}
}
