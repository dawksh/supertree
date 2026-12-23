// Package uitheme applies Supertree's terminal design grammar. The palette
// mirrors 05-ui.sh; native workspace surfaces are separate from legacy/program
// colours. Fonts and terminal profiles remain the user's choice.
package uitheme

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type Theme struct {
	Accent, Input, Running, Success, Muted, Error, Warning, Repo lipgloss.Style
	Pointer, Main, Ellipsis, Prompt                              string
	ASCII, Plain                                                 bool
	border                                                       lipgloss.Color
	// Workspace surfaces belong to the native compositor. Legacy pickers and
	// program themes retain their existing colour roles and backgrounds.
	Workspace WorkspacePalette
}

type WorkspacePalette struct {
	Canvas, Surface, Raised, Selection, Text, Muted, Border, Accent string
	Rail, Focus                                                     string
	TerminalDefaults                                                bool
}

// Role is one colour of the shared palette, named as the shell knows it.
// ANSI is the 16-colour index; -1 leaves the terminal's own colour.
type Role struct {
	Shell, Dark, Light      string
	Dark256, Light256, ANSI int
	Bold                    bool
}

// Palette is the only place these values are written by hand. The shell,
// installer and editor copies are generated: go run scripts/gen-palette.go
var Palette = []Role{
	{Shell: "UI_A", Dark: "5ccfe6", Dark256: 80, Light: "0b6680", Light256: 24, ANSI: 6},
	{Shell: "UI_IN", Dark: "ffb454", Dark256: 215, Light: "9a4a08", Light256: 94, ANSI: 3, Bold: true},
	{Shell: "UI_WARN", Dark: "ffb454", Dark256: 215, Light: "9a4a08", Light256: 94, ANSI: 3},
	{Shell: "UI_RUN", Dark: "73b8ff", Dark256: 75, Light: "1d4ed8", Light256: 26, ANSI: 4},
	{Shell: "UI_OK", Dark: "9fdc7c", Dark256: 150, Light: "126c34", Light256: 22, ANSI: 2},
	{Shell: "UI_ERR", Dark: "ff7a7a", Dark256: 210, Light: "b91c1c", Light256: 124, ANSI: 1},
	{Shell: "UI_DIM", Dark: "949494", Dark256: 246, Light: "566170", Light256: 59, ANSI: 8},
	{Shell: "UI_REPO", Dark: "d2a6ff", Dark256: 183, Light: "7e22ce", Light256: 92, ANSI: 5},
	{Shell: "UI_TEXT", Dark: "dadada", Dark256: 253, Light: "1f2733", Light256: 235, ANSI: -1},
	{Shell: "UI_PANEL", Dark: "121212", Dark256: 233, Light: "f6f7f9", Light256: 231, ANSI: -1},
	{Shell: "UI_SEL", Dark: "262626", Dark256: 235, Light: "e3e8f0", Light256: 254, ANSI: -1},
	{Shell: "UI_BAR", Dark: "1c1c1c", Dark256: 234, Light: "e9ecf1", Light256: 255, ANSI: -1},
	{Shell: "UI_TAB", Dark: "303030", Dark256: 236, Light: "d5dbe5", Light256: 253, ANSI: -1},
	{Shell: "UI_INPUT_BG", Dark: "2b2416", Dark256: 235, Light: "fcebd3", Light256: 230, ANSI: -1},
	{Shell: "UI_READY_BG", Dark: "1a2618", Dark256: 234, Light: "e2efd9", Light256: 194, ANSI: -1},
	{Shell: "UI_BORDER", Dark: "444444", Dark256: 238, Light: "9aa4b2", Light256: 248, ANSI: 8},
}

func role(shell string) Role {
	for _, r := range Palette {
		if r.Shell == shell {
			return r
		}
	}
	panic("uitheme: unknown palette role " + shell)
}

func toneLine(command, name string, r Role) string {
	line := fmt.Sprintf("  %s %-12s %s %-3d %s %-3d %d", command, name, r.Dark, r.Dark256, r.Light, r.Light256, r.ANSI)
	if r.Bold {
		line += " bold"
	}
	return line + "\n"
}

// GeneratedBlocks maps each file holding a palette copy, relative to the
// repository root, to the lines between its palette:begin and palette:end marks.
func GeneratedBlocks() map[string]string {
	var shell, installer, lua strings.Builder
	for _, r := range Palette {
		shell.WriteString(toneLine("ui_tone", r.Shell, r))
	}
	for _, pair := range [][2]string{{"CYN", "UI_A"}, {"GRN", "UI_OK"}, {"YLW", "UI_WARN"}, {"RED", "UI_ERR"}, {"D", "UI_DIM"}} {
		installer.WriteString(toneLine("tone", pair[0], role(pair[1])))
	}
	editor := [][2]string{{"text", "UI_TEXT"}, {"muted", "UI_DIM"}, {"panel", "UI_PANEL"}, {"bar", "UI_BAR"}, {"selected", "UI_TAB"}, {"border", "UI_BORDER"}, {"accent", "UI_A"}, {"input", "UI_IN"}, {"blue", "UI_RUN"}, {"green", "UI_OK"}, {"red", "UI_ERR"}, {"repo", "UI_REPO"}}
	for _, mode := range []string{"dark", "light"} {
		fmt.Fprintf(&lua, "  %s = {\n    mode = '%s',\n", mode, mode)
		for _, pair := range editor {
			hex := role(pair[1]).Dark
			if mode == "light" {
				hex = role(pair[1]).Light
			}
			fmt.Fprintf(&lua, "    %s = '#%s',\n", pair[0], hex)
		}
		lua.WriteString("  },\n")
	}
	return map[string]string{
		"bin/st-lib/05-ui.sh":          shell.String(),
		"install.sh":                   installer.String(),
		"bin/st-lib/program-theme.lua": lua.String(),
	}
}

// ApplyBlock replaces the lines between the palette marks in src. The marks
// stay; ok is false when src does not hold exactly one pair.
func ApplyBlock(src, body string) (out string, ok bool) {
	begin := strings.Index(src, "palette:begin")
	end := strings.Index(src, "palette:end")
	if begin < 0 || end < begin || strings.Count(src, "palette:begin") != 1 || strings.Count(src, "palette:end") != 1 {
		return src, false
	}
	bodyStart := begin + strings.Index(src[begin:], "\n") + 1
	markStart := strings.LastIndex(src[:end], "\n") + 1
	if bodyStart <= begin || markStart < bodyStart {
		return src, false
	}
	return src[:bodyStart] + body + src[markStart:], true
}

func New() Theme { return Named(os.Getenv("ST_THEME")) }

// Named builds a theme by name (dark, light, green-soul, ansi or plain); NO_COLOR, TERM=dumb
// and ST_ASCII still apply on top of it.
func Named(name string) Theme {
	t := Theme{Pointer: "▌", Main: "⌂", Ellipsis: "…", Prompt: "›", ASCII: os.Getenv("ST_ASCII") != "", Plain: name == "plain" || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb"}
	// green-soul is a native-only look, so it stays out of the shared Palette
	// that the shell, installer and editor copies are generated from.
	greenSoul := map[string]string{"UI_A": "8fd694", "UI_IN": "e8b35a", "UI_RUN": "5ccfe6", "UI_OK": "8fd694", "UI_DIM": "949494", "UI_ERR": "e88a7a", "UI_WARN": "e8b35a", "UI_REPO": "b4bcb5", "UI_BORDER": "5f6e64"}
	tone := func(shell string) lipgloss.Color {
		r := role(shell)
		switch name {
		case "ansi":
			return lipgloss.Color(strconv.Itoa(r.ANSI))
		case "light":
			return lipgloss.Color("#" + r.Light)
		case "green-soul":
			return lipgloss.Color("#" + greenSoul[shell])
		}
		return lipgloss.Color("#" + r.Dark)
	}
	// Native chrome follows the terminal by default. Explicit palettes give
	// the rail, workspace and focused pane distinct surfaces and edges.
	// Keep these separate from the legacy picker and program colour roles.
	t.Workspace = WorkspacePalette{Canvas: "#17171e", Surface: "#1c1b24", Rail: "#22202c", Raised: "#282633", Selection: "#363047", Text: "#e9e6f1", Muted: "#ada8be", Border: "#766f86", Accent: "#c7b6ff", Focus: "#8d79c4"}
	if name == "light" {
		t.Workspace = WorkspacePalette{Canvas: "#fbf9fd", Surface: "#f0edf5", Rail: "#e4e0ed", Raised: "#f0edf5", Selection: "#e4daf9", Text: "#292437", Muted: "#585167", Border: "#878093", Accent: "#573a91", Focus: "#7e5caf"}
	}
	if name == "green-soul" {
		t.Workspace = WorkspacePalette{Canvas: "#0b0e0d", Surface: "#141917", Rail: "#111514", Raised: "#141917", Selection: "#26302a", Text: "#e6e8e3", Muted: "#b4bcb5", Border: "#5f6e64", Accent: "#8fd694", Focus: "#8fd694"}
	}
	if name == "ansi" || t.Plain {
		t.Workspace = WorkspacePalette{TerminalDefaults: true}
	}
	styles := []*lipgloss.Style{&t.Accent, &t.Input, &t.Running, &t.Success, &t.Muted, &t.Error, &t.Warning, &t.Repo}
	for i, shell := range []string{"UI_A", "UI_IN", "UI_RUN", "UI_OK", "UI_DIM", "UI_ERR", "UI_WARN", "UI_REPO"} {
		*styles[i] = lipgloss.NewStyle()
		if !t.Plain {
			*styles[i] = styles[i].Foreground(tone(shell)).Bold(role(shell).Bold)
		}
	}
	t.border = tone("UI_BORDER")
	if t.ASCII {
		t.Pointer, t.Main, t.Ellipsis, t.Prompt = "|", "@", "~", ">"
	}
	return t
}

func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, ansi.Strip(s))
}
func one(s string) string { return strings.NewReplacer("\n", " ", "\t", " ").Replace(Clean(s)) }
func (t Theme) glyph(unicode, ascii string) string {
	if t.ASCII {
		return ascii
	}
	return unicode
}
func (t Theme) Frame(active bool) lipgloss.Style {
	border := lipgloss.RoundedBorder()
	if t.ASCII {
		border = lipgloss.Border{Top: "-", Bottom: "-", Left: "|", Right: "|", TopLeft: "+", TopRight: "+", BottomLeft: "+", BottomRight: "+"}
	}
	s := lipgloss.NewStyle().Border(border)
	if !t.Plain {
		if active {
			s = s.BorderForeground(t.Accent.GetForeground())
		} else {
			s = s.BorderForeground(t.border)
		}
	}
	return s
}

func (t Theme) Status(state string, exit int) string {
	style, glyph, label := t.Muted, t.glyph("○", "-"), state
	switch state {
	case "input", "waiting":
		style, glyph, label = t.Input, t.glyph("◆", "!"), "input"
	case "running", "starting", "connecting":
		style, glyph = t.Running, t.glyph("●", "*")
	case "done":
		style, glyph = t.Success, t.glyph("✓", "+")
	case "exited":
		if exit == 0 {
			style, glyph = t.Success, t.glyph("✓", "+")
		} else if exit > 0 {
			style, glyph, label = t.Error, t.glyph("✗", "x"), fmt.Sprintf("exit %d", exit)
		}
	case "failed", "error":
		style, glyph = t.Error, t.glyph("✗", "x")
	case "interrupted", "unknown":
		style, glyph = t.Warning, "!"
	case "idle":
		label = "ready"
	case "unavailable", "missing", "stopped":
		label = "closed"
	}
	return style.Render(glyph + " " + one(label))
}

func (t Theme) Row(kind, verb, detail string) string {
	style, glyph := t.Muted, t.glyph("›", ">")
	switch kind {
	case "ok":
		style, glyph = t.Success, t.glyph("✓", "+")
	case "error":
		style, glyph = t.Error, t.glyph("✗", "x")
	case "warn":
		style, glyph = t.Warning, "!"
	case "input":
		style, glyph = t.Input, "?"
	case "running":
		style, glyph = t.Running, t.glyph("●", "*")
	}
	return "  " + style.Render(glyph) + "  " + fmt.Sprintf("%-10s", one(verb)) + " " + t.Muted.Render(one(detail))
}

func (t Theme) Middle(s string, width int) string {
	s = one(s)
	if ansi.StringWidth(s) <= width {
		return s
	}
	if width < 3 {
		return ansi.Truncate(s, max(1, width), t.Ellipsis)
	}
	runes := []rune(s)
	left, right := "", ""
	budget := width - ansi.StringWidth(t.Ellipsis)
	for len(runes) > 0 && ansi.StringWidth(left) < (budget+1)/2 {
		candidate := left + string(runes[0])
		if ansi.StringWidth(candidate) > (budget+1)/2 {
			break
		}
		left = candidate
		runes = runes[1:]
	}
	for len(runes) > 0 {
		candidate := string(runes[len(runes)-1]) + right
		if ansi.StringWidth(candidate) > budget-ansi.StringWidth(left) {
			break
		}
		right = candidate
		runes = runes[:len(runes)-1]
	}
	return left + t.Ellipsis + right
}

func (t Theme) Label(repo, branch string, width int) string {
	label := t.Middle(repo+"/"+branch, width)
	prefix, rest, ok := strings.Cut(label, "/")
	if !ok {
		return t.Repo.Render(label)
	}
	return t.Repo.Render(prefix) + "/" + rest
}
