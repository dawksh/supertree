// Package muxui is the native single-terminal client. It owns outer-terminal
// input/output; the independent host owns the child, modes and authoritative grid.
package muxui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/terminal"
	"golang.org/x/term"
)

func Attach(ctx context.Context, dir string, target terminal.Target, readOnly bool, input, output *os.File) error {
	if !term.IsTerminal(int(input.Fd())) || !term.IsTerminal(int(output.Fd())) {
		return fmt.Errorf("native attach requires terminal input and output")
	}
	attachment, err := terminal.DialAttachment(ctx, dir, target, readOnly)
	if err != nil {
		return err
	}
	defer attachment.Close()
	o, cleanup, err := openOuter(ctx, input, output)
	if err != nil {
		return err
	}
	defer func() {
		if cleanup != nil {
			cleanup()
		}
	}()
	root := attachment.Attached.Directory
	if root == "" {
		root, _ = os.Getwd()
	}
	files := fileOpener{workspace: attachment.Attached.Info.WorkspaceID, root: root, readOnly: readOnly}
	var message string
	width, height := 0, 0
	var desiredGeometry uint64
	var latest *terminal.Snapshot
	resize := func() error {
		w, h, err := o.resize()
		if err != nil {
			return err
		}
		width, height = w, h
		if w >= 2 && h >= 2 && !readOnly && attachment.Attached.Info.State != "exited" && (latest == nil || latest.Info.State != "exited") {
			geometry, err := attachment.Resize(ctx, min(w, terminal.MaxColumns), min(h, terminal.MaxRows))
			if err != nil {
				var coded *command.Error
				if errors.As(err, &coded) && coded.Code == "terminal_exited" {
					return attachment.Resnapshot()
				}
				return err
			}
			desiredGeometry = geometry
		}
		return nil
	}
	paint := func() error {
		if latest == nil {
			return nil
		}
		if latest.Screen.Geometry < desiredGeometry {
			return nil
		}
		screen := o.screen
		paintScreen(screen, latest.Screen, width, height)
		rows := min(height, latest.Screen.Height)
		if latest.Info.State == "exited" && height > 0 {
			rows = min(rows, height-1)
			label := "exited | M-q detach"
			if latest.Info.Signal != 0 {
				label = fmt.Sprintf("exited (signal %d) | M-q detach", latest.Info.Signal)
			} else if latest.Info.ExitCode != nil {
				label = fmt.Sprintf("exited (%d) | M-q detach", *latest.Info.ExitCode)
			}
			for x := 0; x < width; x++ {
				cell := uv.EmptyCell
				if x < len(label) {
					cell = uv.Cell{Content: string(label[x]), Width: 1}
				}
				screen.SetCell(x, height-1, &cell)
			}
			hideCursor(screen)
		}
		if message != "" && height > 0 {
			rows = min(rows, height-1)
			putText(screen, 0, height-1, width, message+strings.Repeat(" ", width))
		}
		o.selectable = append(o.selectable[:0], selectionSource{area: uv.Rect(0, 0, min(width, latest.Screen.Columns), rows), frame: &latest.Screen})
		o.selectable[0].paintLinks(screen)
		return o.render()
	}
	resume := func() error {
		if err := resize(); err != nil {
			return err
		}
		if err := attachment.SendFocus(ctx, true); err != nil {
			return err
		}
		return paint()
	}
	if err = resume(); err != nil {
		return err
	}
	var edit foregroundEdit
	for {
		if edit != nil {
			if err = attachment.SendFocus(ctx, false); err != nil {
				return err
			}
			o, cleanup, message, err = edit.run(ctx, input, output, cleanup)
			edit = nil
			if o == nil {
				return err
			}
			if err = resume(); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-attachment.Done():
			if ctx.Err() != nil {
				return nil
			}
			return attachment.Err()
		case err := <-o.errors:
			if ctx.Err() != nil {
				return nil
			}
			return err
		case <-o.winch:
			if err = resize(); err != nil {
				return err
			}
			if err = paint(); err != nil {
				return err
			}
		case snapshot, ok := <-attachment.Snapshots():
			if !ok {
				if ctx.Err() != nil {
					return nil
				}
				return attachment.Err()
			}
			latest = &snapshot
			if err = paint(); err != nil {
				return err
			}
		case <-o.selectionTick():
			if o.scrollSelection(dir) {
				if err = paint(); err != nil {
					return err
				}
			}
		case event := <-o.events:
			previous := message
			switch event.(type) {
			case uv.MouseClickEvent, uv.KeyPressEvent, uv.PasteEvent:
				message = ""
			}
			if ref := o.clickedLink(event); ref != "" {
				if webTarget(ref) {
					message = o.openWeb(ref)
				} else {
					edit, message = files.prepare(ctx, ref)
					if edit != nil {
						continue
					}
				}
			}
			repaint, notice := o.selectionEvent(event)
			if _, failed := event.(browserFailed); failed {
				message = notice
			}
			if repaint || message != previous {
				if err = paint(); err != nil {
					return err
				}
			}
			switch event := event.(type) {
			case uv.FocusEvent:
				if err = attachment.SendFocus(ctx, true); err != nil {
					return err
				}
			case uv.BlurEvent:
				if err = attachment.SendFocus(ctx, false); err != nil {
					return err
				}
			case uv.KeyPressEvent:
				if detachKey(event) {
					return nil
				}
				if readOnly || latest != nil && latest.Info.State == "exited" {
					continue
				}
				key := event.Key()
				if err = attachment.SendInput(ctx, &key, "", false); err != nil {
					return err
				}
			case uv.PasteEvent:
				if readOnly || latest != nil && latest.Info.State == "exited" {
					continue
				}
				if err = attachment.SendInput(ctx, nil, event.Content, true); err != nil {
					return err
				}
			case uv.MouseWheelEvent:
				if readOnly || latest == nil || latest.Info.State != "running" || latest.Screen.Geometry < desiredGeometry ||
					event.X < 0 || event.Y < 0 || event.X >= min(width, latest.Screen.Columns) || event.Y >= min(height, latest.Screen.Height) {
					continue
				}
				if err = attachment.SendWheel(ctx, event); err != nil {
					var coded *command.Error
					if !errors.As(err, &coded) || coded.Code != "terminal_exited" {
						return err
					}
				}
			}
		}
	}
}

func detachKey(event uv.KeyPressEvent) bool {
	return event.Mod&uv.ModAlt != 0 && event.Mod&^(uv.ModAlt|uv.ModShift) == 0 && (event.Code == 'q' || event.Code == 'Q')
}

func paintCells(screen uv.Screen, frame terminal.Screen, left, top, width, height int) {
	// UV copies each value; reuse storage instead of allocating per cell.
	var out uv.Cell
	for y := 0; y < height; y++ {
		covered := 0
		for x := 0; x < width; x++ {
			if x < covered {
				continue // SetCell already installed this wide continuation.
			}
			out = uv.EmptyCell
			if y >= frame.Height || x >= frame.Columns {
				screen.SetCell(left+x, top+y, &out)
				continue
			}
			cell := frame.Cells[y*frame.Columns+x]
			if cell.Width < 1 || cell.Width > 2 || cell.Width > width-x {
				screen.SetCell(left+x, top+y, &out)
				continue
			}
			content := cell.Text
			// A wire cell is one grapheme, never an arbitrary string that can
			// print across the next cell/pane even after controls are removed.
			if !(len(content) == 1 && content[0] >= 0x20 && content[0] < 0x7f && cell.Width == 1) {
				content = strings.Map(func(r rune) rune {
					if unicode.IsControl(r) {
						return -1
					}
					return r
				}, content)
				cluster, width := ansi.FirstGraphemeCluster(content, ansi.GraphemeWidth)
				if len(cluster) != len(content) || width != cell.Width {
					screen.SetCell(left+x, top+y, &out)
					continue
				}
			}
			out = uv.Cell{Content: content, Width: cell.Width, Style: cell.LiveStyle()}
			screen.SetCell(left+x, top+y, &out)
			covered = x + cell.Width
		}
	}
}

func paintScreen(screen uv.Screen, frame terminal.Screen, width, height int) {
	paintCells(screen, frame, 0, 0, width, height)
	if terminalScreen, ok := screen.(*uv.TerminalScreen); ok {
		if frame.CursorHidden || frame.CursorX < 0 || frame.CursorY < 0 || frame.CursorX >= width || frame.CursorY >= height {
			hideCursor(terminalScreen)
		} else {
			showCursor(terminalScreen, frame.CursorX, frame.CursorY, uv.CursorShape(frame.CursorShape), frame.CursorBlink)
		}
	}
}
