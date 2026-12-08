package muxui

import (
	"bytes"
	"io"
	"os"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/creack/pty"
	"github.com/dawksh/supertree/internal/terminal"
)

func TestOuterFrameCarriesCursorPositionWithCells(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "terminal-frame")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	frame := &terminalFrame{File: file}
	screen := uv.NewTerminalScreen(frame, uv.Environ{"TERM=xterm-256color"})
	o := &outer{screen: screen, frame: frame}
	for _, err := range []error{screen.Resize(40, 12), screen.EnterAltScreen(), screen.SetSynchronizedUpdates(true)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	outerTerminal := vt.NewEmulator(40, 12)
	offset := 0
	paint := func(want uv.Position, changed bool) {
		t.Helper()
		if err := o.render(); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		update := data[offset:]
		offset = len(data)
		if !changed && len(update) != 0 {
			t.Fatalf("idle render emitted output: %q", update)
		}
		if changed && (bytes.Count(update, []byte(ansi.SetModeSynchronizedOutput)) != 1 || bytes.Count(update, []byte(ansi.ResetModeSynchronizedOutput)) != 1) {
			t.Fatalf("expected one synchronized update: %q", update)
		}
		if _, err := outerTerminal.Write(update); err != nil {
			t.Fatal(err)
		}
		if got := outerTerminal.CursorPosition(); got != want {
			t.Fatalf("physical cursor after frame = %v, want %v", got, want)
		}
	}
	showCursor(screen, 4, 9, uv.CursorBar, false)
	putText(screen, 1, 2, 20, "Working")
	paint(uv.Pos(4, 9), true)
	putText(screen, 1, 2, 20, "Streaming")
	paint(uv.Pos(4, 9), true)
	showCursor(screen, 8, 9, uv.CursorBar, false)
	paint(uv.Pos(8, 9), true)
	paint(uv.Pos(8, 9), false)
}

func TestOuterResizeBoundsReportedPTYGeometry(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	o := &outer{output: slave, screen: uv.NewTerminalScreen(io.Discard, uv.Environ{"TERM=xterm-256color"})}
	for _, size := range []struct{ columns, rows, width, height uint16 }{
		{65535, 65535, terminal.MaxColumns*2 + 1, terminal.MaxRows*2 + 2},
		{640, 72, 640, 72},
		{120, 36, 120, 36},
		{1, 1, 1, 1},
	} {
		if err = pty.Setsize(master, &pty.Winsize{Cols: size.columns, Rows: size.rows}); err != nil {
			t.Fatal(err)
		}
		w, h, err := o.resize()
		if err != nil || w != int(size.width) || h != int(size.height) || o.screen.Bounds().Dx() != w || o.screen.Bounds().Dy() != h {
			t.Fatal("outer allocation did not confine reported PTY geometry", w, h, err)
		}
	}
}
