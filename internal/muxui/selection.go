package muxui

import (
	"slices"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
)

// Capture the displayed cells on press. The host can keep streaming output
// without moving the text under the pointer, including in a scrolled pane.
type mouseSelection struct {
	area        uv.Rectangle
	cells       []uv.Cell
	anchor, end int
}

func (s *mouseSelection) index(m uv.Mouse) int {
	x := max(0, min(s.area.Dx()-1, m.X-s.area.Min.X))
	y := max(0, min(s.area.Dy()-1, m.Y-s.area.Min.Y))
	return y*s.area.Dx() + x
}

func (s *mouseSelection) bounds() (int, int) {
	first, last := min(s.anchor, s.end), max(s.anchor, s.end)
	// A selection starting on a wide grapheme's trailing cell includes
	// its lead cell. The trailing cell itself contributes no text.
	if first%s.area.Dx() > 0 && s.cells[first].Width == 0 {
		first--
	}
	return first, last
}

func (s *mouseSelection) text() string {
	first, last := s.bounds()
	width := s.area.Dx()
	var out strings.Builder
	for start := first; start <= last; {
		end := min(last+1, (start/width+1)*width)
		if start > first {
			out.WriteByte('\n')
		}
		line := uv.Line(s.cells[start:end])
		out.WriteString(strings.TrimRight(line.String(), " "))
		start = end
	}
	return out.String()
}

func (o *outer) paintSelection() {
	s := o.drag
	if s == nil {
		return
	}
	if !slices.Contains(o.selectable, s.area) {
		o.drag = nil
		return
	}
	first, last := s.bounds()
	width := s.area.Dx()
	var cell uv.Cell
	for i := range s.cells {
		cell = s.cells[i]
		if cell.Width == 0 {
			continue
		}
		if s.anchor != s.end && i >= first && i <= last {
			cell.Style.Attrs ^= uv.AttrReverse
		}
		o.screen.SetCell(s.area.Min.X+i%width, s.area.Min.Y+i/width, &cell)
	}
	x, y := o.screen.CursorPosition()
	if uv.Pos(x, y).In(s.area) {
		hideCursor(o.screen)
	}
}

func (o *outer) startSelection(m uv.Mouse) *mouseSelection {
	if m.Button != uv.MouseLeft || m.Mod != 0 {
		return nil
	}
	for _, area := range o.selectable {
		if !uv.Pos(m.X, m.Y).In(area) || !area.In(o.screen.Bounds()) {
			continue
		}
		s := &mouseSelection{area: area, cells: make([]uv.Cell, 0, area.Dx()*area.Dy())}
		for y := area.Min.Y; y < area.Max.Y; y++ {
			for x := area.Min.X; x < area.Max.X; x++ {
				s.cells = append(s.cells, *o.screen.CellAt(x, y))
			}
		}
		s.anchor = s.index(m)
		s.end = s.anchor
		return s
	}
	return nil
}

// selectionEvent observes outer input only. Keys, paste and the wheel still
// follow their normal routing after cancelling an interrupted gesture.
func (o *outer) selectionEvent(event uv.Event) (repaint bool, message string) {
	switch e := event.(type) {
	case uv.MouseClickEvent:
		repaint = o.drag != nil
		o.drag = o.startSelection(e.Mouse())
	case uv.MouseMotionEvent:
		if s := o.drag; s != nil && e.Button == uv.MouseLeft {
			end := s.index(e.Mouse())
			repaint = s.end != end
			s.end = end
		}
	case uv.MouseReleaseEvent:
		s := o.drag
		o.drag = nil
		if s == nil {
			break
		}
		repaint = true
		s.end = s.index(e.Mouse())
		if s.anchor == s.end || (e.Button != uv.MouseLeft && e.Button != uv.MouseNone) {
			break
		}
		text := s.text()
		if strings.TrimSpace(text) == "" {
			break
		}
		if err := copyClipboard(o.output, text); err != nil {
			return true, err.Error()
		}
		message = "Copy sent to terminal clipboard"
	case uv.BlurEvent, uv.KeyPressEvent, uv.PasteEvent, uv.MouseWheelEvent:
		repaint = o.drag != nil
		o.drag = nil
	}
	return repaint, message
}
