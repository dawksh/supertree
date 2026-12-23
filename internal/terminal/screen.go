package terminal

import (
	"image/color"
	"strings"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

type Cell struct {
	Text           string      `json:"t,omitempty"`
	Width          int         `json:"w,omitempty"`
	FG             *color.RGBA `json:"f,omitempty"`
	BG             *color.RGBA `json:"b,omitempty"`
	UnderlineColor *color.RGBA `json:"uc,omitempty"`
	Attrs          uint8       `json:"a,omitempty"`
	Underline      uint8       `json:"u,omitempty"`
	// Palette references are one-based so zero can be omitted. Preserve
	// basic SGR colours separately from explicit 256-colour indices.
	FGIndex        uint16 `json:"fi,omitempty"`
	BGIndex        uint16 `json:"bi,omitempty"`
	UnderlineIndex uint16 `json:"ui,omitempty"`
}

// CellRun compresses repeated cells in an independently complete screen chunk.
// It is sent only after the attachment negotiates screen-runs-v1.
type CellRun struct {
	Count int  `json:"n"`
	Cell  Cell `json:"c"`
}

type Screen struct {
	ScrollbackPushed  uint64    `json:"scrollback_pushed,omitempty"`
	Binding           int64     `json:"binding,omitempty"`
	HostEpoch         string    `json:"host_epoch"`
	TerminalID        string    `json:"terminal_id"`
	Generation        int64     `json:"generation"`
	Sequence          uint64    `json:"sequence"`
	Geometry          uint64    `json:"geometry"`
	Columns           int       `json:"columns"`
	Height            int       `json:"height"`
	Row               int       `json:"row"`
	Rows              int       `json:"rows"`
	Cells             []Cell    `json:"cells"`
	Runs              []CellRun `json:"runs,omitempty"`
	CursorX           int       `json:"cursor_x"`
	CursorY           int       `json:"cursor_y"`
	CursorHidden      bool      `json:"cursor_hidden"`
	CursorShape       int       `json:"cursor_shape"`
	CursorBlink       bool      `json:"cursor_blink"`
	AltScreen         bool      `json:"alt_screen"`
	MouseTracking     bool      `json:"mouse_tracking,omitempty"`
	OutputBytes       uint64    `json:"output_bytes"`
	GraphemeOverflows uint64    `json:"grapheme_overflows"`
	InputError        string    `json:"input_error,omitempty"`

	Links []Hyperlink `json:"links,omitempty"`
}

const (
	firstBasicColor = 1 + 256
	lastBasicColor  = firstBasicColor + 15
)

// Store true colours in frame-owned arrays. A plane is allocated only
// when a cell needs RGB, never for default or negotiated palette colours.
type colorPlane []color.RGBA

func (plane *colorPlane) put(i, size int, c color.Color, styled bool) (*color.RGBA, uint16) {
	if styled {
		switch v := c.(type) {
		case ansi.IndexedColor:
			return nil, uint16(v) + 1
		case ansi.BasicColor:
			return nil, uint16(v) + firstBasicColor
		}
	}
	if c == nil {
		return nil, 0
	}
	if *plane == nil {
		*plane = make(colorPlane, size)
	}
	r, g, b, a := c.RGBA()
	value := &(*plane)[i]
	*value = color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), uint8(a >> 8)}
	return value, 0
}

func decodeColor(rgb *color.RGBA, index uint16, live bool) color.Color {
	switch {
	case index >= 1 && index < firstBasicColor:
		return ansi.IndexedColor(index - 1)
	case index >= firstBasicColor && index <= lastBasicColor:
		return ansi.BasicColor(index - firstBasicColor)
	case rgb != nil && live:
		return rgb
	case rgb != nil:
		return *rgb
	}
	return nil
}

type styleEncoder struct {
	fg, bg, underline colorPlane
	size              int
	styled            bool
}

func encodeStyle(s uv.Style, styled bool) Cell {
	// A history span owns its own colours independently of live frames.
	encoder := styleEncoder{size: 1, styled: styled}
	return encoder.cell(0, s)
}

func (e *styleEncoder) cell(i int, s uv.Style) Cell {
	c := Cell{Attrs: s.Attrs, Underline: uint8(s.Underline)}
	c.FG, c.FGIndex = e.fg.put(i, e.size, s.Fg, e.styled)
	c.BG, c.BGIndex = e.bg.put(i, e.size, s.Bg, e.styled)
	c.UnderlineColor, c.UnderlineIndex = e.underline.put(i, e.size, s.UnderlineColor, e.styled)
	return c
}

func (c Cell) Style() uv.Style { return c.style(false) }

// LiveStyle borrows immutable RGB pointers to avoid boxing a colour per
// painted cell. History uses Style so equal spans compare by colour value.
func (c Cell) LiveStyle() uv.Style { return c.style(true) }

func (c Cell) style(live bool) uv.Style {
	return uv.Style{
		Attrs:          c.Attrs,
		Underline:      uv.Underline(c.Underline),
		Fg:             decodeColor(c.FG, c.FGIndex, live),
		Bg:             decodeColor(c.BG, c.BGIndex, live),
		UnderlineColor: decodeColor(c.UnderlineColor, c.UnderlineIndex, live),
	}
}

func (p *process) screen(info Info, row, rows int) (Screen, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if rows == 0 {
		rows = 16
	}
	if rows > 16 {
		return Screen{}, failure("invalid_arguments", "screen inspection accepts at most 16 rows")
	}
	return p.screenLocked(info, row, rows, MaxColumns, false)
}
func (p *process) screenLocked(info Info, row, rows, columns int, styled bool) (Screen, error) {
	if row < 0 || row >= p.vt.Height() || rows < 1 || rows > MaxRows {
		return Screen{}, failure("invalid_arguments", "screen inspection accepts 1..16 rows at a valid offset")
	}
	rows = min(rows, p.vt.Height()-row)
	f := Screen{HostEpoch: info.HostEpoch, TerminalID: info.TerminalID, Generation: info.Generation, Sequence: p.sequence, Geometry: p.geometry, Columns: min(p.vt.Width(), columns), Height: p.vt.Height(), Row: row, Rows: rows, CursorX: p.vt.CursorPosition().X, CursorY: p.vt.CursorPosition().Y, CursorHidden: p.vt.CursorHidden(), AltScreen: p.vt.IsAltScreen(), OutputBytes: p.bytes.Load(), GraphemeOverflows: p.vt.GraphemeOverflowCount(), InputError: p.inputError}
	if styled {
		f.ScrollbackPushed = p.vt.Scrollback().Pushed()
	}
	shape, blink := p.vt.CursorStyle()
	f.CursorShape, f.CursorBlink = int(shape), blink
	f.MouseTracking = p.vt.MouseTracking()
	f.Cells = make([]Cell, f.Columns*rows)
	var links linkSpans
	encoder := styleEncoder{size: len(f.Cells), styled: styled}
	for y := row; y < row+rows; y++ {
		for x := 0; x < f.Columns; x++ {
			if c := p.vt.CellAt(x, y); c != nil && c.Width <= f.Columns-x {
				text := strings.Map(func(r rune) rune {
					if unicode.IsControl(r) {
						return -1
					}
					return r
				}, c.Content)
				i := (y-row)*f.Columns + x
				cell := encoder.cell(i, c.Style)
				cell.Text, cell.Width = text, c.Width
				f.Cells[i] = cell
				if c.Link.URL != "" {
					links.add(y, x, c.Width, p.links.targets[c.Link.URL])
				}
			}
		}
	}
	f.Links = links.spans
	return f, nil
}
