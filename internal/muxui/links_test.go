package muxui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/terminal"
)

func TestLinkRenderingFollowsGraphemesAndPaneBounds(t *testing.T) {
	_, screen := visualFixture(t, 120, 32, "dark")
	area := uv.Rect(5, 2, 34, 10)
	lines := []string{
		"界 (https://example.test/p(a)).",
		"read https://example.test/a/longer",
		"/path?a=b&k=2#end!",
		"localhost:3000 www.example.test",
		"127.0.0.1:80 [::1]:9000",
		"file:///tmp/file.go#L5",
		"unsafe javascript:alert(1)",
		"named and https://label.test",
		"nothttps://blocked.test",
		"src/main.go:42:7: error at 11:43",
	}
	for i, line := range lines {
		putText(screen, area.Min.X, area.Min.Y+i, area.Dx(), line)
	}
	putText(screen, area.Min.X+area.Dx(), area.Min.Y+1, 10, "neighbor")
	special := uv.Style{Attrs: uv.AttrBold, Underline: uv.UnderlineDouble}
	screen.CellAt(12, 2).Style = special
	f := terminal.Screen{Links: []terminal.Hyperlink{
		{Row: 7, Start: 0, End: 5, URL: "https://named.test/a;b"},
		{Row: 7, Start: 10, End: 28, URL: "file:///tmp/file"},
		{Row: 6, Start: 0, End: 6, URL: "javascript:alert(1)"},
	}}
	src := selectionSource{area: area, frame: &f}
	src.paintLinks(screen)
	if screen.CellAt(12, 2).Style != special {
		t.Fatal("link decoration replaced the program's style")
	}
	for _, tc := range []struct {
		row, x int
		target string
	}{
		{0, 4, "https://example.test/p(a)"}, {0, 28, "https://example.test/p(a)"}, {0, 29, ""},
		{1, 5, "https://example.test/a/longer/path?a=b&k=2#end"}, {1, 34, ""},
		{2, 9, "https://example.test/a/longer/path?a=b&k=2#end"},
		{3, 0, "http://localhost:3000"}, {3, 16, "https://www.example.test"},
		{4, 1, "http://127.0.0.1:80"}, {4, 14, "http://[::1]:9000"},
		{5, 0, ""}, {6, 0, ""}, {6, 9, ""}, {7, 2, "https://named.test/a;b"}, {7, 14, ""}, {8, 5, ""},
	} {
		c := screen.CellAt(area.Min.X+tc.x, area.Min.Y+tc.row)
		if c.Link.URL != tc.target || c.Link.Params != "" {
			t.Errorf("row %d, column %d (%q) links to %q, want %q", tc.row, tc.x, c.Content, c.Link.URL, tc.target)
		}
	}
	for _, row := range []int{5, 7, 9} {
		if screen.CellAt(area.Min.X+14, area.Min.Y+row).Style.Underline == uv.UnderlineNone {
			t.Error("file link was not indicated")
		}
	}
	if screen.CellAt(area.Min.X+29, area.Min.Y+9).Style.Underline != uv.UnderlineNone {
		t.Error("decorated a time as a file reference")
	}
}

func TestLinkScanBoundsWorkOnDenseLogs(t *testing.T) {
	cells := []uv.Cell{{Content: ":", Width: 1}, {Content: "1", Width: 1}}
	reads := 0
	markVisibleLinks(120, 36, func(i int) *uv.Cell {
		reads++
		return &cells[i%2]
	}, func(int, string) { t.Fatal("linked colon-separated numbers") })
	if reads > 4*120*36 {
		t.Fatal("repeatedly rescanned an overlong token", reads)
	}
}

func TestLinkClickUsesDisplayedSnapshotAndPreservesSelection(t *testing.T) {
	u, _, p, wheel := wheelFixture(t)
	check := selectionClipboard(t, u.outer)
	target := "https://example.test/displayed"
	p.snapshot.Screen.Links = []terminal.Hyperlink{{Row: 1, Start: 2, End: 5, URL: target}}
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	o := u.outer
	start := uv.Mouse{Button: uv.MouseLeft, X: wheel.X + 2, Y: wheel.Y + 1}
	release := uv.MouseReleaseEvent(start)
	for _, mod := range []uv.KeyMod{0, uv.ModCtrl, uv.ModSuper} {
		m := start
		m.Mod = mod
		o.selectionEvent(uv.MouseClickEvent(m))
		if got := o.clickedLink(uv.MouseReleaseEvent(m)); got != target {
			t.Errorf("mod %v: %q", mod, got)
		}
		o.selectionEvent(uv.MouseReleaseEvent(m))
	}
	for _, event := range []uv.Event{
		uv.BlurEvent{}, uv.KeyPressEvent{Code: 'x'}, uv.PasteEvent{}, wheel,
		uv.MouseMotionEvent{Button: uv.MouseLeft, X: start.X + 1, Y: start.Y},
	} {
		o.selectionEvent(uv.MouseClickEvent(start))
		o.selectionEvent(event)
		if ref := o.clickedLink(release); ref != "" {
			t.Errorf("opened after %T", event)
		}
		o.selectionEvent(release)
	}
	check("")
	o.selectionEvent(uv.MouseClickEvent(start))
	end := uv.MouseReleaseEvent{Button: uv.MouseLeft, X: start.X + 2, Y: start.Y}
	if o.clickedLink(end) != "" {
		t.Fatal("drag followed a link")
	}
	o.selectionEvent(end)
	check("You")
	t.Setenv("SSH_CONNECTION", "fixture")
	u.paneClickEvent(uv.MouseClickEvent(start))
	o.selectionEvent(uv.MouseClickEvent(start))
	next := *p.snapshot
	next.Screen.Links = nil
	p.snapshot = &next
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if ref := o.clickedLink(release); ref != target {
		t.Errorf("redraw changed link under mouse to %q", ref)
	}
	if !u.followLink(release) || !strings.Contains(u.message, "SSH") || o.drag != nil || u.press.pane != nil || u.focus != "right" {
		t.Fatal("link click changed focus, launched remotely or left a stale gesture", u.message)
	}
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if c := o.screen.CellAt(start.X, start.Y); c.Link.URL != "" {
		t.Fatal("stale link survived release")
	}
	check("You")
}

func TestLinksInScrolledAndCopyView(t *testing.T) {
	u, screen, p, wheel := wheelFixture(t)
	h := &terminal.History{TerminalID: p.placement.TerminalID, Columns: p.snapshot.Screen.Columns, Lines: make([]string, p.snapshot.Screen.Height+6)}
	h.Lines[4] = "界  Go back"
	h.Links = []terminal.Hyperlink{{Row: 4, Start: 4, End: 11, URL: "https://example.test/back"}}
	u.scrollPane(wheel)
	u.finishScroll(&copyReply{paneID: "left", scroll: p.scroll, history: h})
	verify := func(x, y int) {
		t.Helper()
		if err := u.paint(); err != nil {
			t.Fatal(err)
		}
		m := uv.Mouse{X: x, Y: y, Button: uv.MouseLeft}
		u.outer.selectionEvent(uv.MouseClickEvent(m))
		if target := screen.CellAt(x, y).Link.URL; target != h.Links[0].URL || u.outer.clickedLink(uv.MouseReleaseEvent(m)) != target {
			t.Fatalf("history link %q missing or not clickable at %d,%d: %q", target, x, y, screenLine(screen, y))
		}
		u.outer.selectionEvent(uv.MouseReleaseEvent(m))
	}
	verify(wheel.X+4, wheel.Y+1)
	u.copy = &copyView{history: h, top: 3, left: 3, cursor: copyPoint{4, 3}}
	verify(1, 2)
	u.copy.searching = true
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if len(u.outer.selectable) != 0 || screen.CellAt(1, 2).Link.URL != "" {
		t.Fatal("search left an active link behind")
	}
}

func TestLinksPrintedWhileSidebarFocusedSurviveCanvasReuse(t *testing.T) {
	u, screen, p, wheel := wheelFixture(t)
	u.sidebarFocused = true
	for i, r := range "https://example.test/printed" {
		p.snapshot.Screen.Cells[i] = terminal.Cell{Text: string(r), Width: 1}
	}
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if len(u.outer.selectable) != 0 {
		t.Fatal("pane captured clicks while the sidebar owned input")
	}
	u.sidebarFocused = false
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	if link := screen.CellAt(wheel.X, wheel.Y).Link.URL; link != "https://example.test/printed" {
		t.Fatal("reused a pane without restoring links", link)
	}
}

func TestFileReferenceAtClick(t *testing.T) {
	for _, tc := range []struct {
		text string
		col  int
		want fileLocation
	}{
		{"界 src/main.go:42:7: error", 5, fileLocation{"src/main.go", 42, 7}},
		{"“src/main.go#L42-L54”", 5, fileLocation{"src/main.go", 42, 0}},
		{"see `some dir/foo.go`:42", 14, fileLocation{"some dir/foo.go", 42, 0}},
		{"at \"some dir/it's.go:37\"", 12, fileLocation{"some dir/it's.go", 37, 0}},
		{"@[name.ts](src/[id]/name.ts#L3C2)", 4, fileLocation{"src/[id]/name.ts", 3, 2}},
		{"(src/[id]/index.tsx(42,9)).", 12, fileLocation{"src/[id]/index.tsx", 42, 9}},
		{"[id]/(auth)/page.tsx:7", 4, fileLocation{"[id]/(auth)/page.tsx", 7, 0}},
		{"file:///tmp/dir%20name/a.go#L5", 10, fileLocation{"/tmp/dir name/a.go", 5, 0}},
		{"open @README.md.", 8, fileLocation{"README.md", 0, 0}},
	} {
		line := make(uv.Line, 72)
		historyRow(line, &terminal.History{Lines: []string{tc.text}}, 0, 0)
		ref := fileReferenceAt([]uv.Line{line}, 0, tc.col)
		if loc, ok := parseFileLocation(ref); !ok || loc != tc.want {
			t.Errorf("%q -> %q -> %+v, want %+v", tc.text, ref, loc, tc.want)
		}
	}
	rows := []uv.Line{nil, make(uv.Line, 12), make(uv.Line, 12)}
	h := &terminal.History{Lines: []string{"see src/file", ".go:42 done"}}
	for i := range h.Lines {
		historyRow(rows[i+1], h, i, 0)
	}
	for _, row := range []int{1, 2} {
		if ref := fileReferenceAt(rows, row, 5); ref != "src/file.go:42" {
			t.Errorf("wrapped path at row %d: %q", row, ref)
		}
	}
	if ref := fileReferenceAt(rows, 2, 6); ref != "" {
		t.Fatal("blank was clickable", ref)
	}
	src := selectionSource{area: uv.Rect(0, 0, 12, 2), frame: &terminal.Screen{Links: []terminal.Hyperlink{{Row: 1, Start: 0, End: 3, URL: "file:///tmp/file.go"}}}}
	o := outer{selectable: []selectionSource{src}, drag: &mouseSelection{selectionSource: src, rows: rows[1:], anchor: 12}}
	if ref := o.clickedLink(uv.MouseReleaseEvent{Button: uv.MouseLeft, Y: 1}); ref != "file:///tmp/file.go:42" {
		t.Errorf("lost position on a linked file label: %q", ref)
	}
	for _, ref := range []string{"file://other-host/path", "file:///tmp/x%00", "/tmp/a\x1b[2J", "a.go:0", "a.go:999999999999999999999", "vscode://command/run", ":42"} {
		if _, ok := parseFileLocation(ref); ok {
			t.Errorf("accepted %q", ref)
		}
	}
}

func TestFileLinkResolvesFromOwningPane(t *testing.T) {
	u, _, p, wheel := wheelFixture(t)
	root := t.TempDir()
	cwd := filepath.Join(root, "launch")
	name := "main.go"
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, cwd} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	loc := fileLocation{name, 42, 3}
	if got, ok := loc.resolve(root, cwd); !ok || got.path != filepath.Join(cwd, name) {
		t.Fatal("did not prefer the program directory", got)
	}
	if err := os.Remove(filepath.Join(cwd, name)); err != nil {
		t.Fatal(err)
	}
	if got, ok := loc.resolve(root, cwd); !ok || got.path != filepath.Join(root, name) {
		t.Fatal("did not find worktree-relative path", got)
	}
	if _, ok := (fileLocation{path: cwd}).resolve(root, cwd); ok {
		t.Fatal("opened directory")
	}
	owner := u.workspaces["b"]
	owner.Path = root
	u.workspaces["b"] = owner
	for i, info := range u.data.Host.Terminals {
		if info.TerminalID == p.placement.TerminalID {
			u.data.Host.Terminals[i].WorkspaceID = owner.ID
		}
	}
	u.config.Programs = map[string]nativeconfig.Program{"edit": {Role: "editor", FreshArgv: []string{"true"}, Cwd: "."}}
	u.view = &terminal.View{}
	for i, r := range "main.go:42:3" {
		p.snapshot.Screen.Cells[i] = terminal.Cell{Text: string(r), Width: 1}
	}
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	m := uv.Mouse{Button: uv.MouseLeft, X: wheel.X + 2, Y: wheel.Y}
	click := func() bool {
		u.outer.selectionEvent(uv.MouseClickEvent(m))
		return u.followLink(uv.MouseReleaseEvent(m))
	}
	u.readOnly = true
	if !click() || u.foregroundEdit != nil || !strings.Contains(u.message, "writable") {
		t.Fatal("read-only click opened editor or lacked feedback", u.message)
	}
	u.readOnly = false
	if !click() || u.foregroundEdit == nil || u.focus != "right" {
		t.Fatal("file click missed the owner or stole focus", u.message)
	}
	u.foregroundEdit = nil
	u.pending = true
	if click() || u.foregroundEdit != nil {
		t.Fatal("opened file with an action pending")
	}
}

func TestEditorReceivesLiteralFileAndPosition(t *testing.T) {
	loc := fileLocation{"/tmp/a $(touch x) '\"b.go", 42, 9}
	for name, want := range map[string][]string{
		"/usr/bin/nvim": {"+call cursor(42,9)", "--", loc.path},
		"code":          {"--goto", loc.path + ":42:9"},
		"nano":          {"+42,9", loc.path},
		"hx":            {loc.path + ":42:9"},
		"custom":        {"+42", loc.path},
	} {
		if got := loc.args(name); !slices.Equal(got, want) {
			t.Errorf("%s received %q", name, got)
		}
	}
	loc.line, loc.column = 0, 0
	if got := loc.args("code"); !slices.Equal(got, []string{loc.path}) {
		t.Fatal("plain file got a position", got)
	}
}

func TestBrowserOpenerFailureAndUnsafeTargets(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	o := &outer{ctx: ctx, events: make(chan uv.Event, 1)}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for _, key := range []string{"SSH_TTY", "SSH_CONNECTION", "SSH_CLIENT"} {
		t.Setenv(key, "")
	}
	for _, ref := range []string{"file:///etc/passwd", "javascript:alert(1)", "https://user:pw@invalid.test"} {
		if msg := o.openWeb(ref); !strings.Contains(msg, "Unsupported") {
			t.Errorf("sent %q to opener", ref)
		}
	}
	ref := "https://example.test/?private=value"
	if msg := o.openWeb(ref); msg == "" || strings.Contains(msg, "private") {
		t.Error("missing or unsafe launch error", msg)
	}
	for _, name := range []string{"open", "xdg-open"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if msg := o.openWeb(ref); msg != "" {
		t.Fatal(msg)
	}
	select {
	case event := <-o.events:
		if repaint, msg := o.selectionEvent(event); !repaint || msg == "" || strings.Contains(msg, "private") {
			t.Fatal("unsafe browser failure", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("browser failure was silent")
	}
}
