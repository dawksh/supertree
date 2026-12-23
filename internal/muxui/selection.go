package muxui

import (
	"slices"
	"strings"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/terminal"
)

// A source describes the last painted viewport. A scrolled pane or
// copy view already owns the frozen history above its first visible row.
type selectionSource struct {
	pane      *livePane
	area      uv.Rectangle
	frame     *terminal.Screen
	history   *terminal.History
	directory string
	top, left int
}

func (src selectionSource) samePane(other selectionSource) bool {
	a, b := src.frame, other.frame
	if src.area != other.area || src.pane != other.pane {
		return false
	}
	if a == nil || b == nil {
		return a == b && src.history == other.history
	}
	return a.HostEpoch == b.HostEpoch && a.TerminalID == b.TerminalID &&
		a.Generation == b.Generation && a.Geometry == b.Geometry && a.AltScreen == b.AltScreen
}

// Freeze the displayed cells on press. Earlier rows are materialized only
// as the pointer reaches them. Indices remain absolute across edge ticks.
type mouseSelection struct {
	selectionSource
	rows        []uv.Line
	anchor, end int
	direction   int
	tick        <-chan time.Time
	loading     bool
	moved       bool
	mod         uv.KeyMod
}

type selectionHistory struct {
	drag    *mouseSelection
	history *terminal.History
}

func (o *outer) selectionTick() <-chan time.Time {
	if o.drag == nil {
		return nil
	}
	return o.drag.tick
}

func (s *mouseSelection) setHistory(h *terminal.History, top int) {
	s.history = h
	if top <= 0 || top > len(h.Lines) || top > terminal.ScrollbackLines+terminal.MaxRows {
		return
	}
	s.top = top
	s.rows = append(make([]uv.Line, top, top+len(s.rows)), s.rows...)
	s.anchor += top * s.area.Dx()
	s.end += top * s.area.Dx()
}

func (s *mouseSelection) edge(m uv.Mouse) {
	direction := 0
	switch {
	case m.Y <= s.area.Min.Y && (s.top > 0 || s.history == nil && s.frame != nil && !s.frame.AltScreen):
		direction = -1
	case m.Y >= s.area.Max.Y-1 && s.top+s.area.Dy() < len(s.rows):
		direction = 1
	}
	if s.direction != direction {
		s.direction = direction
		s.tick = nil
		if direction != 0 && !s.loading {
			s.tick = time.After(150 * time.Millisecond)
		}
	}
}

// A held pointer stops generating motion events. Keep ticking until it
// leaves the edge, reaches the end, or the gesture is cancelled.
func (o *outer) scrollSelection(dir string) bool {
	s := o.drag
	s.tick = nil
	if s.history == nil {
		f := s.frame
		s.loading = true
		go func() {
			h, err := readHistory(o.ctx, dir, f.HostEpoch, terminal.Target{TerminalID: f.TerminalID, Generation: f.Generation})
			if err != nil {
				h = nil
			}
			select {
			case o.events <- selectionHistory{s, h}:
			case <-o.ctx.Done():
			}
		}()
		return false
	}
	return s.advance()
}

func (s *mouseSelection) advance() bool {
	top := s.top + s.direction
	if s.direction == 0 || top < 0 || top+s.area.Dy() > len(s.rows) {
		return false
	}
	s.top = top
	s.end += s.direction * s.area.Dx()
	if s.rows[top] == nil {
		s.rows[top] = make(uv.Line, s.area.Dx())
		historyRow(s.rows[top], s.history, top, s.left)
	}
	if s.direction < 0 && top > 0 || s.direction > 0 && top+s.area.Dy() < len(s.rows) {
		s.tick = time.After(65 * time.Millisecond)
	}
	return true
}

func (s *mouseSelection) index(m uv.Mouse) int {
	x := max(0, min(s.area.Dx()-1, m.X-s.area.Min.X))
	y := max(0, min(s.area.Dy()-1, m.Y-s.area.Min.Y))
	return (s.top+y)*s.area.Dx() + x
}

func (s *mouseSelection) bounds() (int, int) {
	first, last := min(s.anchor, s.end), max(s.anchor, s.end)
	// A selection starting on a wide grapheme's trailing cell includes
	// its lead cell. The trailing cell itself contributes no text.
	width := s.area.Dx()
	if first%width > 0 && s.rows[first/width][first%width].Width == 0 {
		first--
	}
	return first, last
}

func (s *mouseSelection) text() string {
	first, last := s.bounds()
	width := s.area.Dx()
	var out strings.Builder
	for start := first; start <= last; {
		row := start / width
		end := min(last+1, (row+1)*width)
		if start > first {
			out.WriteByte('\n')
		}
		line := s.rows[row][start%width : end-row*width]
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
	if !slices.ContainsFunc(o.selectable, s.samePane) {
		o.drag = nil
		return
	}
	first, last := s.bounds()
	width := s.area.Dx()
	var cell uv.Cell
	for y, line := range s.rows[s.top : s.top+s.area.Dy()] {
		for x := range line {
			i := (s.top+y)*width + x
			cell = line[x]
			if cell.Width == 0 {
				continue
			}
			if s.anchor != s.end && i >= first && i <= last {
				cell.Style.Attrs ^= uv.AttrReverse
			}
			o.screen.SetCell(s.area.Min.X+x, s.area.Min.Y+y, &cell)
		}
	}
	x, y := o.screen.CursorPosition()
	if uv.Pos(x, y).In(s.area) {
		hideCursor(o.screen)
	}
}

func (o *outer) startSelection(m uv.Mouse) *mouseSelection {
	if m.Button != uv.MouseLeft || (m.Mod != 0 && m.Mod != uv.ModCtrl && m.Mod != uv.ModSuper) {
		return nil
	}
	for _, src := range o.selectable {
		area := src.area
		if !uv.Pos(m.X, m.Y).In(area) || !area.In(o.screen.Bounds()) {
			continue
		}
		s := &mouseSelection{selectionSource: src, rows: make([]uv.Line, area.Dy()), mod: m.Mod}
		s.top = 0
		for y := range s.rows {
			line := make(uv.Line, area.Dx())
			for x := range line {
				line[x] = *o.screen.CellAt(area.Min.X+x, area.Min.Y+y)
			}
			s.rows[y] = line
		}
		s.anchor = s.index(m)
		s.end = s.anchor
		if src.history != nil {
			s.setHistory(src.history, src.top)
		}
		return s
	}
	return nil
}

// selectionEvent observes outer input only. Keys, paste and the wheel still
// follow their normal routing after cancelling an interrupted gesture.
func (o *outer) selectionEvent(event uv.Event) (repaint bool, message string) {
	switch e := event.(type) {
	case browserFailed:
		return true, "Could not open the browser · use your terminal’s link shortcut"
	case uv.MouseClickEvent:
		repaint = o.drag != nil
		o.drag = o.startSelection(e.Mouse())
	case uv.MouseMotionEvent:
		if s := o.drag; s != nil && e.Button == uv.MouseLeft {
			s.moved = true
			if s.mod != 0 {
				o.drag = nil
				return true, ""
			}
			end := s.index(e.Mouse())
			repaint = s.end != end
			s.end = end
			s.edge(e.Mouse())
		}
	case selectionHistory:
		s, h := o.drag, e.history
		if s == nil || s != e.drag {
			break
		}
		// New output can have pushed part of the frozen screen into
		// scrollback since the press. Skip those rows to avoid duplicates.
		s.loading = false
		f := s.frame
		if h == nil || h.AltScreen || h.Columns != f.Columns || h.ScrollbackPushed < f.ScrollbackPushed {
			break
		}
		if h.Styles == nil && h.Sequence != f.Sequence {
			// An older host has no counter to align a different snapshot.
			break
		}
		pushed := h.ScrollbackPushed - f.ScrollbackPushed
		if pushed > uint64(len(h.Lines)) {
			break
		}
		s.setHistory(h, len(h.Lines)-f.Height-int(pushed))
		repaint = s.advance()
	case uv.MouseReleaseEvent:
		s := o.drag
		o.drag = nil
		if s == nil {
			break
		}
		repaint = true
		s.end = s.index(e.Mouse())
		if s.mod != 0 || s.anchor == s.end || (e.Button != uv.MouseLeft && e.Button != uv.MouseNone) {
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
