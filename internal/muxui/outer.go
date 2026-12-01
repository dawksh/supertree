package muxui

import (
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
	ctx    context.Context
	screen *uv.TerminalScreen
	events chan uv.Event
	errors chan error
	winch  chan os.Signal
	output *os.File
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
	o := &outer{ctx: ctx, screen: uv.NewTerminalScreen(output, os.Environ()), events: make(chan uv.Event, 16), errors: make(chan error, 1), winch: make(chan os.Signal, 1), output: output}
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
				_, _ = output.WriteString(ansi.ResetModeFocusEvent)
				_ = o.screen.Reset()
				_ = o.screen.Flush()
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
		_, err = output.WriteString(ansi.SetModeFocusEvent)
	}
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	return o, cleanup, nil
}

// resize confines both outer cell buffers before allocation, even when the
// terminal reports an oversized geometry. The child has its own smaller limit.
func (o *outer) resize() (int, int, error) {
	w, h, err := term.GetSize(int(o.output.Fd()))
	if err != nil {
		return 0, 0, err
	}
	w, h = max(1, min(w, terminal.MaxColumns*2+1)), max(1, min(h, terminal.MaxRows*2+2))
	return w, h, o.screen.Resize(w, h)
}
