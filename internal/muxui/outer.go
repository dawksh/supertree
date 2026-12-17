package muxui

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/dawksh/supertree/internal/terminal"
	"golang.org/x/term"
)

type outer struct {
	ctx        context.Context
	screen     *uv.TerminalScreen
	events     chan uv.Event
	errors     chan error
	winch      chan os.Signal
	output     *os.File
	frame      *terminalFrame
	selectable []selectionSource // Only content painted in the last frame.
	drag       *mouseSelection
}

type terminalFrame struct {
	*os.File
	pending bytes.Buffer
}

func (f *terminalFrame) Write(p []byte) (int, error) {
	n := len(p)
	begin, end := ansi.SetModeSynchronizedOutput, ansi.ResetModeSynchronizedOutput
	if bytes.HasSuffix(f.pending.Bytes(), []byte(end)) && bytes.HasPrefix(p, []byte(begin)) {
		f.pending.Truncate(f.pending.Len() - len(end))
		p = p[len(begin):]
	}
	_, _ = f.pending.Write(p)
	return n, nil
}

func (f *terminalFrame) flush() error {
	if f.pending.Len() == 0 {
		return nil
	}
	_, err := f.File.Write(f.pending.Bytes())
	f.pending.Reset()
	return err
}

func (o *outer) render() error {
	o.paintSelection()
	if err := o.screen.Display(nil); err != nil || o.frame == nil {
		return err
	}
	// Ultraviolet queues its cursor move after flushing the renderer. Drain
	// it before sending the frame so the caret never lands on the last cell
	// painted, including during cursor-only updates.
	if o.screen.CursorVisible() {
		if err := o.screen.Display(nil); err != nil {
			return err
		}
	}
	return o.frame.flush()
}

func openOuter(parent context.Context, input, output *os.File) (*outer, func(), error) {
	if !term.IsTerminal(int(input.Fd())) || !term.IsTerminal(int(output.Fd())) {
		return nil, nil, fmt.Errorf("native attachment requires terminal input and output")
	}
	state, err := term.MakeRaw(int(input.Fd()))
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	reader, err := uv.NewCancelReader(input)
	if err != nil {
		cancel()
		term.Restore(int(input.Fd()), state)
		return nil, nil, err
	}
	frame := &terminalFrame{File: output}
	o := &outer{ctx: ctx, screen: uv.NewTerminalScreen(frame, os.Environ()), events: make(chan uv.Event, 16), errors: make(chan error, 1), winch: make(chan os.Signal, 1), output: output, frame: frame}
	done := make(chan struct{})
	go func() {
		defer close(done)
		o.errors <- uv.NewTerminalReader(&pasteReader{r: reader, fastMeta: true}, os.Getenv("TERM")).StreamEvents(ctx, o.events)
	}()
	signal.Notify(o.winch, syscall.SIGWINCH)
	cleanup := func() {
		cancel()
		reader.Cancel()
		signal.Stop(o.winch)
		for {
			select {
			case <-done:
				reader.Close()
				_, _ = output.WriteString(ansi.ResetModeMouseButtonEvent + ansi.ResetModeMouseExtSgr + ansi.ResetModeFocusEvent)
				_ = o.screen.Reset()
				_ = o.screen.Flush()
				_ = frame.flush()
				_, _ = output.WriteString(ansi.ShowCursor)
				_ = term.Restore(int(input.Fd()), state)
				return
			case <-o.events:
			}
		}
	}
	if err = o.screen.EnterAltScreen(); err == nil {
		err = o.screen.EnableBracketedPaste()
	}
	if err == nil {
		err = o.screen.SetSynchronizedUpdates(true)
	}
	if err == nil {
		err = o.screen.HideCursor()
	}
	if err == nil {
		// Button-event mode reports drags and keeps alternate-screen wheel
		// gestures from becoming Up/Down keystrokes.
		_, err = output.WriteString(ansi.SetModeFocusEvent + ansi.SetModeMouseExtSgr + ansi.SetModeMouseButtonEvent)
	}
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	return o, cleanup, nil
}

// A style or visibility command can restart the terminal's cursor blink.
// Emit it only when the cursor actually changes, independently of repainting cells.
func showCursor(screen *uv.TerminalScreen, x, y int, shape uv.CursorShape, blink bool) {
	visible := screen.CursorVisible()
	_ = screen.SetCursorPosition(x, y)
	if previousShape, previousBlink := screen.CursorStyle(); !visible || shape != previousShape || blink != previousBlink {
		_ = screen.SetCursorStyle(shape, blink)
	}
	if !visible {
		_ = screen.ShowCursor()
	}
}

func hideCursor(screen *uv.TerminalScreen) {
	if screen.CursorVisible() {
		_ = screen.HideCursor()
	}
}

// resize confines both outer cell buffers before allocation, even when the
// terminal reports an oversized geometry. The child has its own smaller limit.
func (o *outer) resize() (int, int, error) {
	o.drag, o.selectable = nil, nil
	w, h, err := term.GetSize(int(o.output.Fd()))
	if err != nil {
		return 0, 0, err
	}
	w, h = max(1, min(w, terminal.MaxColumns*2+1)), max(1, min(h, terminal.MaxRows*2+2))
	return w, h, o.screen.Resize(w, h)
}
