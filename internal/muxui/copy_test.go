package muxui

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/terminal"
)

func TestCopySelectionPreservesWholeGraphemesInEitherDirection(t *testing.T) {
	v := &copyView{}
	v.loaded(&terminal.History{Lines: []string{"a界é👩‍💻z", "second", "", "last"}})
	if v.selected() != "last" {
		t.Fatal("default copy should select current line")
	}
	v.cursor = copyPoint{0, 1}
	a := copyPoint{0, 3}
	v.anchor = &a
	if got := v.selected(); got != "界é👩‍💻" {
		t.Fatalf("reverse selection split grapheme: %q", got)
	}
	v.cursor = copyPoint{1, 2}
	if got := v.selected(); got != "👩‍💻z\nsec" {
		t.Fatalf("multiline selection: %q", got)
	}
}

func TestFrozenSearchUsesGraphemeBoundariesAndDoesNotSendInput(t *testing.T) {
	u := navigationFixture()
	p := &livePane{queue: make(chan paneInput, 16)}
	u.panes[u.focus] = p
	v := &copyView{}
	v.loaded(&terminal.History{Lines: []string{"first 界é", "again 界é", "last"}})
	u.copy = v
	u.key(uv.Key{Code: '/'})
	v.searchText("界é")
	if len(v.matches) != 2 || v.cursor.row != 0 {
		t.Fatal("Unicode search failed", v.matches, v.cursor)
	}
	u.key(uv.Key{Code: uv.KeyEnter})
	u.key(uv.Key{Code: 'n'})
	if v.cursor.row != 1 {
		t.Fatal("next match")
	}
	for _, event := range decodedInput(t, strings.NewReader("N")) {
		u.key(event.(uv.KeyPressEvent).Key())
	}
	if v.cursor.row != 0 {
		t.Fatal("previous match")
	}
	u.key(uv.Key{Code: '/'})
	v.query = "e"
	v.search()
	if len(v.matches) != 0 {
		t.Fatal("matched half a combining grapheme")
	}
	u.key(uv.Key{Code: uv.KeyEscape})
	if u.copy == nil || v.cursor.row != 0 || len(p.queue) != 0 {
		t.Fatal("search cancel exited copy or sent input")
	}
}

func TestCopyHistoryEndsUseRealDecodedShiftKeys(t *testing.T) {
	u := navigationFixture()
	p := &livePane{queue: make(chan paneInput, 8)}
	u.panes[u.focus] = p
	v := &copyView{}
	v.loaded(&terminal.History{Lines: []string{"first", "middle", "last"}})
	u.copy = v
	for _, text := range []string{"g", "G", "g", "\x1b[103;2u"} {
		for _, event := range decodedInput(t, strings.NewReader(text)) {
			u.key(event.(uv.KeyPressEvent).Key())
		}
		want := 2
		if text == "g" {
			want = 0
		}
		if v.cursor.row != want || u.copy != v || len(p.queue) != 0 {
			t.Fatalf("%q: row %d, want %d; copy=%v input=%d", text, v.cursor.row, want, u.copy != nil, len(p.queue))
		}
	}
}

func TestCopyKeyboardNeverSendsToLiveProgramAndRemainsEscapable(t *testing.T) {
	u := navigationFixture()
	p := &livePane{queue: make(chan paneInput, 16)}
	u.panes[u.focus] = p
	v := &copyView{}
	v.loaded(&terminal.History{Lines: []string{"first", "second"}})
	u.copy = v
	for _, k := range []uv.Key{{Code: 'x'}, {Code: 'w', Mod: uv.ModAlt}, {Code: uv.KeyPgUp}, {Code: ' '}, {Code: uv.KeyRight}} {
		u.key(k)
	}
	if len(p.queue) != 0 || u.menu != nil || u.workspace != "a" || u.copy != v {
		t.Fatal("copy navigation leaked to child/workspace")
	}
	if v.selected() != "fi" {
		t.Fatal("keyboard selection", v.selected())
	}
	u.key(uv.Key{Code: 'g', Mod: uv.ModCtrl})
	if u.copy != nil || len(p.queue) != 0 {
		t.Fatal("cancel sent input")
	}
	u.copy = &copyView{} // loading/error state is also escapable
	u.key(uv.Key{Code: uv.KeyEscape})
	if u.copy != nil {
		t.Fatal("cannot cancel a pending history read")
	}
}

func TestCopyClipboardIsExplicitBoundedAndEncoded(t *testing.T) {
	var out bytes.Buffer
	text := "界é\n\x1b]52;c;untrusted\a"
	if err := copyClipboard(&out, text); err != nil {
		t.Fatal(err)
	}
	want := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\a"
	if out.String() != want {
		t.Fatal("clipboard payload escaped encoding")
	}
	out.Reset()
	if err := copyClipboard(&out, strings.Repeat("x", 64<<10+1)); err == nil || out.Len() != 0 {
		t.Fatal("oversize copy emitted output")
	}
	if err := copyClipboard(failedCopyWriter{}, "text"); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal("lost clipboard write error", err)
	}
	f, err := os.CreateTemp(t.TempDir(), "clipboard")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	u := navigationFixture()
	u.outer = &outer{output: f}
	v := &copyView{}
	v.loaded(&terminal.History{Lines: []string{"selected"}})
	u.copy = v
	u.key(uv.Key{Code: 'y'})
	if u.copy != nil || !strings.Contains(u.message, "sent") {
		t.Fatal("copy did not return live")
	}
	data, _ := os.ReadFile(f.Name())
	if string(data) != "\x1b]52;c;c2VsZWN0ZWQ=\a" {
		t.Fatal("wrong clipboard content")
	}
}

type failedCopyWriter struct{}

func (failedCopyWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestCopyPaintClipsWideSelectionAndResize(t *testing.T) {
	u := navigationFixture()
	var out bytes.Buffer
	s := uv.NewTerminalScreen(&out, uv.Environ{"TERM=xterm-256color"})
	u.outer = &outer{screen: s}
	v := &copyView{}
	v.loaded(&terminal.History{Lines: []string{strings.Repeat("界", 100) + "é👩‍💻", ""}})
	u.copy = v
	v.cursor = copyPoint{0, 101}
	for _, width := range []int{80, 12, 1, 100} {
		u.width, u.height = width, 8
		_ = s.Resize(width, 8)
		u.paintCopy(s)
		if v.left < 0 {
			t.Fatal("negative scroll")
		}
		for x := 0; x < width; x++ {
			if c := s.CellAt(x, 1); c != nil && c.Width > width-x {
				t.Fatal("wide cell crossed edge")
			}
		}
	}
}

func TestFocusTracksKeyboardOwnershipIncludingCopyAndSidebar(t *testing.T) {
	u := navigationFixture()
	left, right := &livePane{queue: make(chan paneInput, 16)}, &livePane{queue: make(chan paneInput, 16)}
	u.panes["left"], u.panes["right"] = left, right
	u.syncFocus()
	if *(<-left.queue).focused || !*(<-right.queue).focused {
		t.Fatal("wrong focused pane")
	}
	u.copy = &copyView{}
	u.syncFocus()
	if *(<-right.queue).focused {
		t.Fatal("copy overlay left program focused")
	}
	u.copy = nil
	u.outerBlurred = true
	u.syncFocus()
	if len(right.queue) != 0 {
		t.Fatal("repeated blur")
	}
	u.outerBlurred = false
	u.syncFocus()
	if !*(<-right.queue).focused {
		t.Fatal("return to child lost focus")
	}
	u.sidebarFocused = true
	u.syncFocus()
	if *(<-right.queue).focused {
		t.Fatal("sidebar did not blur")
	}
}
