package muxui

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/terminal"
)

func (src selectionSource) links() []terminal.Hyperlink {
	if src.history != nil {
		return src.history.Links
	}
	if src.frame != nil {
		return src.frame.Links
	}
	return nil
}

// Mark only the content of this viewport. The outer terminal gets fresh OSC 8
// web links for its normal link gesture, including over SSH. File references
// stay inside Supertree so they always use the configured editor.
func (src selectionSource) paintLinks(screen uv.Screen) {
	area := src.area
	if area.Empty() || !area.In(screen.Bounds()) {
		return
	}
	width := area.Dx()
	at := func(i int) *uv.Cell {
		return screen.CellAt(area.Min.X+i%width, area.Min.Y+i/width)
	}
	var out uv.Cell
	mark := func(i int, target string) {
		out = *at(i)
		if out.Width == 0 {
			return
		}
		out.Link = uv.Link{}
		if !fileURL(target) {
			out.Link.URL = target
		}
		if out.Style.Underline == 0 {
			out.Style.Underline = uv.UnderlineSingle
		}
		screen.SetCell(area.Min.X+i%width, area.Min.Y+i/width, &out)
	}
	markVisibleLinks(width, area.Dy(), at, mark)
	for _, span := range src.links() {
		row := span.Row - src.top
		if row < 0 || row >= area.Dy() || !terminal.ValidLinkURL(span.URL) {
			continue
		}
		for x := max(0, span.Start-src.left); x < min(width, span.End-src.left); x++ {
			mark(row*width+x, span.URL)
		}
	}
}

func linkDelimiter(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("<>\"'`|“”‘’", r)
}

// Plain URLs and file locations can cross styles and wrap onto another row.
// Scan in pane order, never across a divider or through the workspace chrome.
func markVisibleLinks(width, height int, at func(int) *uv.Cell, mark func(int, string)) {
	n := width * height
	prefix := func(i int, want string) bool {
		if i+len(want) > n {
			return false
		}
		for j := range len(want) {
			s := at(i + j).Content
			if !strings.EqualFold(s, want[j:j+1]) {
				return false
			}
		}
		return true
	}
	// Do not rescan a rejected token for every colon in a timestamp or log.
	scanned := 0
	for i := 0; i < n; i++ {
		start := i
		var scheme string
		switch at(i).Content {
		case "h", "H":
			if !prefix(i, "https://") && !prefix(i, "http://") {
				continue
			}
		case "w", "W":
			if !prefix(i, "www.") {
				continue
			}
			scheme = "https://"
		case "f", "F":
			if !prefix(i, "file://") {
				continue
			}
		case "l", "L", "1", "[":
			if !prefix(i, "localhost:") && !prefix(i, "127.0.0.1:") && !prefix(i, "[::1]:") {
				continue
			}
			scheme = "http://"
		case ":", "#":
			// A line suffix is a useful hint even if the file was printed
			// before the client attached. Leave ambiguous words unstyled.
			next := i + 1
			if at(i).Content == "#" {
				if !prefix(next, "L") {
					continue
				}
				next++
			}
			if next >= n || at(next).Content < "0" || at(next).Content > "9" {
				continue
			}
			for start > scanned && i-start < terminal.MaxURLBytes {
				r, _ := utf8.DecodeRuneInString(at(start - 1).Content)
				if linkDelimiter(r) || strings.ContainsRune("(@", r) {
					break
				}
				start--
			}
			if start == i {
				continue
			}
		default:
			continue
		}
		if start == i && i%width > 0 {
			prev, _ := utf8.DecodeRuneInString(at(i - 1).Content)
			if unicode.IsLetter(prev) || unicode.IsDigit(prev) || strings.ContainsRune("/_.@-", prev) {
				continue
			}
		}
		diagnostic := start < i
		var token strings.Builder
		for scanned = start; scanned < n; scanned++ {
			c := at(scanned)
			if c.Width == 0 {
				continue
			}
			r, _ := utf8.DecodeRuneInString(c.Content)
			if linkDelimiter(r) {
				break
			}
			if scanned > i && scanned%width == 0 && (prefix(scanned, "https://") || prefix(scanned, "http://")) {
				break
			}
			if token.Len() <= terminal.MaxURLBytes {
				token.WriteString(c.Content)
			}
		}
		i = scanned - 1
		if token.Len() > terminal.MaxURLBytes {
			continue
		}
		raw := trimLinkPunctuation(token.String())
		target := scheme + raw
		if diagnostic {
			if !strings.ContainsAny(raw, "./") {
				continue
			}
			loc, ok := parseFileLocation(raw)
			if !ok || !loc.diagnostic() {
				continue
			}
			target = ""
		} else if !terminal.ValidLinkURL(target) {
			continue
		}
		for j, remaining := start, len(raw); remaining > 0 && j < scanned; j++ {
			c := at(j)
			if c.Width > 0 {
				mark(j, target)
				remaining -= len(c.Content)
			}
		}
	}
}

// Preserve balanced brackets in paths, query strings and IPv6 addresses.
func trimLinkPunctuation(s string) string {
	s = strings.TrimRight(s, ".,;:!?")
	if len(s) == 0 || !strings.ContainsRune(")]}", rune(s[len(s)-1])) {
		return s
	}
	var balance [3]int
	for i := range balance {
		balance[i] = strings.Count(s, ")]}"[i:i+1]) - strings.Count(s, "([{"[i:i+1])
	}
	for len(s) > 0 {
		i := strings.IndexByte(")]}", s[len(s)-1])
		if i < 0 || balance[i] <= 0 {
			return s
		}
		balance[i]--
		s = strings.TrimRight(s[:len(s)-1], ".,;:!?")
	}
	return s
}

// The pressed frame is frozen by the selection code. A drag, even one
// returning to the same cell, must never follow a link.
func (o *outer) clickedLink(event uv.Event) string {
	e, ok := event.(uv.MouseReleaseEvent)
	s := o.drag
	if !ok || s == nil || s.moved || e.Mod != s.mod || (e.Button != uv.MouseLeft && e.Button != uv.MouseNone) ||
		!uv.Pos(e.X, e.Y).In(s.area) || s.index(e.Mouse()) != s.anchor || !slices.ContainsFunc(o.selectable, s.samePane) {
		return ""
	}
	row, x := s.anchor/s.area.Dx(), s.anchor%s.area.Dx()
	if x > 0 && s.rows[row][x].Width == 0 {
		x--
	}
	for _, span := range s.links() {
		if row == span.Row && x+s.left >= span.Start && x+s.left < span.End {
			// Some tools link only the path and print :line:column on the
			// label. An explicit position on the URI always takes priority.
			if fileURL(span.URL) && !strings.Contains(span.URL, "#") && !sourceSuffix.MatchString(span.URL) {
				return span.URL + sourceSuffix.FindString(fileReferenceAt(s.rows, row, x))
			}
			return span.URL
		}
	}
	if target := s.rows[row][x].Link.URL; target != "" {
		return target
	}
	return fileReferenceAt(s.rows, row, x)
}
