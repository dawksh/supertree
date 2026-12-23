package terminal

import (
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/vt"
)

func TestHyperlinkTargetsAreBoundedAndValidated(t *testing.T) {
	for _, target := range []string{
		"https://example.test/path;v=1?q=ABC&more#frag", "http://127.0.0.1:8080/",
		"http://[::1]:9000", "HTTPS://example.test/✳", "file:///tmp/a%20b.go#L12",
	} {
		if !ValidLinkURL(target) {
			t.Errorf("rejected link %q", target)
		}
	}
	for _, target := range []string{
		"javascript:alert(1)", "data:text/plain,hello", "ftp://example.test", "vscode://command/run",
		"https://", "http:relative", "https://:8080", "https://a:65536", "https://user:pass@host",
		"https://a/b\x1b]52;c;test\a", "https://a/b\u009c", "https://a/b\u202ed", "https://a/b c",
		"https://a\\evil.test/", "https://a/\xff", "https://a/" + strings.Repeat("x", MaxURLBytes),
		"file://remote/path", "file:relative", "file:///tmp/%00", "file:///tmp/file#%00", "file:////server/path",
	} {
		if ValidLinkURL(target) {
			t.Errorf("accepted invalid link %.64q", target)
		}
	}
}

func TestHyperlinksOnNegotiatedScreenAndHistory(t *testing.T) {
	dir, status, launch, _ := attachFixture(t, `printf 'A\033]8;id=private;https://example.test/a;b\033\\界 label\033]8;;\007!\033]0;✳ session title\007\n\033]8;;file:///tmp/foo.go#L4\007src\033]8;;javascript:alert(1)\007DONE'; exec sleep 30`)
	target := Target{launch.TerminalID, 1}
	a := attachWriter(t, dir, target)
	f := nextSnapshot(t, a, func(s Snapshot) bool { return strings.Contains(screenText(s.Screen), "DONE") })
	if f.Directory != launch.Definition.Directory {
		t.Fatal("writer did not receive its launch directory")
	}
	want := []Hyperlink{{0, 1, 9, "https://example.test/a;b"}, {1, 0, 3, "file:///tmp/foo.go#L4"}}
	if !slices.Equal(f.Screen.Links, want) || strings.Contains(screenText(f.Screen), "session title") {
		t.Fatalf("unexpected links or title in screen: %v, %q", f.Screen.Links, screenText(f.Screen))
	}
	for _, enabled := range []bool{false, true} {
		r, err := Call(context.Background(), dir, Request{Op: "history", Hyperlinks: enabled, Epoch: status.Epoch, Target: &target})
		if err != nil || r.History == nil || r.History.Lines[0] != "A界 label!" || r.History.Lines[1] != "srcDONE" {
			t.Fatalf("history text changed: %+v %v", r.History, err)
		}
		if enabled {
			if !slices.Equal(r.History.Links, []Hyperlink{want[1], want[0]}) {
				t.Fatal("lost history links", r.History.Links)
			}
		} else if r.History.Links != nil {
			t.Fatal("unrequested targets in text-only history")
		}
	}
	// A pre-link client's strict decoder must still accept a linked screen.
	conn, hello, err := dialHost(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := writeFrame(conn, Request{Op: "attach", Version: ProtocolVersion, Namespace: hello.Namespace, Epoch: hello.Epoch, ReadOnly: true, Target: &target}); err != nil {
		t.Fatal(err)
	}
	for {
		var reply Response
		if err := readFrame(conn, &reply, MaxMessage); err != nil {
			t.Fatal(err)
		}
		if reply.Attached != nil && reply.Attached.Directory != "" {
			t.Fatal("legacy reader received the launch directory")
		}
		if reply.Screen != nil && reply.Screen.Links != nil {
			t.Fatal("legacy attachment received link metadata")
		}
		if reply.Event == "snapshot_end" {
			break
		}
	}
}

func TestHyperlinkHandlesExpireWithoutRetargetingCells(t *testing.T) {
	p := historyProcess(t, 30, 2)
	p.vt.SetCallbacks(vt.Callbacks{Hyperlink: p.links.capture})
	_, _ = p.vt.WriteString("\x1b]8;;https://first.test\aold\x1b]8;;\a\r\nline\r\n")
	for range maxLinkTargets {
		_, _ = p.vt.WriteString("\x1b]8;;https://new.test\a")
	}
	if len(p.links.targets) != 2 {
		t.Fatal("redraws evicted useful links")
	}
	for i := range maxLinkTargets - 1 {
		_, _ = p.vt.WriteString(fmt.Sprintf("\x1b]8;;https://example.test/%d\a", i))
	}
	_, _ = p.vt.WriteString("\x1b]8;;https://new.test\a")
	_, _ = p.vt.WriteString("new\x1b]8;;\a")
	h, err := p.history(Info{}, true)
	if err != nil || len(p.links.targets) > maxLinkTargets || len(p.links.handles) > maxLinkTargets || !slices.Equal(h.Links, []Hyperlink{{2, 0, 3, "https://new.test"}}) || h.Lines[0] != "old" {
		t.Fatalf("expired target changed history: %+v %v", h, err)
	}
}

func TestHyperlinkBudgetPreservesHistoryAndTransportBounds(t *testing.T) {
	var spans linkSpans
	target := "https://test/" + strings.Repeat("&", MaxURLBytes-13)
	for i := range MaxColumns {
		spans.add(0, i, 1, target[:len(target)-i%2])
	}
	if len(spans.spans) == 0 || len(spans.spans) >= MaxColumns || !validLinks(spans.spans, MaxColumns, 1) {
		t.Fatal("hyperlink metadata did not enforce budget")
	}
	white := &color.RGBA{R: 255, G: 255, B: 255, A: 255}
	styles := make([]HistorySpan, maxHistorySpans)
	for i := range styles {
		styles[i] = HistorySpan{Start: MaxColumns - 1, End: MaxColumns, Style: Cell{FG: white, BG: white, UnderlineColor: white, Attrs: 255, Underline: 1}}
	}
	wire, err := json.Marshal(Response{History: &History{Lines: []string{strings.Repeat("&", MaxHistoryBytes)}, Styles: [][]HistorySpan{styles}, Links: spans.spans}})
	if err != nil || len(wire) > MaxMessage {
		t.Fatal("history exceeded frame", len(wire), err)
	}
	for _, link := range []Hyperlink{{0, -1, 2, target}, {0, 0, 0, target}, {0, 0, MaxColumns + 1, target}, {1, 0, 1, target}, {0, 0, 1, "javascript:1"}} {
		if validLinks([]Hyperlink{link}, MaxColumns, 1) {
			t.Fatal("invalid span accepted")
		}
	}
}
