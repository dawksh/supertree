package muxui

import (
	"encoding/base64"
	"fmt"
	"io"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/terminal"
)

type copyPoint struct{ row, col int }
type copyView struct {
	history   *terminal.History
	label     string
	cursor    copyPoint
	anchor    *copyPoint
	top, left int
	message   string
}
type copyReply struct {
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
	v := &copyView{label: u.programLabel(p.target.TerminalID)}
	target, epoch, dir, ctx := p.target, s.Info.HostEpoch, u.hostDir, u.ctx
	select {
	case u.requests <- func() workspaceReply {
		r, err := terminal.Call(ctx, dir, terminal.Request{Op: "history", Epoch: epoch, Target: &target})
		if err == nil && (r.History == nil || r.History.HostEpoch != epoch || r.History.TerminalID != target.TerminalID || r.History.Generation != target.Generation) {
			err = fmt.Errorf("history identity differs; return to live view and retry")
		}
		return workspaceReply{copy: &copyReply{view: v, history: r.History, err: err}}
	}:
		u.copy = v
		u.menu = nil
		u.message = ""
	default:
		u.message = "Request pending; try again"
	}
}

func (v *copyView) loaded(h *terminal.History) {
	v.history = h
	v.cursor.row = max(0, len(h.Lines)-1)
	for v.cursor.row > 0 && h.Lines[v.cursor.row] == "" {
		v.cursor.row--
	}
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

func (u *workspaceUI) paintCopy(screen uv.Screen) {
	v := u.copy
	fillChrome(screen, buffer.Rect{Width: u.width, Height: u.height}, u.style("text"))
	label := "Scroll / copy · " + v.label + " · frozen"
	if v.history != nil && v.history.Omitted > 0 {
		label += " · older rows omitted"
	}
	u.chrome(screen, 0, 0, u.width, label, "active")
	hint := "↑↓←→ move · PgUp/Dn · Space select · y copy · Esc live"
	if v.message != "" {
		hint = v.message
	}
	u.chrome(screen, 0, u.height-1, u.width, hint, "surface")
	_ = u.outer.screen.HideCursor()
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
	for row := v.top; row < min(len(v.history.Lines), v.top+height); row++ {
		x := 0
		for col, g := range v.line(row) {
			w := ansi.StringWidth(g)
			point := copyPoint{row, col}
			style := u.style("text")
			if point == v.cursor || v.anchor != nil && !before(point, a) && !before(b, point) {
				style = u.style("selection")
			}
			if w > 0 && x >= v.left && x+w <= v.left+u.width {
				putStyledText(screen, x-v.left, row-v.top+1, w, g, style)
			}
			x += w
		}
		if row == v.cursor.row && len(v.line(row)) == 0 && u.width > 0 {
			putStyledText(screen, 0, row-v.top+1, 1, " ", u.style("selection"))
		}
	}
}
