package terminal

import (
	"fmt"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
)

func TestUnicodeWrapPreservesWholeClustersAndCursor(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		lines       [3]string
		cursor      uv.Position
		history     []string
	}{
		{"exact fit", "ab界X", [3]string{"ab界", "X", ""}, uv.Pos(1, 1), nil},
		{"overflow", "abc界X", [3]string{"abc", "界X", ""}, uv.Pos(3, 1), nil},
		{"pending wide wrap", "ab界", [3]string{"ab界", "", ""}, uv.Pos(3, 0), nil},
		{"combining at exact fit", "ab界́X", [3]string{"ab界́", "X", ""}, uv.Pos(1, 1), nil},
		{"widen to exact fit", "ab❤️X", [3]string{"ab❤️", "X", ""}, uv.Pos(1, 1), nil},
		{"widen across margin", "abc❤️X", [3]string{"abc", "❤️X", ""}, uv.Pos(3, 1), nil},
		{"ZWJ after wrap", "abc👩‍💻X", [3]string{"abc", "👩‍💻X", ""}, uv.Pos(3, 1), nil},
		{"bottom exact fit", "old\r\nmid\r\nab界X", [3]string{"mid", "ab界", "X"}, uv.Pos(1, 2), []string{"old"}},
		{"bottom widened cluster", "old\r\nmid\r\nabc❤️X", [3]string{"mid", "abc", "❤️X"}, uv.Pos(3, 2), []string{"old"}},
		{"bottom ZWJ continuation", "old\r\nmid\r\nabc👩‍💻X", [3]string{"mid", "abc", "👩‍💻X"}, uv.Pos(3, 2), []string{"old"}},
		{"no wrap exact fit", "\x1b[?7lab界X", [3]string{"ab X", "", ""}, uv.Pos(3, 0), nil},
		{"no wrap overflow", "\x1b[?7labc界X", [3]string{"abcX", "", ""}, uv.Pos(3, 0), nil},
		{"no wrap widening", "\x1b[?7labc❤️X", [3]string{"abcX", "", ""}, uv.Pos(3, 0), nil},
		{"cursor control after wide", "ab界\x1b[1;1HX", [3]string{"Xb界", "", ""}, uv.Pos(1, 0), nil},
		{"cursor control before continuation", "abc❤\x1b[1;1H️X", [3]string{"Xbc❤", "", ""}, uv.Pos(1, 0), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Test every two-part split as well as separate rune and byte writes.
			// Expected cells are explicit: whole-write agreement alone can hide
			// a wrapping error shared by every delivery pattern.
			patterns := [][]string{{tc.input}}
			for split := 1; split < len(tc.input); split++ {
				patterns = append(patterns, []string{tc.input[:split], tc.input[split:]})
			}
			var bytes, runes []string
			for i := range len(tc.input) {
				bytes = append(bytes, tc.input[i:i+1])
			}
			for _, r := range tc.input {
				runes = append(runes, string(r))
			}
			patterns = append(patterns, bytes, runes)
			for pattern, chunks := range patterns {
				t.Run(fmt.Sprint(pattern), func(t *testing.T) {
					e := vt.NewEmulator(4, 3)
					defer e.Close()
					e.SetScrollbackSize(ScrollbackLines)
					for _, chunk := range chunks {
						_, _ = e.WriteString(chunk)
					}
					for y, want := range tc.lines {
						got := historyLine(e.Width(), func(x int) *uv.Cell { return e.CellAt(x, y) })
						if got != want {
							t.Fatalf("row %d = %q, want %q", y, got, want)
						}
						for x := 0; x < e.Width(); x++ {
							if cell := e.CellAt(x, y); cell.Width == 2 && (x+1 >= e.Width() || e.CellAt(x+1, y).Width != 0) {
								t.Fatalf("wide cell has no continuation at %d,%d", x, y)
							}
						}
					}
					if got := e.CursorPosition(); got != tc.cursor {
						t.Fatalf("cursor = %v, want %v", got, tc.cursor)
					}
					if got := e.ScrollbackLen(); got != len(tc.history) {
						t.Fatalf("history rows = %d, want %d", got, len(tc.history))
					}
					for y, want := range tc.history {
						line := e.Scrollback().Line(y)
						if got := historyLine(len(line), func(x int) *uv.Cell { return &line[x] }); got != want {
							t.Fatalf("history row %d = %q, want %q", y, got, want)
						}
					}
				})
			}
		})
	}
}

func TestUnicodeWrapDoesNotRestoreStaleTailAfterMutation(t *testing.T) {
	for _, resize := range []bool{false, true} {
		t.Run(fmt.Sprint(resize), func(t *testing.T) {
			e := vt.NewEmulator(4, 3)
			defer e.Close()
			_, _ = e.WriteString("abc❤")
			want := "abcZ"
			if resize {
				e.Resize(5, 3)
				want = "abc❤X"
			} else {
				e.SetCell(3, 0, &uv.Cell{Content: "Z", Width: 1})
			}
			_, _ = e.WriteString("️X")
			got := historyLine(e.Width(), func(x int) *uv.Cell { return e.CellAt(x, 0) })
			if got != want || strings.Contains(e.String(), "❤️") {
				t.Fatalf("continuation restored stale cell after mutation: %q", e.String())
			}
			cursor, nextRow := uv.Pos(1, 1), "X"
			if resize {
				cursor, nextRow = uv.Pos(4, 0), ""
			}
			if got := historyLine(e.Width(), func(x int) *uv.Cell { return e.CellAt(x, 1) }); got != nextRow || e.CursorPosition() != cursor {
				t.Fatalf("continuation changed rows/cursor after mutation: row=%q cursor=%v", got, e.CursorPosition())
			}
		})
	}
}
