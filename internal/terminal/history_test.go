package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

func historyProcess(t *testing.T, width, height int) *process {
	t.Helper()
	p := &process{vt: vt.NewEmulator(width, height), sequence: 3}
	p.vt.SetScrollbackSize(ScrollbackLines)
	t.Cleanup(func() { _ = p.vt.Close() })
	return p
}

func TestSynchronizedOutputPublishesCompleteFramesAndTimesOut(t *testing.T) {
	p := historyProcess(t, 30, 4)
	updates := make(chan struct{}, 1)
	p.subscribers = map[chan struct{}]bool{updates: true}
	p.updateOutput([]byte("\x1b[?2026hFIRST"))
	if frame, _, err := p.capture(Info{}, false, MaxColumns, false); err != nil || frame.Sequence != 0 || len(updates) != 0 {
		t.Fatalf("published an unfinished synchronized update: seq=%d err=%v", frame.Sequence, err)
	}
	p.updateOutput([]byte(" SECOND\x1b[?2026l"))
	if frame, _, err := p.capture(Info{}, false, MaxColumns, false); err != nil || !strings.Contains(screenText(frame), "FIRST SECOND") || len(updates) != 1 {
		t.Fatalf("complete synchronized update was not published: seq=%d err=%v", frame.Sequence, err)
	}
	<-updates
	p.updateOutput([]byte("\x1b[?2026h STILL LIVE"))
	select {
	case <-updates:
	case <-time.After(time.Second):
		t.Fatal("an unclosed synchronized update blocked the stream")
	}
	if frame, _, err := p.capture(Info{}, false, MaxColumns, false); err != nil || !strings.Contains(screenText(frame), "STILL LIVE") {
		t.Fatal("timeout did not release the latest screen", err)
	}
}

func TestHistoryFreezesUnicodeAndPrimaryScrollbackWithoutLeasingOrMutating(t *testing.T) {
	p := historyProcess(t, 16, 3)
	_, _ = p.vt.WriteString("first 界é👩‍💻\r\nsecond\r\nthird\r\nfourth")
	info := Info{HostEpoch: "epoch", TerminalID: "terminal", Generation: 2}
	h, err := p.history(info, false)
	if err != nil || h.TerminalID != info.TerminalID || h.Generation != 2 || h.Sequence != 3 {
		t.Fatal("history identity", h, err)
	}
	if len(h.Lines) != 4 || h.Lines[0] != "first 界é👩‍💻" || h.Lines[3] != "fourth" {
		t.Fatalf("lost/shifted graphemes: %#v", h.Lines)
	}
	_, _ = p.vt.WriteString(" CHANGED\x1b[?1049halt")
	if h.Lines[3] != "fourth" {
		t.Fatal("snapshot changed with live output")
	}
	alt, _ := p.history(info, false)
	if !alt.AltScreen || len(alt.Lines) != 3 || alt.Lines[0] != "alt" {
		t.Fatalf("alternate view mixed in shell history: %#v", alt)
	}
	_, _ = p.vt.WriteString("\x1b[?1049l")
	p.vt.Resize(8, 3)
	narrow, _ := p.history(info, false)
	if narrow.Lines[0] != "first 界é👩‍💻" {
		t.Fatal("resize clipped historical columns", narrow.Lines)
	}
}

func TestHistoryHostReadDoesNotStealWriterAndRejectsStaleGeneration(t *testing.T) {
	dir, status, l, info := attachFixture(t, `printf 'HISTORY_READY\n'; exec sleep 30`)
	a := attachWriter(t, dir, Target{l.TerminalID, 1})
	nextSnapshot(t, a, func(s Snapshot) bool { return strings.Contains(screenText(s.Screen), "HISTORY_READY") })
	target := Target{l.TerminalID, 1}
	r, err := Call(context.Background(), dir, Request{Op: "history", Epoch: status.Epoch, Target: &target})
	if err != nil || r.History == nil || r.History.HostEpoch != status.Epoch || !strings.Contains(strings.Join(r.History.Lines, "\n"), "HISTORY_READY") {
		t.Fatal("history read failed", err)
	}
	if err = a.SendInput(context.Background(), nil, "still owns writer", false); err != nil {
		t.Fatal(err)
	}
	target.Generation++
	_, err = Call(context.Background(), dir, Request{Op: "history", Epoch: status.Epoch, Target: &target})
	assertCode(t, err, "stale_generation")
	current := mustCall(t, dir, Request{Op: "inspect", Epoch: status.Epoch, Target: &Target{l.TerminalID, 1}})
	if current.Info.PID != info.PID {
		t.Fatal("history changed program")
	}
}

func TestHistoryBoundsWorstCaseGraphemesAndEscaping(t *testing.T) {
	p := historyProcess(t, MaxColumns, MaxRows)
	// Build the maximum-size retained cells directly: the budget must hold
	// independently of parser fragmentation and JSON's escaping expansion.
	text := "a" + strings.Repeat("́", 125)
	line := make(uv.Line, MaxColumns)
	for i := range line {
		line[i] = uv.Cell{Content: text, Width: 1}
	}
	for range ScrollbackLines {
		p.vt.Scrollback().Push(line)
	}
	for y := 0; y < MaxRows; y++ {
		for x := 0; x < MaxColumns; x++ {
			p.vt.SetCell(x, y, &line[x])
		}
	}
	h, err := p.history(Info{}, true)
	if err != nil || h.Omitted == 0 || len(h.Lines) == 0 {
		t.Fatal("unbounded or empty history", err)
	}
	size := 0
	for _, s := range h.Lines {
		size += len(s)
	}
	if size > MaxHistoryBytes {
		t.Fatal("history exceeded budget", size)
	}
	raw, err := json.Marshal(Response{History: &h})
	if err != nil || len(raw) > MaxMessage {
		t.Fatal("history exceeded frame", len(raw), err)
	}
	var frame bytes.Buffer
	if err = writeFrame(&frame, Response{History: &h}); err != nil {
		t.Fatal(err)
	}
}

func TestWidePaneHistoryKeepsABoundedCellBudget(t *testing.T) {
	p := historyProcess(t, legacyMaxColumns, 4)
	p.limitScrollback(legacyMaxColumns)
	if limit := p.vt.Scrollback().MaxLines(); limit != ScrollbackLines {
		t.Fatalf("standard history limit = %d", limit)
	}
	p.limitScrollback(MaxColumns)
	p.vt.Resize(MaxColumns, 4)
	line := strings.Repeat("x", MaxColumns-1) + "\r\n"
	_, _ = p.vt.WriteString(strings.Repeat(line, ScrollbackLines+20))
	if got := p.vt.RetainedScrollbackLen(); got != 128 {
		t.Fatalf("wide pane retained %d lines, want 128", got)
	}
	p.limitScrollback(legacyMaxColumns)
	p.vt.Resize(legacyMaxColumns, 4)
	if got := len(p.vt.Scrollback().Line(0)); got <= legacyMaxColumns || p.vt.Scrollback().MaxLines() != 128 {
		t.Fatalf("resize lost or forgot about retained wide lines, width %d", got)
	}
}

func TestAlternateOutputRetainsOnlyItsLiveGridAcrossResetAndResize(t *testing.T) {
	p := historyProcess(t, legacyMaxColumns, 3)
	line := strings.Repeat("x", legacyMaxColumns-1) + "\r\n"
	_, _ = p.vt.WriteString(strings.Repeat(line, ScrollbackLines+20))
	if got := p.vt.RetainedScrollbackLen(); got != ScrollbackLines {
		t.Fatalf("primary retained rows = %d", got)
	}
	for _, enter := range []string{"\x1b[?1049h", "\x1bc\x1b[?1049h"} {
		_, _ = p.vt.WriteString(enter)
		p.vt.Resize(legacyMaxColumns, 4)
		_, _ = p.vt.WriteString(strings.Repeat(line, 11000))
		if got := p.vt.RetainedScrollbackLen(); got != p.vt.ScrollbackLen() || got > ScrollbackLines {
			t.Fatalf("alternate output retained hidden history: total=%d primary=%d", got, p.vt.ScrollbackLen())
		}
		if p.vt.CellAt(0, 2).Content != "x" {
			t.Fatal("alternate output lost its live screen")
		}
		_, _ = p.vt.WriteString("\x1b[?1049l")
	}
}

func TestLiveAndHistoryPreserveProgramPaletteAndPromptPadding(t *testing.T) {
	dir, status, l, _ := attachFixture(t, `printf '\033[1;36;48;2;23;31;47mYou\033[K\033[0m\n'
 i=0; while [ "$i" -lt 24 ]; do printf 'answer\n'; i=$((i+1)); done
 printf '\033[38;5;203;100mType here\033[K\033[0m'; exec sleep 30`)
	target := Target{l.TerminalID, 1}
	a := attachWriter(t, dir, target)
	f := nextSnapshot(t, a, func(s Snapshot) bool { return strings.Contains(screenText(s.Screen), "Type here") }).Screen
	prompt := f.Cells[(f.Height-1)*f.Columns].Style()
	if prompt.Fg != ansi.IndexedColor(203) || prompt.Bg != ansi.BrightBlack || f.Cells[len(f.Cells)-1].Style().Bg != prompt.Bg {
		t.Fatalf("live prompt palette or padding lost: %+v", prompt)
	}
	req := Request{Op: "history", Epoch: status.Epoch, Target: &target, StyledCells: true}
	h := mustCall(t, dir, req).History
	if h.ScrollbackPushed != f.ScrollbackPushed || h.ScrollbackPushed == 0 || len(h.Styles) != len(h.Lines) || h.Lines[0] != "You" || len(h.Styles[0]) != 2 {
		t.Fatalf("missing styled scrollback: %+v", h)
	}
	spans := h.Styles[0]
	first := spans[0].Style.Style()
	if first.Fg != ansi.Cyan || first.Bg != (color.RGBA{23, 31, 47, 255}) || first.Attrs&uv.AttrBold == 0 ||
		spans[0].Start != 0 || spans[0].End != 3 || spans[1].Start != 3 || spans[1].End != f.Columns || spans[1].Style.Style().Bg != first.Bg {
		t.Fatalf("wrong user row: %+v %+v", first, spans)
	}
	if len(h.Styles[1]) != 0 || h.Styles[len(h.Lines)-1][0].Style.Style() != prompt {
		t.Fatal("style leaked into answer or changed in history")
	}
	req.StyledCells = false
	plain := mustCall(t, dir, req).History
	if plain.Styles != nil || plain.ScrollbackPushed != 0 || !slices.Equal(plain.Lines, h.Lines) {
		t.Fatal("plain history contract changed")
	}
	legacy := mustCall(t, dir, Request{Op: "screen", Epoch: status.Epoch, Target: &target, Row: f.Height - 1, Rows: 1}).Screen
	if c := legacy.Cells[0]; c.FG == nil || c.BG == nil || c.FGIndex != 0 || c.BGIndex != 0 || legacy.ScrollbackPushed != 0 {
		t.Fatal("legacy inspection should retain RGB cells")
	}
}

func TestDenseHistoryBoundsStylesWithoutDroppingText(t *testing.T) {
	p := historyProcess(t, MaxColumns, 2)
	line := make(uv.Line, MaxColumns)
	for x := range line {
		line[x] = uv.Cell{Content: "<", Width: 1, Style: uv.Style{Fg: color.RGBA{255, 255, uint8(x), 255}, Bg: color.White, UnderlineColor: color.White, Attrs: 255, Underline: uv.UnderlineSingle}}
	}
	for range ScrollbackLines {
		p.vt.Scrollback().Push(line)
	}
	h, err := p.history(Info{}, true)
	if err != nil || len(h.Lines) != ScrollbackLines+2 || len(h.Styles) != len(h.Lines) || h.Lines[0] != strings.Repeat("<", MaxColumns) {
		t.Fatal("history lost text", err)
	}
	count := 0
	for _, spans := range h.Styles {
		count += len(spans)
	}
	raw, err := json.Marshal(Response{History: &h})
	if err != nil || len(raw) > MaxMessage || count > maxHistorySpans || count < maxHistorySpans-MaxColumns || len(h.Styles[ScrollbackLines-1]) != MaxColumns {
		t.Fatalf("style budget: %d spans, %d bytes: %v", count, len(raw), err)
	}
}
