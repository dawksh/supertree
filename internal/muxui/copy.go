package muxui

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strings"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/terminal"
)

type copyPoint struct{ row, col int }
type copyView struct {
	history        *terminal.History
	directory      string
	label          string
	cursor         copyPoint
	anchor         *copyPoint
	top, left      int
	message        string
	query          string
	searching      bool
	searchFrom     copyPoint
	searchOriginal string
	matches        []copyPoint
	matchRanges    map[int][][2]int
}
type copyReply struct {
	scroll  *paneScroll
	paneID  string
	view    *copyView
	history *terminal.History
	err     error
}

func (u *workspaceUI) startCopy() {
	p := u.panes[u.focus]
	if p == nil {
		u.message = "No terminal to inspect"
		return
	}
	s, _, err, _ := p.read()
	if err != nil || s == nil {
		u.message = "Wait for the terminal to attach"
		return
	}
	v := &copyView{label: u.programLabel(p.target.TerminalID), directory: s.Directory}
	if u.requestHistory(p, s, &copyReply{view: v}) {
		p.scroll = nil
		u.copy = v
		u.menu = nil
		u.message = ""
	} else {
		u.message = "Request pending; try again"
	}
}

func readHistory(ctx context.Context, dir, epoch string, target terminal.Target) (*terminal.History, error) {
	r, err := terminal.Call(ctx, dir, terminal.Request{Op: "history", Epoch: epoch, Target: &target, StyledCells: true, Hyperlinks: true})
	if err == nil && (r.History == nil || r.History.HostEpoch != epoch || r.History.TerminalID != target.TerminalID || r.History.Generation != target.Generation) {
		err = fmt.Errorf("history identity differs; return to live view and retry")
	}
	return r.History, err
}

func (u *workspaceUI) requestHistory(p *livePane, s *terminal.Snapshot, reply *copyReply) bool {
	target, epoch, dir, ctx := p.target, s.Info.HostEpoch, u.hostDir, u.ctx
	select {
	case u.requests <- func() workspaceReply {
		reply.history, reply.err = readHistory(ctx, dir, epoch, target)
		return workspaceReply{copy: reply}
	}:
		return true
	default:
		return false
	}
}

func (v *copyView) loaded(h *terminal.History) {
	v.history = h
	v.cursor.row = max(0, len(h.Lines)-1)
	for v.cursor.row > 0 && h.Lines[v.cursor.row] == "" {
		v.cursor.row--
	}
}

func (u *workspaceUI) scrollCopy(rows int) {
	v := u.copy
	if rows == 0 || v.searching || v.history == nil {
		return
	}
	v.cursor.row = max(0, min(len(v.history.Lines)-1, v.cursor.row+rows))
	v.cursor.col = min(v.cursor.col, max(0, len(v.line(v.cursor.row))-1))
	v.top = max(0, v.cursor.row-max(1, u.height-2)+1)
}

func copyClusters(text string) []string {
	var result []string
	for len(text) > 0 {
		g, _ := ansi.FirstGraphemeCluster(text, ansi.GraphemeWidth)
		if len(g) == 0 {
			break
		}
		result = append(result, g)
		text = text[len(g):]
	}
	return result
}
func (v *copyView) line(row int) []string {
	if v.history == nil || row < 0 || row >= len(v.history.Lines) {
		return nil
	}
	return copyClusters(v.history.Lines[row])
}
func before(a, b copyPoint) bool { return a.row < b.row || a.row == b.row && a.col < b.col }
func (v *copyView) bounds() (copyPoint, copyPoint) {
	a, b := v.cursor, v.cursor
	if v.anchor != nil {
		a = *v.anchor
	}
	if before(b, a) {
		a, b = b, a
	}
	return a, b
}
func (v *copyView) selected() string {
	if v.history == nil {
		return ""
	}
	if v.anchor == nil {
		return v.history.Lines[v.cursor.row]
	}
	a, b := v.bounds()
	var out strings.Builder
	for row := a.row; row <= b.row; row++ {
		line := v.line(row)
		lo, hi := 0, len(line)
		if row == a.row {
			lo = min(a.col, len(line))
		}
		if row == b.row {
			hi = min(b.col+1, len(line))
		}
		if row > a.row {
			out.WriteByte('\n')
		}
		out.WriteString(strings.Join(line[lo:hi], ""))
	}
	return out.String()
}

// Only an explicit copy action emits OSC 52. Child escape strings never reach
// this path; payloads are base64 and cannot terminate the owned control string.
func copyClipboard(w io.Writer, text string) error {
	if len(text) > 64<<10 {
		return fmt.Errorf("selection exceeds 64 KiB; select a smaller range")
	}
	_, err := fmt.Fprintf(w, "\x1b]52;c;%s\a", base64.StdEncoding.EncodeToString([]byte(text)))
	return err
}
func (u *workspaceUI) copyKey(k uv.Key) {
	v := u.copy
	if v.searching {
		switch {
		case k.Code == uv.KeyEscape || k.Code == 'g' && k.Mod == uv.ModCtrl:
			v.searching = false
			v.query = v.searchOriginal
			v.search()
			v.cursor = v.searchFrom
		case k.Code == uv.KeyEnter:
			v.searching = false
		case k.Code == uv.KeyBackspace:
			chars := []rune(v.query)
			if len(chars) > 0 {
				v.query = string(chars[:len(chars)-1])
				v.search()
			}
		case k.Mod == 0 || k.Mod == uv.ModShift:
			text := k.Text
			if text == "" && k.Code >= 32 && k.Code < 0x110000 {
				text = string(k.Code)
			}
			v.searchText(text)
		}
		return
	}
	// UV decodes literal uppercase letters as lowercase plus Shift, including
	// legacy terminal input. Preserve the distinct G/N copy commands.
	if k.Mod == uv.ModShift && (k.Code == 'g' || k.Code == 'n') {
		k.Code = unicode.ToUpper(k.Code)
		k.Mod = 0
	}
	if k.Code == uv.KeyEscape || k.Code == 'g' && k.Mod == uv.ModCtrl || k.Code == 'q' && k.Mod == 0 {
		u.copy = nil
		return
	}
	if v.history == nil || len(v.history.Lines) == 0 {
		return
	}
	if k.Mod != 0 {
		return
	}
	switch k.Code {
	case '/':
		v.searching, v.searchFrom = true, v.cursor
		v.searchOriginal = v.query
		v.message = ""
	case 'n', 'N':
		v.nextMatch(k.Code == 'N')
	case uv.KeyUp, 'k':
		v.cursor.row--
	case uv.KeyDown, 'j':
		v.cursor.row++
	case uv.KeyLeft, 'h':
		v.cursor.col--
	case uv.KeyRight, 'l':
		v.cursor.col++
	case uv.KeyPgUp:
		v.cursor.row -= max(1, u.height-3)
	case uv.KeyPgDown:
		v.cursor.row += max(1, u.height-3)
	case 'g':
		v.cursor.row = 0
	case 'G':
		v.cursor.row = len(v.history.Lines) - 1
	case uv.KeyHome, '0':
		v.cursor.col = 0
	case uv.KeyEnd, '$':
		v.cursor.col = max(0, len(v.line(v.cursor.row))-1)
	case ' ', 'v':
		if v.anchor == nil {
			a := v.cursor
			v.anchor = &a
		} else {
			v.anchor = nil
		}
	case 'y', uv.KeyEnter:
		text := v.selected()
		if text == "" {
			v.message = "Empty selection"
			return
		}
		if err := copyClipboard(u.outer.output, text); err != nil {
			v.message = err.Error()
			return
		}
		u.copy = nil
		u.message = "Copy sent to terminal clipboard"
		return
	}
	v.cursor.row = max(0, min(v.cursor.row, len(v.history.Lines)-1))
	v.cursor.col = max(0, min(v.cursor.col, max(0, len(v.line(v.cursor.row))-1)))
}

func (v *copyView) searchText(text string) {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
	if len(v.query)+len(text) > 256 {
		v.message = "Search is limited to 256 bytes"
		return
	}
	v.query += text
	v.search()
}
func (v *copyView) search() {
	v.matches = nil
	v.matchRanges = map[int][][2]int{}
	v.message = ""
	if v.history == nil || v.query == "" {
		v.cursor = v.searchFrom
		return
	}
	queryWidth := len(copyClusters(v.query))
	for row, line := range v.history.Lines {
		// Match only complete grapheme boundaries, so search cannot select
		// half a combining sequence or a wide continuation cell.
		clusters := copyClusters(line)
		boundaries := map[int]bool{0: true}
		offset := 0
		for _, g := range clusters {
			offset += len(g)
			boundaries[offset] = true
		}
		offset = 0
		for col, g := range clusters {
			if strings.HasPrefix(line[offset:], v.query) && boundaries[offset+len(v.query)] {
				v.matches = append(v.matches, copyPoint{row, col})
				end := col + queryWidth
				ranges := v.matchRanges[row]
				if len(ranges) > 0 && col <= ranges[len(ranges)-1][1] {
					ranges[len(ranges)-1][1] = max(ranges[len(ranges)-1][1], end)
				} else {
					ranges = append(ranges, [2]int{col, end})
				}
				v.matchRanges[row] = ranges
				if len(v.matches) == 4096 {
					break
				}
			}
			offset += len(g)
		}
		if len(v.matches) == 4096 {
			break
		}
	}
	if len(v.matches) == 0 {
		v.message = "No matches"
		return
	}
	for _, m := range v.matches {
		if !before(m, v.searchFrom) {
			v.cursor = m
			return
		}
	}
	v.cursor = v.matches[0]
}
func (v *copyView) nextMatch(reverse bool) {
	if len(v.matches) == 0 {
		v.message = "No matches"
		return
	}
	if reverse {
		for i := len(v.matches) - 1; i >= 0; i-- {
			if before(v.matches[i], v.cursor) {
				v.cursor = v.matches[i]
				return
			}
		}
		v.cursor = v.matches[len(v.matches)-1]
	} else {
		for _, m := range v.matches {
			if before(v.cursor, m) {
				v.cursor = m
				return
			}
		}
		v.cursor = v.matches[0]
	}
}

func (u *workspaceUI) paintCopy(screen uv.Screen) {
	v := u.copy
	fillChrome(screen, buffer.Rect{Width: u.width, Height: u.height}, u.style("text"))
	label := "Scroll / copy · " + v.label + " · frozen"
	if v.history != nil && v.history.Omitted > 0 {
		label += " · older rows omitted"
	}
	u.chrome(screen, 0, 0, u.width, label, "active")
	hint := "↑↓←→ · PgUp/Dn · / search · n/N next/previous · Space select · y copy · Esc live"
	if v.message != "" {
		hint = v.message
	}
	if v.searching {
		hint = fmt.Sprintf("/%s · %d matches · Enter keep · Esc back", v.query, len(v.matches))
	}
	u.chrome(screen, 0, u.height-1, u.width, hint, "surface")
	hideCursor(u.outer.screen)
	if v.history == nil {
		status := "Reading history… · Esc live"
		if v.message != "" {
			status = "History unavailable · Esc live"
		}
		u.chrome(screen, 0, 1, u.width, status, "muted")
		return
	}
	height := max(0, u.height-2)
	v.top = max(0, min(v.top, v.cursor.row))
	if v.cursor.row >= v.top+height {
		v.top = max(0, v.cursor.row-height+1)
	}
	column := ansi.StringWidth(strings.Join(v.line(v.cursor.row)[:v.cursor.col], ""))
	v.left = max(0, min(v.left, column))
	if column+2 > v.left+u.width {
		v.left = max(0, column+2-u.width)
	}
	a, b := v.bounds()
	line := make(uv.Line, u.width)
	for row := v.top; row < min(len(v.history.Lines), v.top+height); row++ {
		historyRow(line, v.history, row, v.left)
		x := -v.left
		ranges, rangeIndex := v.matchRanges[row], 0
		for col, g := range v.line(row) {
			w := ansi.StringWidth(g)
			if x >= u.width {
				break
			}
			if w < 1 || x < 0 || x+w > u.width {
				x += w
				continue
			}
			point := copyPoint{row, col}
			style := &line[x].Style
			for rangeIndex < len(ranges) && col >= ranges[rangeIndex][1] {
				rangeIndex++
			}
			if rangeIndex < len(ranges) && col >= ranges[rangeIndex][0] {
				style.Underline = uv.UnderlineSingle
			}
			if point == v.cursor || v.anchor != nil && !before(point, a) && !before(b, point) {
				*style = u.style("selection")
			}
			x += w
		}
		if row == v.cursor.row && len(v.line(row)) == 0 && u.width > 0 {
			line[0].Style = u.style("selection")
		}
		paintHistoryRow(screen, 0, row-v.top+1, line)
	}
}
