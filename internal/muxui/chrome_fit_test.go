package muxui

import (
	"strings"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/terminal"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func TestLongBranchNamesKeepBothEndsAcrossFocusChanges(t *testing.T) {
	for _, ascii := range []string{"", "1"} {
		t.Setenv("ST_ASCII", ascii)
		u, screen := visualFixture(t, 120, 24, "ansi")
		for _, id := range []string{"a", "b"} {
			w := u.workspaces[id]
			w.Branch = "feature/" + strings.Repeat("東京/", 30) + "fix-" + id
			w.Label = "supertree/" + w.Branch
			u.workspaces[id] = w
		}
		u.paintChrome(screen)
		line := screenLine(screen, 0)
		if !strings.Contains(line, "supertree / feature/") || !strings.Contains(line, "fix-a") {
			t.Fatalf("breadcrumb lost branch identity: %q", line)
		}
		sidebarLabel := func(y int) string {
			return ansi.Cut(screenLine(screen, y), sidebarLabelColumn, u.sidebarWidth())
		}
		a, b := sidebarLabel(2), sidebarLabel(4)
		for suffix, label := range map[string]string{"fix-a": a, "fix-b": b} {
			if !strings.HasPrefix(label, "feature/") || !strings.Contains(label, u.ellipsis()) || !strings.HasSuffix(strings.TrimSpace(label), suffix) {
				t.Fatalf("sidebar lost branch %s: %q", suffix, label)
			}
		}
		u.sidebarFocused, u.sidebarSelection = true, "b"
		u.paintSidebar(screen)
		if a != sidebarLabel(2) || b != sidebarLabel(4) {
			t.Fatal("names changed width when focus moved")
		}
		u.bufferPicker()
		u.paintPicker(screen)
		_, y := screen.CursorPosition()
		if row := screenLine(screen, y+2); !strings.Contains(row, "feature/") || !strings.Contains(row, "fix-b") {
			t.Fatalf("picker lost branch identity: %q", row)
		}
	}
}

func TestTabOverflowKeepsWholeNeighborsAndBothDirections(t *testing.T) {
	t.Setenv("ST_ASCII", "")
	for _, tc := range []struct {
		width  int
		active string
		want   string
	}{
		{10, "editor", "‹ 2 Nvim ›"},
		{18, "editor", " 1 Codex  2 Nvim ›"},
		{18, "shell", "‹ 2 Nvim  3 Shell "},
		{15, "agent", " 1 Codex      ›"},
	} {
		u, screen := visualFixture(t, tc.width, 16, "dark")
		u.tab = tc.active
		u.paintChrome(screen)
		if row := screenLine(screen, u.tabRow()); row != tc.want {
			t.Errorf("%d cells, active %s: got %q, want %q", tc.width, tc.active, row, tc.want)
		}
	}
}

func TestPickerKeepsFrameStillAcrossSelectionNotices(t *testing.T) {
	t.Setenv("ST_ASCII", "")
	u, screen := visualFixture(t, 56, 16, "dark")
	u.menu = &picker{title: "Menu", items: []menuItem{{label: "one"}, {label: "two", disabled: "Unavailable"}, {label: "three", resume: func() {}}}}
	footerY := -1
	for _, notice := range []string{"", "Unavailable", "Ctrl-R resume agent"} {
		if err := u.paint(); err != nil {
			t.Fatal(err)
		}
		y := 0
		for ; y < u.height && !strings.Contains(screenLine(screen, y), "Tab info"); y++ {
		}
		if y == u.height || !strings.Contains(screenLine(screen, y), "Esc cancel") {
			t.Fatalf("incomplete navigation hint at width %d", u.width)
		}
		if footerY != -1 && y != footerY {
			t.Fatalf("picker moved from %d to %d", footerY, y)
		}
		if !strings.Contains(screenLine(screen, y-1), notice) {
			t.Fatalf("lost notice %q", notice)
		}
		footerY = y
		u.pickerKey(uv.Key{Code: uv.KeyDown})
	}
}

func TestBranchEntryHintSkipsUnavailableNavigation(t *testing.T) {
	u, screen := visualFixture(t, 60, 16, "dark")
	u.create = &createAnswers{repoLabel: "supertree"}
	u.createBranch()
	u.paintPicker(screen)
	_, y := screen.CursorPosition()
	if hint := screenLine(screen, y+2); !strings.Contains(hint, "Enter continue") || !strings.Contains(hint, "Esc back") || strings.Contains(hint, "select") {
		t.Fatalf("misleading free-text hint: %q", hint)
	}
	u.pickerKey(uv.Key{Code: uv.KeyEnter})
	u.paintPicker(screen)
	if !strings.Contains(screenLine(screen, y+1), "Enter a branch name") || !strings.Contains(screenLine(screen, y+2), "Esc back") {
		t.Fatal("validation moved the hint instead of using the space below the query")
	}
}

func TestWideQueryKeepsCursorClearOfText(t *testing.T) {
	u, screen := visualFixture(t, 40, 12, "dark")
	// 32 query columns, of which 29 can hold text. A 2-cell glyph
	// intersects the cut, and the cursor still needs its own cell.
	u.menu = &picker{title: "Search", query: strings.Repeat("日", 20) + "tail"}
	u.paintPicker(screen)
	x, y := screen.CursorPosition()
	if row := screenLine(screen, y); !strings.Contains(row, "tail") || screen.CellAt(x, y).Content != " " {
		t.Fatalf("cursor at %d covered text in %q", x, row)
	}
}

func TestCompactSidebarKeepsSelectedBranch(t *testing.T) {
	u, screen := visualFixture(t, 34, 3, "dark")
	u.sidebarFocused, u.sidebarSelection = true, "b"
	u.paintSidebar(screen)
	if line := screenLine(screen, 1); !strings.Contains(line, "fix/keyboard") {
		t.Fatalf("compact sidebar hid selection: %q", line)
	}
}

func TestFooterFitsWholeBindingsAndPreservesMessages(t *testing.T) {
	for _, tc := range []struct {
		width int
		want  string
	}{
		{80, "M-w Switch M-r New M-v Split M-m Merge M-/ Keys"},
		{32, "M-w Switch M-r New M-/ Keys"},
		{22, "M-w Switch M-/ Keys"},
		{21, "M-/ Keys"},
		{14, "M-/ Keys"},
		{9, "M-/ Keys"},
		{7, ""},
	} {
		u, screen := visualFixture(t, tc.width, 18, "dark")
		u.view = &terminal.View{}
		u.paintFooter(screen, "", time.Time{})
		row := screenLine(screen, u.height-1)
		if got := strings.Join(strings.Fields(row), " "); got != tc.want {
			t.Errorf("%d columns: got %q, want %q", tc.width, got, tc.want)
		}
	}
	u, screen := visualFixture(t, 42, 16, "plain")
	var err error
	u.keys, err = buildKeymap(nativeconfig.Config{Bindings: map[string]string{"buffer.pick": "ctrl+b", "help": "", "actions": "f6"}})
	if err != nil {
		t.Fatal(err)
	}
	u.paintFooter(screen, "", time.Time{})
	y := u.height - 1
	if line := screenLine(screen, y); !strings.HasPrefix(line, " C-b Switch") || !strings.HasSuffix(line, "f6 Actions ") {
		t.Fatalf("binding fallback: %q", line)
	}
	if screen.CellAt(1, y).Style.Attrs&uv.AttrBold == 0 || screen.CellAt(5, y).Style.Attrs&uv.AttrBold != 0 {
		t.Fatal("keys need a non-colour cue in plain mode")
	}
	u.config.Footer.Activity = true
	u.data.Activity = []core.WorkspaceActivity{{WorkspaceID: "a", State: core.ActivityInput}}
	u.paintFooter(screen, "", time.Time{})
	if line := screenLine(screen, y); !strings.Contains(line, "! 1 needs input") || !strings.Contains(line, "f6 Actions") {
		t.Fatalf("lost activity or help: %q", line)
	}
	u.view = &terminal.View{}
	u.paintFooter(screen, "Saved", time.Time{})
	if row := screenLine(screen, y); !strings.Contains(row, "M-m Merge") || !strings.HasPrefix(row, " Saved ") {
		t.Fatalf("lost merge after save: %q", row)
	}
	status := "Cannot open the worktree. Check its path."
	u.paintFooter(screen, status, time.Time{})
	if got := strings.TrimSpace(screenLine(screen, y)); got != status {
		t.Fatalf("message was crowded out: %q", got)
	}
}

func TestEmptySearchOffersClearAndRestoresChoices(t *testing.T) {
	for _, width := range []int{26, 68} {
		u, screen := visualFixture(t, width, 16, "dark")
		u.bufferPicker()
		u.pickerQuery("zzzz")
		u.paintPicker(screen)
		_, y := screen.CursorPosition()
		footer := y + 2
		if width < 28 {
			footer = u.height - 1
		}
		if row := screenLine(screen, footer); !strings.Contains(row, "Ctrl-U clear") || strings.Contains(row, "Enter") {
			t.Fatalf("empty result hint: %q", row)
		}
		u.pickerKey(uv.Key{Code: 'u', Mod: uv.ModCtrl})
		u.paintPicker(screen)
		if line := screenLine(screen, y+1); !strings.Contains(line, "New worktree") {
			t.Fatalf("query did not clear: %q", line)
		}
	}
}

func TestConfirmationsKeepCancelAndShowClippedTargetInDetails(t *testing.T) {
	u, screen := visualFixture(t, 38, 18, "dark")
	title := "Remove feature/very-long-branch-name/target-123?"
	accepted := false
	u.menu = confirmation(title, nil, nil, menuItem{label: "Remove worktree", danger: true, run: func() { accepted = true }})
	u.pickerQuery("remove")
	u.pickerKey(uv.Key{Code: uv.KeyTab})
	u.paintPicker(screen)
	var lines string
	for i := 0; i < u.height; i++ {
		lines += screenLine(screen, i)
	}
	if !strings.Contains(lines, "target-123?") {
		t.Fatalf("details hid target: %s", lines)
	}
	u.pickerKey(uv.Key{Code: uv.KeyEscape})
	u.pickerKey(uv.Key{Code: uv.KeyEnter})
	if accepted || u.menu != nil {
		t.Fatal("typed text bypassed Cancel")
	}
}
