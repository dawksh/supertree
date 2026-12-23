package terminal

import (
	"strings"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"
)

// History is a frozen read with optional style spans in display columns.
// It neither acquires a writer nor changes the live screen.
type History struct {
	HostEpoch        string          `json:"host_epoch"`
	TerminalID       string          `json:"terminal_id"`
	Generation       int64           `json:"generation"`
	Sequence         uint64          `json:"sequence"`
	Columns          int             `json:"columns"`
	AltScreen        bool            `json:"alt_screen"`
	Omitted          int             `json:"omitted"`
	Lines            []string        `json:"lines"`
	Styles           [][]HistorySpan `json:"styles,omitempty"`
	ScrollbackPushed uint64          `json:"scrollback_pushed,omitempty"`
	Links            []Hyperlink     `json:"links,omitempty"`
}

// HistorySpan is a half-open range that can extend beyond the trimmed text, for example when
// a program paints the background of an entire prompt row.
type HistorySpan struct {
	Start int  `json:"x"`
	End   int  `json:"end"`
	Style Cell `json:"style"`
}

const MaxHistoryBytes = 1 << 20

func historyLine(width int, cellAt func(int) *uv.Cell) string {
	var b strings.Builder
	for x := 0; x < width; x++ {
		c := cellAt(x)
		if c == nil || c.IsZero() {
			b.WriteByte(' ')
		} else if c.Width > 0 {
			b.WriteString(strings.Map(func(r rune) rune {
				if unicode.IsControl(r) {
					return -1
				}
				return r
			}, c.Content))
			x += c.Width - 1
		}
	}
	return strings.TrimRight(b.String(), " ")
}

// Allow 6 MiB for worst-case JSON text escaping and less than 2 MiB
// for spans (under 200 bytes each). Preserve all text if styles run out.
const maxHistorySpans = 8192

func historyStyles(width int, cellAt func(int) *uv.Cell, budget *int) []HistorySpan {
	var spans []HistorySpan
	var previous uv.Style
	for x := 0; x < width; {
		c := cellAt(x)
		if c == nil || c.Width < 1 || c.Style.IsZero() {
			x++
			continue
		}
		end := x + c.Width
		if n := len(spans); n > 0 && spans[n-1].End == x && previous == c.Style {
			spans[n-1].End = end
		} else {
			if *budget == 0 {
				return nil
			}
			*budget--
			previous = c.Style
			spans = append(spans, HistorySpan{Start: x, End: end, Style: encodeStyle(previous, true)})
		}
		x = end
	}
	return spans
}

func (p *process) history(info Info, styled bool) (History, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.disposed {
		return History{}, failure("stale_generation", "terminal was replaced")
	}
	h := History{HostEpoch: info.HostEpoch, TerminalID: info.TerminalID, Generation: info.Generation, Sequence: p.sequence, Columns: p.vt.Width(), AltScreen: p.vt.IsAltScreen()}
	back := p.vt.ScrollbackLen()
	// Alternate screens have their own visible content, never the primary
	// screen's unrelated shell history.
	if h.AltScreen {
		back = 0
	}
	h.Lines = make([]string, back+p.vt.Height())
	if styled {
		h.Styles = make([][]HistorySpan, len(h.Lines))
		h.ScrollbackPushed = p.vt.Scrollback().Pushed()
	}
	budget, spans := MaxHistoryBytes, maxHistorySpans
	var links linkSpans
	for y := len(h.Lines) - 1; y >= 0; y-- {
		width := h.Columns
		cellAt := func(x int) *uv.Cell { return p.vt.CellAt(x, y-back) }
		if y < back {
			cells := p.vt.Scrollback().Line(y)
			width, cellAt = len(cells), cells.At
		}
		line := historyLine(width, cellAt)
		if len(line) > budget {
			h.Omitted = y + 1
			h.Lines = h.Lines[y+1:]
			if styled {
				h.Styles = h.Styles[y+1:]
			}
			break
		}
		if styled && spans > 0 {
			h.Styles[y] = historyStyles(width, cellAt, &spans)
		}
		if len(p.links.targets) != 0 {
			for x := range width {
				if c := cellAt(x); c != nil && c.Link.URL != "" {
					links.add(y, x, c.Width, p.links.targets[c.Link.URL])
				}
			}
		}
		h.Lines[y] = line
		budget -= len(line)
	}
	h.Links = links.spans
	for i := range h.Links {
		h.Links[i].Row -= h.Omitted
	}
	return h, nil
}
