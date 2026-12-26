package muxui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/uitheme"
)

func visualFixture(t testing.TB, width, height int, name string) (*workspaceUI, *uv.TerminalScreen) {
	t.Helper()
	return visualFixtureLayout(t, width, height, name, false)
}

func visualFixtureLayout(t testing.TB, width, height int, name string, solo bool) (*workspaceUI, *uv.TerminalScreen) {
	t.Helper()
	u := navigationFixture()
	u.width, u.height = width, height
	u.sidebarVisible = true
	theme := uitheme.Named(name)
	u.theme = &theme
	for id, w := range u.workspaces {
		w.RepositoryPath = "/projects/supertree"
		w.State = "available"
		w.Branch = "feat/native-mux"
		if id == "b" {
			w.Branch = "fix/keyboard"
		}
		w.Label = "supertree/" + w.Branch
		w.Path = "/projects/trees/" + w.Branch
		u.workspaces[id] = w
	}
	for i := range u.data.Buffers.Buffers {
		doc := &u.data.Buffers.Buffers[i].Buffer
		doc.Tabs = append(doc.Tabs[:1], buffer.Tab{ID: "editor", Name: "Nvim"}, doc.Tabs[1])
		for _, recipe := range []struct{ name, program string }{{"agent", "codex"}, {"editor", "nvim"}, {"shell", "zsh"}} {
			id := doc.WorkspaceID + recipe.name
			doc.Terminals = append(doc.Terminals, buffer.Terminal{ID: id})
			u.data.Host.Terminals = append(u.data.Host.Terminals, terminal.Info{TerminalID: id, WorkspaceID: doc.WorkspaceID, State: "running", Generation: 1})
			u.data.Programs = append(u.data.Programs, core.NativeProgram{TerminalID: id, Label: recipe.program})
		}
	}
	if solo {
		u.focus, u.zoom = "left", true
	}
	u.reconcile()
	u.zoom = false
	text := []string{"", "  You: Make switching feel instant.", "", "  Codex · terminal fixture", "", "  The programs stay put.", "  Switching trees changes your view.", "", "  + func (b *Buffer) Hide(id ID) {", "  +     b.Layout.Remove(id)", "  +     // The terminal keeps running.", "  + }", "", "  Ready for the next thought."}
	code := []string{"", "    1  // An unsaved thought", "    2  package workspace", "    3", "    4  type Buffer struct {", "    5      ID        BufferID", "    6      Worktree  WorktreeID", "    7      Tabs      []Tab", "    8      Terminals []Terminal", "    9  }", "   10", "   11  func (b *Buffer) Hide(id ID) {", "   12      b.Layout.Remove(id)", "   13  }", "", "  NORMAL   layout.go   [+]"}
	for _, place := range u.geometry.Panes {
		r := paneContentRect(place.Rect)
		frame := terminal.Screen{TerminalID: place.TerminalID, Columns: r.Width, Height: r.Height, Geometry: 1, Cells: make([]terminal.Cell, r.Width*r.Height)}
		for n := range frame.Cells {
			frame.Cells[n] = terminal.Cell{Text: " ", Width: 1}
		}
		lines := text
		if place.PaneID == "right" {
			lines = code
		}
		for y, line := range lines {
			if y >= r.Height {
				break
			}
			x := 0
			for _, ch := range line {
				if x >= r.Width {
					break
				}
				if ch > 127 {
					ch = '*'
				}
				c := terminal.Cell{Text: string(ch), Width: 1}
				if strings.HasPrefix(strings.TrimSpace(line), "+") {
					c.FG = &color.RGBA{R: 159, G: 220, B: 124, A: 255}
					if name == "light" {
						c.FG = &color.RGBA{R: 18, G: 108, B: 52, A: 255}
					}
				}
				frame.Cells[y*r.Width+x] = c
				x++
			}
		}
		u.panes[place.PaneID] = &livePane{placement: place, snapshot: &terminal.Snapshot{Screen: frame, Info: u.terminalInfo(place.TerminalID)}}
	}
	var output bytes.Buffer
	screen := uv.NewTerminalScreen(&output, uv.Environ{"TERM=xterm-256color", "COLORTERM=truecolor"})
	if err := screen.Resize(width, height); err != nil {
		t.Fatal(err)
	}
	u.outer = &outer{screen: screen}
	return u, screen
}
func screenLine(screen uv.Screen, y int) string {
	var b strings.Builder
	for x := 0; x < screen.Bounds().Dx(); x++ {
		if c := screen.CellAt(x, y); c != nil {
			b.WriteString(c.Content)
		}
	}
	return b.String()
}

func TestTabsUseOneLabelAndPreserveCustomNames(t *testing.T) {
	u := navigationFixture()
	u.data.Programs = []core.NativeProgram{{TerminalID: "aagent", Label: "codex"}, {TerminalID: "aeditor", Label: "nvim"}, {TerminalID: "ashell", Label: "zsh"}}
	tab := u.currentTab()
	if got := u.tabLabel(tab); got != "Codex" {
		t.Fatalf("merged agent tab: %q", got)
	}
	tab.Name = "Review"
	if got := u.tabLabel(tab); got != "Review" {
		t.Fatalf("custom label: %q", got)
	}
	tab.Name = "editor"
	u.data.Recipes = map[string]string{"aeditor": "editor"}
	if got := u.tabLabel(tab); got != "Nvim" {
		t.Fatalf("editor with another program on the left: %q", got)
	}
	tab.Name = "Shell"
	if got := u.tabLabel(tab); got != "Shell" {
		t.Fatalf("extra Codex split renamed Shell tab: %q", got)
	}
	tab.Name = "agent"
	tab.Nodes[0].Kind = "placeholder"
	if got := u.tabLabel(tab); got != "Codex" {
		t.Fatalf("loan source added extra status text: %q", got)
	}
	tab.Root, tab.Nodes = "", nil
	u.config.Programs = map[string]nativeconfig.Program{"agent": {FreshArgv: []string{"/tools/codex"}}}
	if got := u.tabLabel(tab); got != "Codex" {
		t.Fatalf("empty slot lost its program label: %q", got)
	}
}

func TestOriginalTabLabelSurvivesMovingItsPane(t *testing.T) {
	u := navigationFixture()
	u.data.Programs = []core.NativeProgram{{TerminalID: "aagent", Label: "codex"}, {TerminalID: "aeditor", Label: "nvim"}}
	tab := buffer.Tab{ID: "tab_open_0", Name: "Agent", Root: "split", Nodes: []buffer.Node{
		{ID: "split", Kind: "split", Children: []string{"editor", "pane_open_0"}},
		{ID: "editor", Kind: "pane", TerminalID: "aeditor"},
		{ID: "pane_open_0", Kind: "pane", TerminalID: "aagent"},
	}}
	if got := u.tabLabel(tab); got != "Codex" {
		t.Fatalf("moving the original pane changed the tab label to %q", got)
	}
}

func TestWorkspaceBarMeasuresRenderedLabelsBeforeSharingARow(t *testing.T) {
	u, screen := visualFixture(t, 72, 32, "dark")
	u.sidebarVisible = false
	u.paintChrome(screen)
	bar := screenLine(screen, 0)
	if u.headerRows() != 1 || !strings.Contains(bar, "feat/native-mux") || !strings.HasSuffix(strings.TrimRight(bar, " "), "3 Shell") {
		t.Fatalf("short breadcrumb and tabs should share the row: %q", bar)
	}
	u.width = 96
	if err := screen.Resize(u.width, u.height); err != nil {
		t.Fatal(err)
	}
	tabs := append(u.saved().Buffer.Tabs, buffer.Tab{ID: "notes"})
	for i := range tabs {
		tabs[i].Name = fmt.Sprintf("Program %d with a very long label", i+1)
	}
	u.saved().Buffer.Tabs = tabs
	u.paintChrome(screen)
	if u.headerRows() != 2 || !strings.Contains(screenLine(screen, 1), "Program 4") {
		t.Fatalf("long tab labels should have a dedicated row: %q", screenLine(screen, 1))
	}
}

func TestWorkspaceKeepsThreePanesAtFullWidthAndCollapsesTwoAtNarrowWidth(t *testing.T) {
	u := navigationFixture()
	u.width, u.height, u.sidebarVisible = 120, 36, true
	tab := u.currentTab()
	three := tab
	three.Root = "wide"
	three.Nodes = append(slices.Clone(tab.Nodes),
		buffer.Node{ID: "shell-pane", Kind: "pane", TerminalID: "ashell"},
		buffer.Node{ID: "wide", Kind: "split", Axis: "columns", Ratio: 66, Children: []string{tab.Root, "shell-pane"}},
	)
	u.draft = &three
	u.reconcile()
	if u.geometry.Narrow || len(u.geometry.Panes) != 3 {
		t.Fatalf("120 columns with a sidebar should show all three panes: %+v", u.geometry)
	}
	u.width, u.draft = 60, &tab
	u.reconcile()
	if !u.geometry.Narrow || len(u.geometry.Panes) != 1 || u.geometry.Panes[0].PaneID != u.focus {
		t.Fatalf("60 columns should keep the focused pane visible: %+v", u.geometry)
	}
}

func TestCollapsedSplitShowsTheActualProgram(t *testing.T) {
	for _, zoom := range []bool{false, true} {
		u, screen := visualFixture(t, 120, 32, "dark")
		u.zoom, u.geometry.Narrow = zoom, !zoom
		place := placementByID(u.geometry, u.focus)
		u.geometry.Panes = []buffer.Placement{place}
		u.paintPaneHeading(screen, place, false)
		if !strings.Contains(screenLine(screen, place.Rect.Y), "Nvim") {
			t.Fatalf("zoom=%t: collapsed split lost its Nvim title", zoom)
		}
	}
}

func TestRoomyHeaderAndBorrowedPaneExposeContext(t *testing.T) {
	u, screen := visualFixture(t, 140, 40, "dark")
	place := placementByID(u.geometry, u.focus)
	for i := range u.data.Buffers.Buffers {
		if u.data.Buffers.Buffers[i].Buffer.WorkspaceID == "b" {
			u.data.Buffers.Buffers[i].Buffer.Loans = []buffer.Loan{{TerminalID: place.TerminalID, Source: buffer.Location{WorkspaceID: "b"}}}
		}
	}
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if bar := screenLine(screen, u.tabRow()); u.headerRows() != 3 || u.tabRow() != 1 || !strings.Contains(bar, "Worktrees") || !strings.Contains(bar, "feat/native-mux") || !strings.Contains(bar, "1 Codex") || !strings.HasSuffix(strings.TrimRight(bar, " "), "3 Shell") {
		t.Fatalf("roomy workspace did not right-align tabs beside the worktree: %q", bar)
	}
	if u.contentArea().Y != 3 {
		t.Fatal("roomy header did not reserve space above the panes")
	}
	for _, y := range []int{0, 2} {
		for x := u.workspaceLeft(); x < u.width; x++ {
			if cell := screen.CellAt(x, y); strings.TrimSpace(cell.Content) != "" {
				t.Fatalf("header padding has content at %d,%d: %q", x, y, cell.Content)
			}
		}
	}
	if row := screenLine(screen, place.Rect.Y); !strings.Contains(row, "supertree/fix/keyboard") || !strings.Contains(row, "M-u return") {
		t.Fatal("focused loan lost its provenance or return action", row)
	}
	tab := u.currentTab()
	tab.Nodes[0].Kind = "placeholder"
	if got := u.tabCell(tab, 0); got.suffix != " ↗" {
		t.Fatal("source tab did not show that a program is away")
	}
}

func TestPickerKeepsQueryPositionWhenResultsChange(t *testing.T) {
	u, screen := visualFixture(t, 120, 30, "dark")
	u.menu = &picker{title: "Actions", items: []menuItem{{label: "alpha"}, {label: "beta"}, {label: "gamma"}, {label: "delta"}}}
	u.paintPicker(screen)
	_, initialY := screen.CursorPosition()
	u.pickerQuery("gamma")
	u.paintPicker(screen)
	_, filteredY := screen.CursorPosition()
	u.pickerQuery("xx")
	u.paintPicker(screen)
	_, noResultsY := screen.CursorPosition()
	if initialY != filteredY || initialY != noResultsY {
		t.Fatalf("query moved while filtering: %d, %d, %d", initialY, filteredY, noResultsY)
	}
	if initialY > u.height/3 {
		t.Fatalf("picker query should stay near the top, got row %d", initialY)
	}
}

func TestCompactReviewKeepsBranchBeforeCreate(t *testing.T) {
	u, screen := visualFixture(t, 44, 5, "dark")
	u.create = &createAnswers{repo: "/projects/supertree", branch: "feat/keyboard"}
	u.createReview()
	u.paintPicker(screen)
	if !strings.Contains(screenLine(screen, 1), "feat/keyboard") || !strings.Contains(screenLine(screen, 2), "Create and open") {
		t.Fatal("compact review hid the branch or create action")
	}
}

func TestCompactFooterKeepsFocusAndExitKeys(t *testing.T) {
	t.Setenv("ST_ASCII", "")
	u, screen := visualFixture(t, 42, 18, "dark")
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if footer := screenLine(screen, u.height-1); !strings.Contains(footer, "M-h / M-l focus") {
		t.Fatalf("compact pane guidance was clipped: %q", footer)
	}
	u, screen = visualFixture(t, 26, 16, "dark")
	u.sidebarFocused, u.sidebarSelection = true, "b"
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if footer := screenLine(screen, u.height-1); !strings.Contains(footer, "Enter · Esc") {
		t.Fatalf("compact sidebar lost the way back to the workspace: %q", footer)
	}
}

func TestLongLoanOriginLeavesProcessStateVisible(t *testing.T) {
	u, screen := visualFixture(t, 120, 32, "dark")
	place := placementByID(u.geometry, u.focus)
	owner := u.workspaces["b"]
	owner.Label = "feat/" + strings.Repeat("loan-source-", 12)
	u.workspaces["b"] = owner
	u.saved().Buffer.Loans = []buffer.Loan{{TerminalID: place.TerminalID, Source: buffer.Location{WorkspaceID: "b"}}}
	u.paintPaneHeading(screen, place, u.framePanes())
	if title := screenLine(screen, place.Rect.Y); !strings.Contains(title, "feat/loan-source-") || !strings.Contains(title, u.ellipsis()) {
		t.Fatalf("running loan source should truncate in place: %q", title)
	}
	info := &u.panes[place.PaneID].snapshot.Info
	exit := 1
	info.State, info.ExitCode = "exited", &exit
	u.paintPaneHeading(screen, place, u.framePanes())
	if title := screenLine(screen, place.Rect.Y); !strings.Contains(title, "exited 1") {
		t.Fatalf("long loan origin hid process exit state: %q", title)
	}
}

func TestSidebarListsEachWorktreeOnTwoRows(t *testing.T) {
	u, screen := visualFixture(t, 120, 40, "dark")
	w := u.workspaces["b"]
	w.State = "missing"
	u.workspaces["b"] = w
	u.data.Activity = []core.WorkspaceActivity{{WorkspaceID: "a", State: core.ActivityRunning}}
	rows := u.sidebarRows()
	if len(rows) != 3 { // One repository heading, then two worktrees.
		t.Fatalf("sidebar has extra rows: %+v", rows)
	}
	for _, row := range rows {
		if strings.Contains(row.text, "terminals") || strings.Contains(row.text, "· here") {
			t.Fatalf("worktree has a terminal-count subrow: %+v", row)
		}
	}
	if rows[1].id != "a" || rows[2].id != "b" || rows[2].right != "[missing]" {
		t.Fatalf("worktree order or availability changed: %+v", rows)
	}
	if rows[0].height() != 1 || rows[1].height() != 2 || rows[2].height() != 2 {
		t.Fatalf("worktrees must be two lines and headings one: %+v", rows)
	}
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	width, found := u.sidebarWidth(), 0
	for y := 0; y+1 < u.workspaceBottom(); y++ {
		name, below := ansi.Truncate(screenLine(screen, y), width, ""), screenLine(screen, y+1)
		switch {
		case strings.Contains(name, "native-mux"):
			found++
			if !strings.HasPrefix(ansi.Cut(below, sidebarLabelColumn, width), "~ Running") {
				t.Fatalf("activity is not below the worktree label: %q / %q", name, below)
			}
		case strings.Contains(name, "keyboard"):
			found++
			if strings.TrimSpace(ansi.Truncate(below, width, "")) != "" {
				t.Fatalf("worktree without activity lost its blank second line: %q / %q", name, below)
			}
		}
	}
	if found != 2 {
		t.Fatalf("sidebar painted %d of 2 worktrees", found)
	}
}

func TestClosePaneConfirmationDefaultsToCancel(t *testing.T) {
	u := lifecycleFixture(t)
	u.panes[u.focus] = &livePane{target: terminal.Target{TerminalID: "aeditor", Generation: 1}}
	u.key(uv.Key{Code: 'x', Mod: uv.ModAlt})
	if u.menu == nil || !strings.Contains(u.menu.title, "Close this pane") || u.menu.items[0].label != "Cancel" || !u.menu.items[1].danger {
		t.Fatal("close must explain and confirm the stop")
	}
	u.pickerQuery("stop program")
	u.key(uv.Key{Code: uv.KeyEnter})
	if u.pending || len(u.requests) != 0 || u.focus != "right" || u.menu != nil {
		t.Fatal("cancel changed the pane or sent a stop")
	}
}

func TestWorkspaceHeadersReserveChildRowsAndPreserveExplicitColors(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("ST_ASCII", "")
	u, s := visualFixture(t, 120, 32, "dark")
	for _, place := range u.geometry.Panes {
		p := u.panes[place.PaneID]
		f := &p.snapshot.Screen
		f.Cells[0] = terminal.Cell{Text: "X", Width: 1, FG: &color.RGBA{R: 255, A: 255}, BG: &color.RGBA{B: 255, A: 255}}
		f.Cells[(f.Height-1)*f.Columns] = terminal.Cell{Text: "Z", Width: 1}
	}
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	for _, place := range u.geometry.Panes {
		r := paneContentRect(place.Rect)
		if s.CellAt(r.X, r.Y).Content != "X" || s.CellAt(r.X, r.Y+r.Height-1).Content != "Z" {
			t.Fatal("chrome replaced a child row")
		}
		c := s.CellAt(r.X, r.Y)
		if !sameColor(c.Style.Fg, color.RGBA{R: 255, A: 255}) || !sameColor(c.Style.Bg, color.RGBA{B: 255, A: 255}) {
			t.Fatal("workspace theme recolored an explicit child color")
		}
		if c := s.CellAt(r.X, r.Y+r.Height-1); c.Style.Fg != nil || c.Style.Bg != nil {
			t.Fatal("chrome replaced child terminal-default colours")
		}
		if s.CellAt(place.Rect.X, place.Rect.Y).Content == "X" {
			t.Fatal("pane header overlaps child content")
		}
	}
	bar := screenLine(s, u.tabRow())
	if !strings.Contains(bar, "1 Codex") || strings.Contains(strings.ToLower(bar), "agent") {
		t.Fatal("active tab must show only its number and program label")
	}
	if u.headerRows() != 1 || !strings.Contains(bar, "supertree / feat/native-mux") {
		t.Fatalf("wide workspace should fit the worktree and program tabs on one row: %q", bar)
	}
}
func sameColor(a, b color.Color) bool {
	if a == nil || b == nil {
		return a == b
	}
	r, g, bl, al := a.RGBA()
	rr, gg, bb, aa := b.RGBA()
	return r == rr && g == gg && bl == bb && al == aa
}
func TestNativeChromeSurfaceContrast(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	for _, name := range []string{"dark", "light"} {
		u := navigationFixture()
		theme := uitheme.Named(name)
		u.theme = &theme
		for _, kind := range []string{"text", "surface", "rail", "rail-title", "raised", "overlay", "active", "selection", "repo", "warning", "error", "success", "tab", "tab-active", "brand", "danger-selected", "pane-heading", "pane-heading-active", "pane-title-active", "worktree-current", "picker-header", "picker-placeholder"} {
			s := u.style(kind)
			if ratio := contrast(s.Fg, s.Bg); ratio < 4.5 {
				t.Errorf("%s %s: contrast %.2f < 4.5", name, kind, ratio)
			}
		}
		for _, kind := range []string{"divider", "surface-border", "overlay-border", "pane-frame-active"} {
			s := u.style(kind)
			if ratio := contrast(s.Fg, s.Bg); ratio < 3 {
				t.Errorf("%s %s: contrast %.2f < 3", name, kind, ratio)
			}
		}
	}
}

func TestWorkspaceKeepsRepositoryNeutralAndFocusDistinct(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	for _, name := range []string{"dark", "light"} {
		u, screen := visualFixture(t, 140, 40, name)
		if err := u.paint(); err != nil {
			t.Fatal(err)
		}
		p := u.theme.Workspace
		if !strings.Contains(screenLine(screen, 3), "supertree") || !sameColor(screen.CellAt(1, 3).Style.Fg, chromeColor(p.Muted)) {
			t.Errorf("%s: repository heading used a competing accent", name)
		}
		bar := screenLine(screen, u.tabRow())
		at := strings.Index(bar, "1 Codex")
		if at < 0 {
			t.Fatalf("%s: missing Codex tab: %q", name, bar)
		}
		start := ansi.StringWidth(bar[:at])
		slot, label := screen.CellAt(start, u.tabRow()), screen.CellAt(start+len("1 "), u.tabRow())
		if !sameColor(label.Style.Fg, chromeColor(p.Canvas)) || !sameColor(label.Style.Bg, chromeColor(p.Accent)) ||
			!sameColor(slot.Style.Fg, label.Style.Fg) || !sameColor(slot.Style.Bg, label.Style.Bg) {
			t.Errorf("%s: active shortcut and label should form one solid accent block", name)
		}
		for _, pane := range u.geometry.Panes {
			r := pane.Rect
			header := screen.CellAt(r.X+2, r.Y)
			focused := pane.PaneID == u.focus
			if (header.Content == "●") != focused || sameColor(header.Style.Fg, chromeColor(p.Accent)) != focused {
				t.Errorf("%s: pane %s lost its heading focus treatment", name, pane.PaneID)
			}
			edge := p.Border
			if focused {
				edge = p.Focus
			}
			if gutter := screen.CellAt(r.X, r.Y+1); gutter.Content != "│" || !sameColor(gutter.Style.Fg, chromeColor(edge)) {
				t.Errorf("%s: pane %s lost its outline", name, pane.PaneID)
			}
		}
		first := u.geometry.Panes[0].Rect
		if seam := screen.CellAt(first.X+first.Width, first.Y+1); strings.TrimSpace(seam.Content) != "" {
			t.Errorf("%s: framed panes did not keep a clear gap", name)
		}
	}
}

func TestQuietWorkspaceKeepsHelpAndExceptionalStates(t *testing.T) {
	u, screen := visualFixture(t, 140, 40, "ansi")
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	text := func() string {
		var lines []string
		for y := 0; y < u.height; y++ {
			lines = append(lines, screenLine(screen, y))
		}
		return strings.Join(lines, "\n")
	}
	for _, extra := range []string{"terminals", "switch buffers", "room to branch.", u.keyHint("detach")} {
		if strings.Contains(text(), extra) {
			t.Errorf("idle workspace repeats unnecessary text: %q", extra)
		}
	}
	for _, place := range u.geometry.Panes {
		if strings.Contains(screenLine(screen, place.Rect.Y), "running") {
			t.Fatal("pane header repeats its healthy running state")
		}
	}
	if strings.Count(text(), u.keyHint("help")) != 1 {
		t.Fatal("workspace must retain one route to keyboard help")
	}
	u.readOnly = true
	u.message = "Control unavailable"
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if footer := screenLine(screen, u.height-1); !strings.Contains(footer, "READ ONLY") || !strings.Contains(footer, u.message) {
		t.Fatal("quiet footer hid read-only state or an error")
	}
	p := u.panes[u.focus]
	p.snapshot.Info.State = "exited"
	code := 1
	p.snapshot.Info.ExitCode = &code
	u.readOnly = false
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text(), "exited 1") || !strings.Contains(text(), u.keyHint("pane.actions")+" restart") {
		t.Fatal("exited program lost its outcome or restart hint")
	}
}

func TestQuietPickerKeepsOneHintAndFullDetailsOnTab(t *testing.T) {
	u, screen := visualFixture(t, 120, 32, "ansi")
	u.bufferPicker()
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for y := 0; y < u.height; y++ {
		text.WriteString(screenLine(screen, y))
	}
	if strings.Count(text.String(), "Enter") != 1 || strings.Contains(text.String(), "choices") || strings.Contains(text.String(), "/projects/trees/") {
		t.Fatal("picker repeats instructions, counts or path details")
	}
	u.pickerKey(uv.Key{Code: uv.KeyTab})
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	text.Reset()
	for y := 0; y < u.height; y++ {
		text.WriteString(screenLine(screen, y))
	}
	if !strings.Contains(text.String(), "/projects/trees/") {
		t.Fatal("full worktree path is no longer keyboard reachable")
	}
}

func TestShortWizardKeepsValidationVisible(t *testing.T) {
	u, screen := visualFixture(t, 60, 4, "dark")
	u.create = &createAnswers{}
	u.createTabs()
	u.pickerKey(uv.Key{Code: uv.KeyEnter})
	if err := screen.ShowCursor(); err != nil {
		t.Fatal(err)
	}
	u.paintPicker(screen)
	if screen.CursorVisible() {
		t.Fatal("choice-only wizard retained the cursor from the program behind it")
	}
	if !strings.Contains(screenLine(screen, 1), "Continue to review") ||
		!strings.Contains(screenLine(screen, 2), "Choose at least one starting tab") {
		t.Fatal("short wizard hid the selected action or its validation message")
	}
}

func TestWheelTargetsHoveredPaneWithoutTakingKeyboardFocus(t *testing.T) {
	u, _ := visualFixture(t, 120, 32, "dark")
	place := u.geometry.Panes[0]
	if place.PaneID == u.focus {
		t.Fatal("fixture must have another focused pane")
	}
	for _, pane := range u.panes {
		pane.queue = make(chan paneInput, 1)
	}
	area := paneContentRect(place.Rect)
	wheel := uv.MouseWheelEvent{X: area.X + 3, Y: area.Y + 4, Button: uv.MouseWheelDown}
	u.scrollPane(wheel)
	pane := u.panes[place.PaneID]
	if len(pane.queue) != 1 || len(u.panes[u.focus].queue) != 0 || u.focus == place.PaneID {
		t.Fatal("wheel changed focus or used the keyboard pane")
	}
	if got := (<-pane.queue).wheel; got == nil || got.X != 3 || got.Y != 4 || got.Button != wheel.Button {
		t.Fatalf("wheel coordinates were not relative to child content: %+v", got)
	}
	u.menu = &picker{}
	u.scrollPane(wheel)
	u.menu = nil
	u.scrollPane(uv.MouseWheelEvent{X: area.X, Y: place.Rect.Y, Button: uv.MouseWheelDown})
	if len(pane.queue) != 0 {
		t.Fatal("wheel on workspace chrome reached a child program")
	}
	u.data.Host.Version = terminal.ProtocolVersion
	u.scrollPane(wheel)
	if len(pane.queue) != 0 || !strings.Contains(u.message, "newer terminal host") {
		t.Fatal("wheel on an older host failed silently")
	}
}

func TestWorkspaceRedrawDoesNotRestartChildCursor(t *testing.T) {
	u, _ := visualFixture(t, 96, 30, "ansi")
	var wire bytes.Buffer
	screen := uv.NewTerminalScreen(&wire, uv.Environ{"TERM=xterm-256color"})
	u.outer.screen = screen
	for _, err := range []error{screen.Resize(u.width, u.height), screen.EnterAltScreen(), screen.SetSynchronizedUpdates(true)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	frame := &u.panes[u.focus].snapshot.Screen
	frame.CursorX, frame.CursorY, frame.CursorShape, frame.CursorBlink = 2, 2, int(uv.CursorBar), true
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if !screen.CursorVisible() || !strings.Contains(wire.String(), ansi.ShowCursor) {
		t.Fatal("initial frame did not show the child cursor")
	}
	wire.Reset()
	frame.CursorX++
	frame.Cells[0] = terminal.Cell{Text: "X", Width: 1}
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	update := wire.String()
	if !strings.Contains(update, ansi.SetModeSynchronizedOutput) || !strings.Contains(update, "X") ||
		strings.Contains(update, ansi.HideCursor) || strings.Contains(update, ansi.ShowCursor) || strings.Contains(update, " q") {
		t.Fatalf("redraw flashed or restyled the cursor: %q", update)
	}
	wire.Reset()
	u.menu = &picker{choicesOnly: true}
	if err := u.paint(); err != nil || screen.CursorVisible() || !strings.Contains(wire.String(), ansi.HideCursor) {
		t.Fatal("opening a choice-only picker did not hide the program cursor", err)
	}
	u.menu, u.focus = nil, "left"
	u.config.Programs = map[string]nativeconfig.Program{"worker": {Role: "agent"}}
	u.data.Recipes = map[string]string{"aagent": "worker"}
	frame = &u.panes[u.focus].snapshot.Screen
	frame.CursorX, frame.CursorY, frame.CursorShape, frame.CursorBlink = 2, 2, int(uv.CursorBlock), true
	wire.Reset()
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if shape, blink := screen.CursorStyle(); !screen.CursorVisible() || shape != uv.CursorBar || blink || !strings.Contains(wire.String(), ansi.SetCursorStyle(6)) {
		t.Fatal("agent's default blinking cursor should be a steady caret")
	}
	wire.Reset()
	frame.CursorX++
	frame.Cells[0] = terminal.Cell{Text: "Y", Width: 1}
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if update := wire.String(); !strings.Contains(update, "Y") || strings.Contains(update, " q") || strings.Contains(update, ansi.HideCursor) || strings.Contains(update, ansi.ShowCursor) {
		t.Fatalf("agent redraw changed the steady cursor: %q", update)
	}
	frame.CursorHidden = true
	if err := u.paint(); err != nil || screen.CursorVisible() {
		t.Fatal("agent should still be able to hide its cursor", err)
	}
}

func TestWorkspaceChromeUsesSameLayoutAcrossThemes(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("ST_ASCII", "")
	t.Setenv("TERM", "xterm-256color")
	for _, size := range []struct{ width, height int }{{140, 40}, {71, 24}, {60, 20}} {
		var expected []string
		for _, theme := range []string{"dark", "light", "ansi", "plain"} {
			u, screen := visualFixture(t, size.width, size.height, theme)
			if err := u.paint(); err != nil {
				t.Fatal(err)
			}
			for row := 0; row < size.height; row++ {
				line := screenLine(screen, row)
				if theme == "dark" {
					expected = append(expected, line)
				} else if line != expected[row] {
					t.Errorf("%dx%d %s row %d differs from dark layout: got %q, want %q", size.width, size.height, theme, row, line, expected[row])
				}
			}
		}
	}
}

func TestWorkspaceKeepsBottomMarginAboveFooter(t *testing.T) {
	for _, width := range []int{70, 140} {
		u, screen := visualFixture(t, width, 24, "dark")
		// Exercise the overlay sidebar at narrow widths too.
		u.sidebarFocused = u.workspaceLeft() == 0
		if err := u.paint(); err != nil {
			t.Fatal(err)
		}
		for x := 0; x < width; x++ {
			cell := screen.CellAt(x, u.height-2)
			if strings.TrimSpace(cell.Content) != "" || !sameColor(cell.Style.Bg, u.style("canvas").Bg) {
				t.Fatalf("%d columns: bottom margin overwritten at column %d: %+v", width, x, cell)
			}
		}
		for _, place := range u.geometry.Panes {
			if r := place.Rect; r.Y+r.Height > u.height-2 {
				t.Fatalf("%d columns: pane overlaps bottom margin: %+v", width, r)
			}
		}
	}
}

func TestNativeDefaultChromeInheritsTerminalPalette(t *testing.T) {
	t.Setenv("ST_THEME", "")
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	u, screen := visualFixture(t, 140, 40, (nativeconfig.Config{}).ThemeName())
	u.theme = nil // The lazy workspace theme must follow the same native default.
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	for y := 0; y < u.height; y++ {
		for x := 0; x < u.width; x++ {
			child := false
			for _, place := range u.geometry.Panes {
				r := paneContentRect(place.Rect)
				child = child || (x >= r.X && x < r.X+r.Width && y >= r.Y && y < r.Y+r.Height)
			}
			if child {
				continue
			}
			style := screen.CellAt(x, y).Style
			if style.Bg != nil {
				t.Fatalf("chrome forced a background at %d,%d", x, y)
			}
			if style.Fg != nil {
				if _, ok := style.Fg.(ansi.IndexedColor); !ok {
					t.Fatalf("chrome forced a foreground outside the terminal palette at %d,%d", x, y)
				}
			}
		}
	}
	bar := screenLine(screen, u.tabRow())
	at := strings.Index(bar, "1 Codex")
	if at < 0 || screen.CellAt(ansi.StringWidth(bar[:at]), u.tabRow()).Style.Attrs&uv.AttrReverse == 0 {
		t.Fatal("terminal palette mode lost its visible focus treatment")
	}
}

func contrast(a, b color.Color) float64 {
	lum := func(c color.Color) float64 {
		r, g, b, _ := c.RGBA()
		linear := func(v uint32) float64 {
			f := float64(v) / 65535
			if f <= .04045 {
				return f / 12.92
			}
			return math.Pow((f+.055)/1.055, 2.4)
		}
		return .2126*linear(r) + .7152*linear(g) + .0722*linear(b)
	}
	x, y := lum(a), lum(b)
	if x < y {
		x, y = y, x
	}
	return (x + .05) / (y + .05)
}
func TestPickerDetailsAreKeyboardReadableWithoutExecuting(t *testing.T) {
	u := navigationFixture()
	ran := false
	u.menu = &picker{title: "Inspect full action", items: []menuItem{{label: strings.Repeat("long/", 60) + "tail", detail: "full path and context", run: func() { ran = true }}}}
	u.pickerKey(uv.Key{Code: uv.KeyTab})
	if !u.menu.inspect {
		t.Fatal("Tab did not expose full text")
	}
	u.pickerKey(uv.Key{Code: uv.KeyEnter})
	if ran {
		t.Fatal("reading details executed an action")
	}
	u.pickerKey(uv.Key{Code: uv.KeyEscape})
	if u.menu == nil || u.menu.inspect || u.menu.selected != 0 {
		t.Fatal("Escape did not return to the same selection")
	}
	u.pickerKey(uv.Key{Code: uv.KeyEnter})
	if !ran {
		t.Fatal("normal selection could not execute after inspection")
	}
}
func TestNativeVisualStates(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("ST_ASCII", "")
	t.Setenv("TERM", "xterm-256color")
	cases := []struct {
		name, theme   string
		width, height int
		menu, sidebar bool
	}{
		{"terminal", "ansi", 140, 40, false, false}, {"terminal-picker", "ansi", 120, 32, true, false},
		{"dark", "dark", 140, 40, false, false}, {"light", "light", 140, 40, false, false},
		{"solo", "dark", 140, 40, false, false},
		{"picker", "dark", 120, 32, true, false}, {"narrow", "dark", 60, 20, false, false},
		{"sidebar", "dark", 60, 20, false, true}, {"plain", "plain", 100, 28, true, false},
		{"tiny", "dark", 20, 4, true, false},
		{"empty", "dark", 100, 28, false, false},
		{"loan", "dark", 140, 40, false, false},
		{"stopped", "dark", 100, 28, false, false},
		{"error", "dark", 100, 28, false, false},
		{"read-only", "dark", 100, 28, false, false},
		{"wizard", "dark", 110, 32, false, false},
		{"wizard-review", "dark", 100, 28, false, false},
		{"handoff", "dark", 100, 28, false, false},
		{"palette", "dark", 120, 36, false, false},
		{"writable", "dark", 100, 28, false, false},
		{"close", "dark", 100, 28, false, false},
		{"no-matches", "light", 80, 20, true, false},
		{"ascii", "dark", 100, 28, true, false},
		{"ansi", "ansi", 100, 28, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "ascii" {
				t.Setenv("ST_ASCII", "1")
			}
			u, s := visualFixtureLayout(t, tc.width, tc.height, tc.theme, tc.name == "solo")
			u.sidebarFocused = tc.sidebar
			if tc.menu {
				u.bufferPicker()
			}
			switch tc.name {
			case "empty":
				u.panes = map[string]*livePane{}
				u.geometry.Panes = nil
			case "read-only":
				u.readOnly = true
			case "error":
				u.message = "Control unavailable · programs stay running"
				u.panes[u.focus].err = errors.New("Connection lost · reconnect from pane actions")
			case "stopped":
				info := u.panes[u.focus].snapshot.Info
				code := 0
				info.State = "exited"
				info.ExitCode = &code
				u.panes[u.focus].snapshot.Info = info
			case "loan":
				for i := range u.data.Buffers.Buffers {
					if u.data.Buffers.Buffers[i].Buffer.WorkspaceID == "b" {
						u.data.Buffers.Buffers[i].Buffer.Loans = []buffer.Loan{{TerminalID: u.geometry.Panes[1].TerminalID, Source: buffer.Location{WorkspaceID: "b"}}}
					}
				}
			case "wizard":
				u.menu = &picker{title: "Name the branch", step: "2/5", query: "feat/instant-switch", free: func(string) {}}
			case "wizard-review":
				u.config.Programs = map[string]nativeconfig.Program{
					"agent":  {FreshArgv: []string{"codex"}},
					"editor": {FreshArgv: []string{"nvim"}},
					"shell":  {FreshArgv: []string{"zsh"}},
				}
				u.create = &createAnswers{repo: "/projects/supertree", branch: "feat/instant-switch", base: "main", tabs: []string{"agent", "editor", "shell"}}
				u.createReview()
			case "handoff":
				u.showAgentHandoff(core.AgentHandoff{Handoff: &core.AgentHandoffBody{Summary: "Buffer switching stays off the Git path.", Checks: []string{"go test ./internal/muxui", "Keyboard walkthrough in WezTerm"}, Mode: "provider_subagent", Provider: "Codex"}}, nil)
				u.menu.selected = slices.IndexFunc(u.menu.items, func(item menuItem) bool { return item.label == "Checks" })
			case "writable":
				u.view = &terminal.View{}
			case "close":
				u.panes[u.focus].target.TerminalID = "aeditor"
				u.confirmStop(false)
			case "no-matches":
				u.pickerQuery("zzzz")
			case "palette":
				u.view = &terminal.View{Claim: terminal.ViewClaim{Token: "fixture-view"}}
				u.actionMenu(false)
			}
			if err := u.paint(); err != nil {
				t.Fatal(err)
			}
			for y := 0; y < tc.height; y++ {
				for x := 0; x < tc.width; x++ {
					c := s.CellAt(x, y)
					if c == nil {
						continue
					}
					if strings.ContainsAny(c.Content, "\x1b\n\r\t") {
						t.Fatal("control byte in chrome")
					}
					if tc.theme == "plain" && c.Style.Bg != nil {
						t.Fatal("plain mode forced a background")
					}
				}
			}
			// Optional gallery exports the actual compositor cells, never user programs.
			if out := os.Getenv("ST_NATIVE_VISUAL_OUTPUT"); out != "" {
				type cell struct {
					Text, Fg, Bg string
					Width        int
					Attrs        uint8
					Underline    bool
				}
				cells := []cell{}
				hex := func(c color.Color) string {
					if c == nil {
						return ""
					}
					if index, ok := c.(ansi.IndexedColor); ok {
						return fmt.Sprintf("ansi:%d", index)
					}
					r, g, b, _ := c.RGBA()
					return fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
				}
				for y := 0; y < tc.height; y++ {
					for x := 0; x < tc.width; x++ {
						c := s.CellAt(x, y)
						cells = append(cells, cell{c.Content, hex(c.Style.Fg), hex(c.Style.Bg), c.Width, c.Style.Attrs, c.Style.Underline != 0})
					}
				}
				data, err := json.Marshal(struct {
					Width, Height int
					Cells         []cell
				}{tc.width, tc.height, cells})
				if err != nil {
					t.Fatal(err)
				}
				if err = os.MkdirAll(out, 0700); err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(filepath.Join(out, tc.name+".json"), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestPickerKeepsQueryTailVisibleAndWrapsFullUnicodeDetails(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	u, s := visualFixture(t, 40, 12, "dark")
	u.menu = &picker{title: "Search", query: strings.Repeat("a", 90) + "tail", items: []menuItem{{label: "item"}}}
	u.paintPicker(s)
	visible := ""
	for y := 0; y < u.height; y++ {
		visible += screenLine(s, y)
	}
	if !strings.Contains(visible, "tail") {
		t.Fatal("typing cursor lost the end of a long query")
	}
	text := "日本語 é 👩‍💻 / this is a very long location"
	for _, width := range []int{2, 7, 20} {
		lines := wrapChrome(text, width)
		if strings.Join(lines, "") != text {
			t.Fatal("details wrapping changed a grapheme")
		}
		for _, line := range lines {
			if ansi.StringWidth(line) > width {
				t.Fatalf("details exceeded %d cells: %q", width, line)
			}
		}
	}
}
