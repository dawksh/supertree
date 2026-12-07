package muxui

import (
	"io"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/creack/pty"
	"github.com/dawksh/supertree/internal/terminal"
)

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
