package muxui

import (
	"strings"
	"testing"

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
