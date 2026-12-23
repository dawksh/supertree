package terminal

import (
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
)

const (
	hyperlinkCapability = "hyperlinks-v1"
	MaxURLBytes         = 4096
	maxLinkTargets      = 512
	maxLinkBytes        = 64 << 10
)

// ValidLinkURL accepts absolute web URLs and local file references. Callers
// must still resolve a file in the context of the pane that displayed it.
func ValidLinkURL(s string) bool {
	if len(s) == 0 || len(s) > MaxURLBytes || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) || r == '\\' {
			return false
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.User != nil {
		return false
	}
	if u.Scheme == "file" {
		return (u.Host == "" || strings.EqualFold(u.Host, "localhost")) && filepath.IsAbs(u.Path) &&
			!strings.HasPrefix(u.Path, "//") && u.RawQuery == "" && !u.ForceQuery &&
			utf8.ValidString(u.Path) && strings.IndexFunc(u.Path, unicode.IsControl) < 0 &&
			utf8.ValidString(u.Fragment) && strings.IndexFunc(u.Fragment, unicode.IsControl) < 0
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return false
		}
	}
	return true
}

// A cell retains only a short handle. New targets evict the oldest without
// ever redirecting an old cell to a different URL, even in scrollback.
type linkTable struct {
	next    uint64
	targets map[string]string
	handles map[string]string
}

func (t *linkTable) capture(_ []byte, uri []byte) uv.Link {
	if len(uri) > MaxURLBytes {
		return uv.Link{}
	}
	// Full-screen programs often repaint the same label on every keystroke.
	if id := t.handles[string(uri)]; id != "" {
		return uv.Link{URL: id}
	}
	target := string(uri)
	if !ValidLinkURL(target) {
		return uv.Link{}
	}
	if t.targets == nil {
		t.targets = make(map[string]string)
		t.handles = make(map[string]string)
	}
	t.next++
	if t.next > maxLinkTargets {
		expired := strconv.FormatUint(t.next-maxLinkTargets, 10)
		delete(t.handles, t.targets[expired])
		delete(t.targets, expired)
	}
	id := strconv.FormatUint(t.next, 10)
	t.targets[id], t.handles[target] = target, id
	return uv.Link{URL: id}
}

// Hyperlink covers [Start, End) terminal columns on a single zero-based row.
// Keeping spans separate from cells avoids multiplying a URL by label length.
type Hyperlink struct {
	Row   int    `json:"row"`
	Start int    `json:"start"`
	End   int    `json:"end"`
	URL   string `json:"url"`
}

type linkSpans struct {
	spans []Hyperlink
	bytes int
}

func (s *linkSpans) add(row, x, width int, target string) {
	if target == "" || width <= 0 {
		return
	}
	if n := len(s.spans); n > 0 {
		last := &s.spans[n-1]
		if last.Row == row && last.End == x && last.URL == target {
			last.End += width
			return
		}
	}
	// Include space for JSON fields. Even with 6x escaping this leaves room
	// for 6 MiB of escaped history and 8192 style spans in an 8 MiB frame.
	cost := len(target) + 64
	if s.bytes+cost <= maxLinkBytes {
		s.spans = append(s.spans, Hyperlink{row, x, x + width, target})
		s.bytes += cost
	}
}

func validLinks(links []Hyperlink, columns, rows int) bool {
	budget := maxLinkBytes
	for _, link := range links {
		budget -= len(link.URL) + 64
		if budget < 0 || link.Row < 0 || link.Row >= rows || link.Start < 0 ||
			link.Start >= link.End || link.End > columns || !ValidLinkURL(link.URL) {
			return false
		}
	}
	return true
}
