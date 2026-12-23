package muxui

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/terminal"
)

var (
	// Common diagnostic, Markdown and source-host line references.
	sourceSuffix = regexp.MustCompile(`(?i)(?::([0-9]+)(?::([0-9]+))?|#L([0-9]+)(?:C([0-9]+))?(?:-L?[0-9]+)?|\(([0-9]+),([0-9]+)\))$`)
	markdownRef  = regexp.MustCompile(`\[[^\]]+\]\(([^()]+)\)`)
	quotedRef    = regexp.MustCompile("(\x60[^\x60]+\x60|\"[^\"]+\"|'[^']+')((?::[0-9]+){1,2}|#L[0-9]+)?")
)

func fileURL(ref string) bool {
	return len(ref) >= 5 && strings.EqualFold(ref[:5], "file:")
}

// Resolve visible file names on click only. No disk probes run during paint.
// Map the pointer to a byte offset using the actual displayed graphemes.
func fileReferenceAt(rows []uv.Line, row, col int) string {
	// A path may wrap across the pane boundary. Join full rows only, never
	// cross the edge of the frozen viewport or scan an unbounded transcript.
	first, last := row, row
	width := len(rows[row])
	joins := func(y int) bool {
		return len(rows[y]) == width && len(rows[y+1]) == width &&
			rows[y][width-1].Content != " " && rows[y+1][0].Content != " "
	}
	for first > 0 && (row-first)*width < terminal.MaxURLBytes && joins(first-1) {
		first--
	}
	for last+1 < len(rows) && (last-row)*width < terminal.MaxURLBytes && joins(last) {
		last++
	}
	var b strings.Builder
	var offset int
	for y := first; y <= last; y++ {
		for x, c := range rows[y] {
			if y == row && x == col {
				offset = b.Len()
			}
			b.WriteString(c.Content)
		}
	}
	text := b.String()
	for _, match := range markdownRef.FindAllStringSubmatchIndex(text, -1) {
		if offset >= match[0] && offset < match[1] {
			return text[match[2]:match[3]]
		}
	}
	for _, match := range quotedRef.FindAllStringSubmatchIndex(text, -1) {
		if offset > match[0] && offset < match[1] {
			return text[match[2]+1:match[3]-1] + text[match[3]:match[1]]
		}
	}
	start := 0
	if n := strings.LastIndexFunc(text[:offset], linkDelimiter); n >= 0 {
		_, size := utf8.DecodeRuneInString(text[n:])
		start = n + size
	}
	end := len(text)
	if n := strings.IndexFunc(text[offset:], linkDelimiter); n >= 0 {
		end = offset + n
	}
	if start >= end {
		return ""
	}
	token := strings.TrimPrefix(text[start:end], "@")
	start = end - len(token)
	token = trimLinkPunctuation(token)
	// Strip surrounding punctuation, preserving path components such as
	// [id] and (auth) in route filenames.
	for len(token) > 1 {
		i := strings.IndexByte("([{", token[0])
		if i < 0 || token[len(token)-1] != ")]}"[i] {
			break
		}
		start++
		token = token[1 : len(token)-1]
	}
	if offset < start || offset >= start+len(token) {
		return ""
	}
	return token
}

type fileLocation struct {
	path         string
	line, column int
}

func (loc fileLocation) diagnostic() bool {
	return loc.line > 0 && strings.ContainsAny(loc.path, "./")
}

func parseFileLocation(ref string) (fileLocation, bool) {
	if ref == "" || len(ref) > terminal.MaxURLBytes || strings.IndexFunc(ref, unicode.IsControl) >= 0 {
		return fileLocation{}, false
	}
	if fileURL(ref) {
		if !terminal.ValidLinkURL(ref) {
			return fileLocation{}, false
		}
		u, _ := url.Parse(ref)
		ref = u.Path
		if u.Fragment != "" {
			ref += "#" + u.Fragment
		}
	} else if strings.Contains(ref, "://") {
		return fileLocation{}, false
	}
	loc := fileLocation{path: ref}
	if parts := sourceSuffix.FindStringSubmatch(ref); parts != nil {
		loc.path = strings.TrimSuffix(ref, parts[0])
		for i := 1; i < len(parts); i += 2 {
			if parts[i] == "" {
				continue
			}
			line, err := strconv.ParseUint(parts[i], 10, 31)
			if err != nil || line == 0 {
				return fileLocation{}, false
			}
			loc.line = int(line)
			if parts[i+1] != "" {
				column, err := strconv.ParseUint(parts[i+1], 10, 31)
				if err != nil {
					return fileLocation{}, false
				}
				loc.column = int(column)
			}
		}
	}
	return loc, loc.path != ""
}

func (loc fileLocation) resolve(root, cwd string) (fileLocation, bool) {
	path := loc.path
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return fileLocation{}, false
		}
		path = filepath.Join(home, path[2:])
	}
	if cwd == "" {
		cwd = root
	}
	for _, base := range []string{cwd, root} {
		candidate := path
		if !filepath.IsAbs(path) {
			candidate = filepath.Join(base, path)
		}
		if !filepath.IsAbs(candidate) {
			return fileLocation{}, false
		}
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			loc.path = candidate
			return loc, true
		}
		if filepath.IsAbs(path) || cwd == root {
			break
		}
	}
	return fileLocation{}, false
}

// Only numbers are formatted into an editor command. The absolute path is
// always a literal argument, even if it contains quotes or shell syntax.
func (loc fileLocation) args(executable string) []string {
	if loc.line == 0 {
		return []string{loc.path}
	}
	position := strconv.Itoa(loc.line)
	if loc.column != 0 {
		position += ":" + strconv.Itoa(loc.column)
	}
	switch filepath.Base(executable) {
	case "code", "code-insiders", "cursor", "windsurf":
		return []string{"--goto", loc.path + ":" + position}
	case "hx", "helix", "zed", "subl":
		return []string{loc.path + ":" + position}
	case "emacs", "emacsclient":
		return []string{"+" + position, loc.path}
	case "nano":
		return []string{"+" + strings.ReplaceAll(position, ":", ","), loc.path}
	case "nvim", "vim", "vi", "mvim":
		if loc.column != 0 {
			return []string{fmt.Sprintf("+call cursor(%d,%d)", loc.line, loc.column), "--", loc.path}
		}
	}
	return []string{"+" + strconv.Itoa(loc.line), loc.path}
}
