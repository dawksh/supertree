package muxui

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workspace"
)

func navigationFixture() *workspaceUI {
	makeDoc := func(id string) buffer.Document {
		return buffer.Document{Version: 1, WorkspaceID: id, Tabs: []buffer.Tab{{ID: "agent", Name: "Agent", Root: "split", Nodes: []buffer.Node{{ID: "left", Kind: "pane", TerminalID: id + "agent"}, {ID: "right", Kind: "pane", TerminalID: id + "editor"}, {ID: "split", Kind: "split", Axis: "columns", Ratio: 50, Children: []string{"left", "right"}}}}, {ID: "shell", Name: "Shell", Root: "shell-pane", Nodes: []buffer.Node{{ID: "shell-pane", Kind: "pane", TerminalID: id + "shell"}}}}}
	}
	u := &workspaceUI{ctx: context.Background(), workspace: "a", tab: "agent", focus: "right", width: 120, height: 30, data: core.NativeSession{Buffers: core.Buffers{Buffers: []core.SavedBuffer{{Revision: 1, Buffer: makeDoc("b")}, {Revision: 1, Buffer: makeDoc("a")}}}}, workspaces: map[string]workspace.Workspace{"a": {ID: "a", RepositoryPath: "/repo", Path: "/repo/main", Label: "main", Branch: "main", State: "available"}, "b": {ID: "b", RepositoryPath: "/repo", Path: "/repo/second", Label: "second", Branch: "feature", State: "missing"}}, panes: map[string]*livePane{}, requests: make(chan func() workspaceReply, 1), replies: make(chan workspaceReply, 2)}
	u.keys, _ = buildKeymap(nativeconfig.Config{})
	return u
}

func TestUnopenedWorktreeComesAfterExistingBuffersAndRequiresWritableView(t *testing.T) {
	u := navigationFixture()
	u.workspaces["c"] = workspace.Workspace{ID: "c", RepositoryPath: "/repo", Path: "/repo/c", Label: "delegated", Managed: true, Kind: "linked", State: "available"}
	u.bufferPicker()
	if len(u.menu.items) != 4 || u.menu.items[3].label != "delegated" || u.menu.items[3].disabled == "" {
		t.Fatalf("picker did not put the disabled unopened worktree after buffers: %+v", u.menu.items)
	}
	u.sidebarFocused, u.sidebarSelection = true, "c"
	u.sidebarKey(uv.Key{Code: uv.KeyEnter})
	if u.workspace != "a" || len(u.requests) != 0 || !strings.Contains(u.message, "Writable view required") {
		t.Fatal("sidebar tried to start a worktree without a writable view")
	}
}

func TestTakeoverIsExplicitConfirmedAndUnavailableToReadOnlyClients(t *testing.T) {
	u := navigationFixture()
	u.dispatch("view.takeover")
	if u.menu == nil || len(u.menu.items) != 2 || u.menu.items[0].label != "Cancel" || !strings.Contains(u.menu.title, "Disconnect") {
		t.Fatal("takeover did not ask for an explicit decision")
	}
	u.pickerQuery("take over")
	u.key(uv.Key{Code: uv.KeyEnter})
	if u.menu != nil || u.viewEpoch != 0 || len(u.requests) != 0 {
		t.Fatal("default choice took over a writer")
	}
	u.readOnly = true
	u.dispatch("view.takeover")
	if u.menu != nil || !strings.Contains(u.message, "Read-only") || u.viewEpoch != 0 {
		t.Fatal("read-only client could escalate to a writer")
	}
	keys, err := buildKeymap(nativeconfig.Config{Bindings: map[string]string{"view.takeover": "ctrl+t"}})
	if err != nil || keys.keys[keyName(uv.Key{Code: 't', Mod: uv.ModCtrl})] != "view.takeover" {
		t.Fatal("takeover is not available through the semantic binding catalog", err)
	}
}
func TestReturningLoanKeepsFocusOnAUsablePane(t *testing.T) {
	u := navigationFixture()
	u.data.Host.Terminals = []terminal.Info{{TerminalID: "editor", State: "running"}}
	u.focus = "returned-loan"
	tab := buffer.Tab{Root: "root", Nodes: []buffer.Node{
		{ID: "root", Kind: "split", Children: []string{"holder", "split"}},
		{ID: "holder", Kind: "placeholder", TerminalID: "lent"},
		{ID: "split", Kind: "split", Children: []string{"stopped", "live"}},
		{ID: "stopped", Kind: "pane", TerminalID: "inactive"},
		{ID: "live", Kind: "pane", TerminalID: "editor"},
	}}
	if got := u.focusAfterReturn(tab); got != "live" {
		t.Fatalf("return sent focus to %q with a running survivor", got)
	}
	u.focus = "holder"
	tab.Nodes[1].Kind = "pane"
	if got := u.focusAfterReturn(tab); got != "holder" {
		t.Fatalf("return from a source holder sent focus to %q", got)
	}
}

func TestNavigationRestoresFocusAndUsesStableOrderWithoutCore(t *testing.T) {
	u := navigationFixture()
	u.selectBuffer("b")
	if u.workspace != "b" || u.tab != "agent" || u.focus != "left" {
		t.Fatal("first selection did not use first leaf")
	}
	u.focus = "right"
	u.chooseTab("shell")
	u.selectBuffer("a")
	if u.tab != "agent" || u.focus != "right" {
		t.Fatal("return lost original pane focus")
	}
	u.lastBuffer()
	if u.workspace != "b" || u.tab != "shell" || u.focus != "shell-pane" {
		t.Fatal("MRU return lost tab or pane")
	}
	u.chooseTab("agent")
	if u.focus != "right" {
		t.Fatal("tab switching lost focus")
	}
	u.cycleBuffer(-1)
	if u.workspace != "a" {
		t.Fatal("buffer cycle followed document IDs instead of sidebar order")
	}
	if len(u.requests) != 0 {
		t.Fatal("cached navigation queued a control mutation")
	}
}
func TestPickerSearchAndCancellationNeverSendChildInput(t *testing.T) {
	u := navigationFixture()
	p := &livePane{queue: make(chan paneInput, 8)}
	u.panes[u.focus] = p
	u.bufferPicker()
	u.pickerQuery("feature")
	visible := u.menu.visible()
	if len(visible) != 1 || !strings.Contains(u.menu.items[visible[0]].label, "second") {
		t.Fatal("picker did not filter cached branch names")
	}
	u.key(uv.Key{Code: uv.KeyEscape})
	if u.menu != nil || u.workspace != "a" || u.focus != "right" || len(p.queue) != 0 {
		t.Fatal("cancel changed selection or forwarded query input")
	}
	u.bufferPicker()
	u.pickerQuery("/repo/second")
	u.key(uv.Key{Code: uv.KeyEnter})
	if u.workspace != "b" {
		t.Fatal("path typeahead did not select buffer")
	}
}

func TestBufferPickerShowsRepositoryOnlyWhenNeeded(t *testing.T) {
	u := navigationFixture()
	u.bufferPicker()
	for _, item := range u.menu.items {
		if strings.Contains(item.meta, "repo") || item.meta == "available" {
			t.Fatal("single-repository picker repeats routine metadata")
		}
	}
	w := u.workspaces["b"]
	w.RepositoryPath = "/other-project"
	u.workspaces["b"] = w
	u.bufferPicker()
	foundCurrent, foundOther := false, false
	for _, item := range u.menu.items {
		if strings.Contains(item.search, "/repo/main") {
			foundCurrent = strings.Contains(item.meta, "repo")
		}
		if strings.Contains(item.search, "/repo/second") {
			foundOther = strings.Contains(item.meta, "other-project") && strings.Contains(item.meta, "missing")
		}
	}
	if !foundCurrent || !foundOther {
		t.Fatal("compact picker hid repository identity or missing-worktree state")
	}
}
func TestDefaultKeysPreserveControlInputAndUnboundMeta(t *testing.T) {
	u := navigationFixture()
	p := &livePane{queue: make(chan paneInput, 8)}
	u.panes[u.focus] = p
	keys := []uv.Key{{Code: 'a', Mod: uv.ModCtrl}, {Code: 'c', Mod: uv.ModCtrl}, {Code: 't', Mod: uv.ModAlt}, {Code: uv.KeyEscape}}
	for _, k := range keys {
		u.key(k)
	}
	for _, expected := range keys {
		if actual := (<-p.queue).key; actual == nil || actual.Code != expected.Code || actual.Mod != expected.Mod {
			t.Fatal("ordinary input became a workspace action")
		}
	}
	if u.prefixPending {
		t.Fatal("default enabled a prefix")
	}
}
func TestEffectiveBindingsAndExplicitPrefixPassThrough(t *testing.T) {
	config := nativeconfig.Config{Bindings: map[string]string{"buffer.pick": "ctrl+b"}, Keyboard: nativeconfig.Keyboard{Prefix: "ctrl+x"}}
	keys, err := buildKeymap(config)
	if err != nil {
		t.Fatal(err)
	}
	u := navigationFixture()
	u.keys = keys
	p := &livePane{queue: make(chan paneInput, 8)}
	u.panes[u.focus] = p
	u.key(uv.Key{Code: 'b', Mod: uv.ModCtrl})
	if u.menu == nil {
		t.Fatal("configured direct key did not dispatch")
	}
	u.key(uv.Key{Code: uv.KeyEscape})
	u.key(uv.Key{Code: 'x', Mod: uv.ModCtrl})
	u.key(uv.Key{Code: 'x', Mod: uv.ModCtrl})
	if k := (<-p.queue).key; k.Mod != uv.ModCtrl || k.Code != 'x' {
		t.Fatal("prefix repeat did not pass through")
	}
	u.key(uv.Key{Code: 'x', Mod: uv.ModCtrl})
	u.key(uv.Key{Code: 'n', Text: "n"})
	if u.tab != "shell" {
		t.Fatal("configured prefix did not invoke tab action")
	}
	u.help()
	found := false
	for _, item := range u.menu.items {
		if item.action == "buffer.pick" {
			found = strings.Contains(item.meta, "ctrl+b") && !strings.Contains(item.meta, "alt+w")
		}
	}
	if !found || u.keyHint("buffer.pick") != "C-b" {
		t.Fatal("help or footer disagrees with effective bindings")
	}
	for _, bad := range []nativeconfig.Config{{Bindings: map[string]string{"help": "", "actions": "", "detach": ""}}, {Bindings: map[string]string{"unknown": "alt+w"}}, {Bindings: map[string]string{"buffer.pick": "alt+q"}}, {Keyboard: nativeconfig.Keyboard{Prefix: "a"}}, {Bindings: map[string]string{"buffer.pick": "ctrl+x"}, Keyboard: nativeconfig.Keyboard{Prefix: "ctrl+x"}}} {
		if _, err = buildKeymap(bad); err == nil {
			t.Fatal("ambiguous binding accepted")
		}
	}
}
func TestSidebarFocusAndReadOnlyActionsAreExplicit(t *testing.T) {
	u := navigationFixture()
	u.sidebarFocused = true
	u.sidebarSelection = "a"
	u.sidebarVisible = true
	u.key(uv.Key{Code: uv.KeyDown})
	if u.workspace != "a" || u.sidebarSelection != "b" {
		t.Fatal("sidebar arrow selected buffer prematurely")
	}
	u.key(uv.Key{Code: uv.KeyEscape})
	if u.sidebarFocused || u.workspace != "a" || u.focus != "right" {
		t.Fatal("sidebar Escape lost focus")
	}
	u.readOnly = true
	u.dispatch("pane.hide")
	if len(u.requests) != 0 || !strings.Contains(u.message, "Writable") {
		t.Fatal("read-only action mutated a layout")
	}
	u.readOnly = false
	u.view = &terminal.View{Claim: terminal.ViewClaim{Token: "view"}}
	u.sidebarFocused = true
	u.dispatch("pane.stop")
	if u.menu != nil {
		t.Fatal("sidebar shortcut targeted a hidden pane")
	}
}
func TestChromeClipsAndWorksWithoutColorsOrUnicodeDecorations(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("ST_ASCII", "1")
	for _, size := range [][2]int{{1, 1}, {20, 4}, {70, 12}, {120, 40}, {481, 202}} {
		u := navigationFixture()
		if text := u.ownedText("Actions · ↑/↓"); text != "Actions | ^/v" {
			t.Fatal("ASCII mode retained Unicode decorations", text)
		}
		u.width, u.height = size[0], size[1]
		u.sidebarVisible = true
		u.sidebarFocused = true
		u.sidebarSelection = "b"
		u.help()
		screen := uv.NewScreen(u.width, u.height)
		u.paintSidebar(screen)
		u.chrome(screen, 0, 0, u.width, "Focused buffer", "active")
		if c := screen.CellAt(0, 0); c.Style.Fg != nil || c.Style.Bg != nil {
			t.Fatal("NO_COLOR chrome emitted explicit colors")
		}
		area := u.contentArea()
		if area.Width < 0 || area.Height < 0 || area.X+area.Width > u.width {
			t.Fatal("sidebar geometry exceeded terminal bounds")
		}
	}
}

func TestTabStripKeepsSelectedSlotVisibleAndPickerFitsTinyScreen(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	u := navigationFixture()
	u.width = 42
	u.height = 10
	u.sidebarVisible = false
	tabs := []buffer.Tab{}
	for i := 1; i <= 32; i++ {
		tabs = append(tabs, buffer.Tab{ID: fmt.Sprintf("tab%d", i), Name: fmt.Sprintf("program%d", i)})
	}
	for i := range u.data.Buffers.Buffers {
		if u.data.Buffers.Buffers[i].Buffer.WorkspaceID == "a" {
			u.data.Buffers.Buffers[i].Buffer.Tabs = tabs
		}
	}
	u.tab = "tab32"
	var output bytes.Buffer
	screen := uv.NewTerminalScreen(&output, uv.Environ{"TERM=xterm-256color"})
	_ = screen.Resize(u.width, u.height)
	u.paintChrome(screen)
	line := ""
	for x := 0; x < u.width; x++ {
		line += screen.CellAt(x, u.tabRow()).Content
	}
	if !strings.Contains(line, "program32") {
		t.Fatal("selected tab was scrolled out of view", line)
	}
	for _, size := range [][2]int{{1, 1}, {2, 2}, {20, 4}} {
		u.width, u.height = size[0], size[1]
		_ = screen.Resize(u.width, u.height)
		u.help()
		u.paintPicker(screen)
	}
}

func TestAsyncLayoutChangeNeverRedirectsTypingAndExplicitFocusRecovers(t *testing.T) {
	u := navigationFixture()
	p := &livePane{queue: make(chan paneInput, 8)}
	u.panes["right"] = p
	for i := range u.data.Buffers.Buffers {
		saved := &u.data.Buffers.Buffers[i]
		if saved.Buffer.WorkspaceID == "a" {
			next, err := buffer.Edit(saved.Buffer, buffer.Change{Operation: "hide", TabID: "agent", PaneID: "right"})
			if err != nil {
				t.Fatal(err)
			}
			saved.Buffer = next
			saved.Revision++
		}
	}
	u.reconcile()
	if u.focus != "right" {
		t.Fatal("background edit redirected focus")
	}
	u.key(uv.Key{Code: 'a', Text: "a"})
	if len(u.panes) != 0 || len(u.requests) != 0 {
		t.Fatal("background edit redirected typing")
	}
	u.dispatch("pane.left")
	if u.focus != "left" {
		t.Fatal("explicit focus action could not recover")
	}
}

func TestPickerListsRecentFirstAndRemembersItAcrossOpens(t *testing.T) {
	u := navigationFixture()
	extra := u.data.Buffers.Buffers[0]
	extra.Buffer.WorkspaceID = "c"
	u.data.Buffers.Buffers = append(u.data.Buffers.Buffers, extra)
	u.workspaces["c"] = workspace.Workspace{ID: "c", RepositoryPath: "/repo", Path: "/repo/third", Label: "third", Branch: "third", State: "available"}
	u.hostDir = filepath.Join(t.TempDir(), "native-host")
	u.loadRecent()
	u.selectBuffer("c")
	u.selectBuffer("b")
	u.selectBuffer("a")
	u.bufferPicker()
	order := []string{}
	for _, item := range u.menu.items[1:] {
		order = append(order, strings.Fields(item.label)[0])
	}
	if strings.Join(order, ",") != "second,third,main" || !strings.HasSuffix(u.menu.items[3].label, " ●") || u.menu.selected != 1 {
		t.Fatalf("picker order = %v (selected %d)", order, u.menu.selected)
	}
	press := uv.Key{Code: uv.KeyEnter}
	u.key(press)
	if u.workspace != "b" {
		t.Fatal("Enter did not switch back to the previous buffer")
	}
	reopened := navigationFixture()
	reopened.data = u.data
	reopened.workspaces = u.workspaces
	reopened.hostDir = u.hostDir
	reopened.workspace = "c"
	reopened.loadRecent()
	reopened.bufferPicker()
	if first := strings.Fields(reopened.menu.items[reopened.menu.selected].label)[0]; first != "second" {
		t.Fatalf("recent order lost across opens; first = %s", first)
	}
}

func TestResizeCancellationPreservesCachedLayout(t *testing.T) {
	u := navigationFixture()
	u.view = &terminal.View{Claim: terminal.ViewClaim{Token: "review-view"}}
	u.dispatch("pane.resize")
	u.resizeKey(uv.Key{Code: uv.KeyRight})
	u.resizeKey(uv.Key{Code: uv.KeyEscape})
	for _, n := range u.currentTab().Nodes {
		if n.ID == "split" && n.Ratio != 50 {
			t.Fatalf("cancelled resize changed cached ratio from 50 to %d", n.Ratio)
		}
	}
}
func TestLetterFBindingsAreValid(t *testing.T) {
	for _, key := range []string{"alt+f", "ctrl+f", "f"} {
		_, err := buildKeymap(nativeconfig.Config{Bindings: map[string]string{"buffer.pick": key}})
		if err != nil {
			t.Errorf("valid letter binding %s rejected: %v", key, err)
		}
	}
}

func TestSidebarLeavesRoomForTwoPanesAsTerminalWidens(t *testing.T) {
	u := navigationFixture()
	u.height, u.sidebarVisible = 24, true
	for _, width := range []int{61, 71, 72, 88, 89, 120} {
		u.width = width
		u.reconcile()
		if len(u.geometry.Panes) != 2 || u.geometry.Narrow || (u.workspaceLeft() > 0) != (width >= 89) {
			t.Fatalf("at %d columns, sidebar offset %d, geometry %+v", width, u.workspaceLeft(), u.geometry)
		}
	}
}

func TestFocusedNarrowSidebarOverlaysChildCells(t *testing.T) {
	u := navigationFixture()
	u.width, u.height = 60, 12
	u.sidebarVisible, u.sidebarFocused = true, true
	u.sidebarSelection = "b"
	u.reconcile()
	for _, place := range u.geometry.Panes {
		cells := make([]terminal.Cell, place.Rect.Width*place.Rect.Height)
		for i := range cells {
			cells[i] = terminal.Cell{Text: "X", Width: 1}
		}
		u.panes[place.PaneID] = &livePane{placement: place, snapshot: &terminal.Snapshot{Screen: terminal.Screen{Columns: place.Rect.Width, Height: place.Rect.Height, Cells: cells}}}
	}
	var output bytes.Buffer
	screen := uv.NewTerminalScreen(&output, uv.Environ{"TERM=xterm-256color"})
	if err := screen.Resize(u.width, u.height); err != nil {
		t.Fatal(err)
	}
	u.outer = &outer{screen: screen}
	if err := u.paint(); err != nil {
		t.Fatal(err)
	}
	const firstWorktreeRow = 2
	if row := screenLine(screen, firstWorktreeRow); !strings.Contains(row, "main") || screen.CellAt(u.sidebarWidth()+1, firstWorktreeRow).Content != "X" {
		t.Fatalf("focused narrow sidebar is overwritten by child cells: %q", row)
	}
}

func TestSidebarOwnsUnknownPrefixInput(t *testing.T) {
	u := navigationFixture()
	keys, err := buildKeymap(nativeconfig.Config{Keyboard: nativeconfig.Keyboard{Prefix: "ctrl+x"}})
	if err != nil {
		t.Fatal(err)
	}
	u.keys = keys
	u.sidebarVisible = true
	u.sidebarFocused = true
	p := &livePane{queue: make(chan paneInput, 8)}
	u.panes[u.focus] = p
	u.key(uv.Key{Code: 'x', Mod: uv.ModCtrl})
	u.key(uv.Key{Code: 'f', Mod: uv.ModCtrl})
	if len(p.queue) != 0 {
		t.Fatalf("sidebar leaked %d keys into the hidden child", len(p.queue))
	}
}

func TestPickerFuzzySearchPreservesOrderAcrossUnicodeAndRepeatedLetters(t *testing.T) {
	p := picker{query: "東aA", items: []menuItem{
		{label: "prefix/東京/a-a"},
		{label: "東/a"},
		{label: "東-a-a"},
		{label: "東aa"},
	}}
	if got := fmt.Sprint(p.visible()); got != "[3 2 0]" {
		t.Fatalf("wrong search matches or order: %s", got)
	}
}

func TestWorktreeSuccessDoesNotDisplaceNewerErrors(t *testing.T) {
	u := navigationFixture()
	u.showWorktreeNotice("Removed old")
	u.message = "Connection lost"
	u.clearWorktreeNotice()
	if u.message != "Connection lost" || !u.worktreeNoticeUntil.IsZero() {
		t.Fatal("expired notice erased a newer error or kept the timer alive")
	}
	u.showWorktreeNotice("Ready")
	u.selectBuffer("b")
	if u.message != "" || !u.worktreeNoticeUntil.IsZero() {
		t.Fatal("worktree switch left a stale success notice")
	}
}
