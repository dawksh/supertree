package terminal

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

func TestRenderFramesKeepWireBytesAndIndependentColors(t *testing.T) {
	p := &process{vt: vt.NewEmulator(10, 2)}
	defer p.vt.Close()
	if _, err := p.vt.Write([]byte("\x1b[31;44mAA\x1b[0mB")); err != nil {
		t.Fatal(err)
	}
	frame, err := p.screenLocked(Info{}, 0, 2, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	if frame.Cells[0].FG == nil || frame.Cells[0].BG == nil || frame.Cells[2].FG != nil {
		t.Fatal("expected explicit and default colors")
	}
	frame.Cells[3] = Cell{Text: "<", Width: 1, FG: &color.RGBA{}, UnderlineColor: &color.RGBA{A: 255}}
	packet := Response{Event: "snapshot_chunk", Screen: &frame}
	want, err := json.Marshal(packet)
	if err != nil {
		t.Fatal(err)
	}
	var wire bytes.Buffer
	if err := writeFrame(&wire, packet); err != nil {
		t.Fatal(err)
	}
	if int(binary.BigEndian.Uint32(wire.Bytes())) != len(want) || !bytes.Equal(wire.Bytes()[4:], want) {
		t.Fatal("framing changed the legacy JSON representation")
	}
	var decoded Response
	if err := readFrame(&wire, &decoded, MaxMessage); err != nil {
		t.Fatal(err)
	}
	// Reuse framing scratch and capture another grid before checking the
	// previous packet, including its default and explicit zero-valued colors.
	for i := range 8 {
		_, _ = p.vt.Write([]byte("\r\x1b[32mBB"))
		next, err := p.screenLocked(Info{}, 0, 2, 10, false)
		if err != nil {
			t.Fatal(err)
		}
		next.Cells[0].FG.R = uint8(i)
		if err := writeFrame(&wire, next); err != nil {
			t.Fatal(err)
		}
		var discard Screen
		if err := readFrame(&wire, &discard, MaxMessage); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []Response{packet, decoded} {
		if got, err := json.Marshal(r); err != nil || !bytes.Equal(got, want) {
			t.Fatal("subsequent frame changed earlier screen data", err)
		}
	}
}

func TestLiveStylePreservesMixedPaletteAndTrueColor(t *testing.T) {
	p := &process{vt: vt.NewEmulator(10, 2)}
	defer p.vt.Close()
	if _, err := p.vt.WriteString("\x1b[31;48;2;12;34;56mA\x1b[38;5;203mB\x1b[0mC"); err != nil {
		t.Fatal(err)
	}
	frame, err := p.screenLocked(Info{}, 0, 2, 10, true)
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := frame.Cells[0].LiveStyle(), frame.Cells[1].LiveStyle(), frame.Cells[2].LiveStyle()
	if a.Fg != ansi.Red || b.Fg != ansi.IndexedColor(203) || c.Fg != nil || c.Bg != nil {
		t.Fatalf("lost basic, indexed or default colours: %+v %+v %+v", a, b, c)
	}
	want := color.RGBA{R: 12, G: 34, B: 56, A: 255}
	for _, cell := range frame.Cells[:2] {
		if cell.LiveStyle().Bg == nil || color.RGBAModel.Convert(cell.LiveStyle().Bg) != want || cell.Style().Bg != want {
			t.Fatalf("lost RGB background: %+v", cell)
		}
	}
}

func TestRapidTypingPublishesEachEcho(t *testing.T) {
	dir, _, worker, _ := attachFixture(t, `stty -echo; echo READY; while IFS= read -r line; do echo "ECHO:$line"; done`)
	writer := attachWriter(t, dir, Target{worker.TerminalID, 1})
	nextSnapshot(t, writer, func(s Snapshot) bool { return strings.Contains(screenText(s.Screen), "READY") })
	var elapsed []time.Duration
	for i := range 20 {
		text := fmt.Sprintf("line-%02d", i)
		start := time.Now()
		if err := writer.SendInput(context.Background(), nil, text+"\r", false); err != nil {
			t.Fatal(err)
		}
		nextSnapshot(t, writer, func(s Snapshot) bool { return strings.Contains(screenText(s.Screen), "ECHO:"+text) })
		elapsed = append(elapsed, time.Since(start))
	}
	slices.Sort(elapsed)
	t.Logf("host attachment round trip p50 %s, p95 %s", elapsed[9], elapsed[18])
}
