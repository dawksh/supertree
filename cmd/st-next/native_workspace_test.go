package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workspace"
	"golang.org/x/term"
)

func nativeWorkspaceBinary(t *testing.T, base string) string {
	t.Helper()
	if binary := os.Getenv("ST_TEST_NATIVE_BINARY"); binary != "" {
		if !filepath.IsAbs(binary) {
			t.Fatal("test binary must be absolute")
		}
		if info, err := os.Stat(binary); err != nil || info.IsDir() {
			t.Fatal("test binary unavailable")
		}
		return binary
	}
	binary := filepath.Join(base, "st-next")
	if out, err := exec.Command("go", "build", "-race", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	return binary
}

func TestNativeWorkspaceKeyboardCompositionAndRecovery(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	nvim, err := exec.LookPath("nvim")
	if err != nil {
		t.Skip("real Neovim is required")
	}
	base := t.TempDir()
	motionConfig := filepath.Join(base, "appearance.toml")
	if err := os.WriteFile(motionConfig, []byte("version=1\n[theme]\nname='dark'\nmotion='subtle'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ST_NATIVE_CONFIG", motionConfig)
	binary := nativeWorkspaceBinary(t, base)
	repo := filepath.Join(base, "repo")
	if err = os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	git := exec.Command("git", "init", "-q", "-b", "main", repo)
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("git: %v %s", err, out)
	}
	root := filepath.Join(base, "native")
	ctx := context.Background()
	command := func(action string) ([]byte, error) {
		return exec.Command(binary, "native", "daemon", action, "--native-state", root, "--directory", repo, "--worktree-root", filepath.Join(base, "trees")).CombinedOutput()
	}
	if out, err := command("start"); err != nil {
		t.Fatalf("start: %v %s", err, out)
	}
	defer command("stop")
	dir := filepath.Join(root, "native-host")
	if _, err = terminal.StartHost(ctx, dir, binary); err != nil {
		t.Fatal(err)
	}
	// Stop this fixture before t.TempDir removes its lock/receipt directory.
	// The runner cannot contact a host after that directory/socket is removed.
	t.Cleanup(func() {
		hello, err := terminal.Call(ctx, dir, terminal.Request{Op: "hello"})
		if err != nil {
			t.Error("fixture host inspection:", err)
			return
		}
		if _, err = terminal.Call(ctx, dir, terminal.Request{Op: "shutdown", Epoch: hello.Status.Epoch, Force: true}); err != nil {
			t.Error("fixture host shutdown:", err)
			return
		}
		nativeAwait(t, func() bool { running, err := terminal.Running(dir); return err == nil && !running })
	})
	socket := rpc.SocketPath(root)
	invoke := func(method string, args any) json.RawMessage {
		t.Helper()
		raw, _ := json.Marshal(args)
		out, err := rpc.Call(ctx, socket, method, raw, rpc.Meta{})
		if err != nil {
			t.Fatal(method, err)
		}
		return out
	}
	var snapshot workspace.Snapshot
	_ = json.Unmarshal(invoke("workspace.inspect", struct{}{}), &snapshot)
	if len(snapshot.Workspaces) != 1 {
		t.Fatal("missing workspace")
	}
	wid := snapshot.Workspaces[0].ID
	defs := []terminal.Definition{{WorkspaceID: wid, Executable: "/bin/bash", Args: []string{"--noprofile", "--norc", "-i"}, Directory: repo, Environment: map[string]string{"HOME": os.Getenv("HOME"), "PATH": os.Getenv("PATH"), "PS1": "workspace> "}, Columns: 80, Rows: 24}, {WorkspaceID: wid, Executable: nvim, Args: []string{"--clean"}, Directory: repo, Environment: map[string]string{"HOME": os.Getenv("HOME"), "PATH": os.Getenv("PATH")}, Columns: 80, Rows: 24}, {WorkspaceID: wid, Executable: "/bin/sh", Args: []string{"-c", "while :; do printf 'NOISE_SCREEN\\n'; sleep .02; done"}, Directory: repo, Environment: map[string]string{"PATH": "/bin:/usr/bin"}, Columns: 80, Rows: 24}}
	defs[0].Environment["LC_ALL"] = "C.UTF-8"
	if runtime.GOOS == "darwin" {
		defs[0].Environment["LC_ALL"] = "en_US.UTF-8"
	}
	infos := []terminal.Info{}
	doc := buffer.Document{Version: 1, WorkspaceID: wid, Terminals: []buffer.Terminal{}, Tabs: []buffer.Tab{}, Loans: []buffer.Loan{}}
	for i, name := range []string{"agent", "editor", "shell"} {
		var info terminal.Info
		_ = json.Unmarshal(invoke("terminal.launch", core.TerminalLaunchArgs{RequestID: name, Definition: defs[i]}), &info)
		infos = append(infos, info)
		doc.Terminals = append(doc.Terminals, buffer.Terminal{ID: info.TerminalID})
		doc.Tabs = append(doc.Tabs, buffer.Tab{ID: name, Name: name, Root: name + "-pane", Nodes: []buffer.Node{{ID: name + "-pane", Kind: "pane", TerminalID: info.TerminalID}}})
	}
	invoke("buffer.save", core.BufferSave{Edits: []core.BufferEdit{{Buffer: doc}}})
	args := []string{"native", "workspace", "--native-state", root, "--workspace", wid, "--directory", repo}
	outer := startNativeClientPTY(t, binary, args, 120, 32)
	await := func(label string, predicate func() bool) {
		t.Helper()
		deadline := time.Now().Add(12 * time.Second)
		for time.Now().Before(deadline) {
			if predicate() {
				return
			}
			// Completion can race the first predicate check, especially detach.
			if code, done := outer.clientCode(); done && !predicate() {
				t.Fatalf("%s: client exited %d: %s", label, code, outer.text())
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("%s: timed out: %s", label, outer.text())
	}
	send := func(keys string) {
		t.Helper()
		if err := outer.write([]byte(keys)); err != nil {
			t.Fatal(err)
		}
	}
	await("shell", func() bool { return strings.Contains(outer.text(), "workspace>") })
	// Bash can print a platform-specific banner before the first prompt.
	beforePrompt, _, _ := strings.Cut(outer.text(), "workspace>")
	row := strings.Count(beforePrompt, "\n") + 1
	send(fmt.Sprintf("\x1b[<0;30;%dM\x1b[<32;38;%dM\x1b[<0;38;%dm", row, row, row))
	await("drag copies the prompt", func() bool {
		outer.mu.Lock()
		defer outer.mu.Unlock()
		if outer.clipboard != "52;c;"+base64.StdEncoding.EncodeToString([]byte("workspace")) {
			return false
		}
		outer.clipboard = ""
		return true
	})
	send("\x1b[200~for i in $(seq 1 60); do printf '\\033[36;48;2;23;31;47mHISTORY_ROW_%02d 界é\\033[K\\033[0m\\n' \"$i\"; done\x1b[201~\r")
	await("history produced", func() bool { return strings.Contains(outer.text(), "HISTORY_ROW_60") })
	checkHistoryColor := func(label string) {
		t.Helper()
		outer.mu.Lock()
		defer outer.mu.Unlock()
		before, _, found := strings.Cut(outer.vt.String(), label)
		y := strings.Count(before, "\n")
		if !found {
			t.Fatalf("row %q missing", label)
		}
		c := outer.vt.CellAt(29, y)
		if c.Content != "H" || c.Style.Fg != ansi.Cyan || c.Style.Bg != (color.RGBA{23, 31, 47, 255}) || outer.vt.CellAt(115, y).Style.Bg != c.Style.Bg {
			t.Fatalf("row %q lost its palette or RGB background: %+v", label, c)
		}
	}
	checkHistoryColor("HISTORY_ROW_60")
	// Only one motion event. Holding at the top must continue to reveal
	// earlier rows, retaining the initial endpoint through release.
	beforeAnchor, _, _ := strings.Cut(outer.text(), "HISTORY_ROW_50")
	send(fmt.Sprintf("\x1b[<0;44;%dM\x1b[<32;30;1M", strings.Count(beforeAnchor, "\n")+1))
	await("held drag scrolls past the viewport", func() bool { return strings.Contains(outer.text(), "HISTORY_ROW_32") })
	send("\x1b[<0;30;1m")
	await("drag copies across the original viewport", func() bool {
		outer.mu.Lock()
		defer outer.mu.Unlock()
		data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(outer.clipboard, "52;c;"))
		if err != nil || !bytes.Contains(data, []byte("HISTORY_ROW_32 界é\nHISTORY_ROW_33")) || !bytes.Contains(data, []byte("HISTORY_ROW_50")) {
			return false
		}
		outer.clipboard = ""
		return true
	})
	await("release restores the live viewport", func() bool { return strings.Contains(outer.text(), "HISTORY_ROW_60") })
	send(strings.Repeat("\x1b[<64;34;7M", 4))
	await("wheel keeps scrollback in the pane", func() bool {
		view := outer.text()
		return strings.Contains(view, "Worktrees") && !strings.Contains(view, "Scroll / copy") &&
			strings.Contains(view, "HISTORY_ROW_25 界é") && !strings.Contains(view, "HISTORY_ROW_60")
	})
	checkHistoryColor("HISTORY_ROW_25")
	send(strings.Repeat("\x1b[<65;34;7M", 4))
	await("wheel returns to live output", func() bool {
		return strings.Contains(outer.text(), "HISTORY_ROW_60")
	})
	send("\x1bc")
	await("copy view", func() bool {
		return strings.Contains(outer.text(), "Scroll / copy") && !strings.Contains(outer.text(), "Reading history")
	})
	send("g")
	await("retained history", func() bool { return strings.Contains(outer.text(), "HISTORY_ROW_01 界é") })
	send("j ") // select a complete grapheme range on a retained row.
	send("\x1b[C\x1b[Cy")
	await("copy returned live", func() bool {
		return !strings.Contains(outer.text(), "Scroll / copy") && strings.Contains(outer.text(), "HISTORY_ROW_60")
	})
	outer.mu.Lock()
	clipboard := outer.clipboard
	outer.mu.Unlock()
	encoded, ok := strings.CutPrefix(clipboard, "52;c;")
	selected, decodeErr := base64.StdEncoding.DecodeString(encoded)
	if !ok || decodeErr != nil || len(selected) == 0 {
		t.Fatal("explicit copy did not emit an encoded clipboard request", clipboard)
	}
	frame, err := terminal.Call(ctx, dir, terminal.Request{Op: "screen", Epoch: infos[0].HostEpoch, Target: &terminal.Target{TerminalID: infos[0].TerminalID, Generation: infos[0].Generation}, Rows: 1})
	if err != nil || frame.Screen == nil {
		t.Fatalf("inspect composed pane: %v", err)
	}
	if frame.Screen.Columns != 90 || frame.Screen.Height != 27 {
		t.Fatalf("120x32 workspace with header, sidebar, and bottom margin: PTY = %dx%d, want 90x27", frame.Screen.Columns, frame.Screen.Height)
	}
	send("\x1b[200~stty raw -echo; printf '\\033[?1000h\\033[?1006hWHEEL_%s\\r\\n' READY; " +
		"bytes=$(dd bs=1 count=10 2>/dev/null | od -An -tx1); stty sane; " +
		"printf '\\033[?1000l\\033[?1006lWHEEL:%s\\r\\n' \"$bytes\"\x1b[201~\r")
	await("child requested wheel tracking", func() bool { return strings.Contains(outer.text(), "WHEEL_READY") })
	// A wheel over the sidebar and a click over the program are both contained.
	// Only the wheel over content reaches the child, in its own coordinates.
	send("\x1b[<64;2;7M\x1b[<0;34;7M\x1b[<64;34;7M")
	await("pane-relative wheel reaches the program", func() bool {
		return strings.Contains(strings.Join(strings.Fields(outer.text()), " "), "WHEEL: 1b 5b 3c 36 34 3b 35 3b 35 4d")
	})
	send("\x1b2")
	await("editor", func() bool { return strings.Contains(outer.text(), "NVIM") || strings.Contains(outer.text(), "Nvim") })
	send("iWORKSPACE_UNSAVED 界 é 👩‍💻")
	await("unsaved editor", func() bool { return strings.Contains(outer.text(), "WORKSPACE_UNSAVED 界 é 👩‍💻") })
	send("\x1b1")
	await("agent slot", func() bool { return strings.Contains(outer.text(), "workspace>") })
	send("\x1bm")
	await("merge picker", func() bool { return strings.Contains(outer.text(), "Merge a program") })
	send("\r")
	await("live merge", func() bool {
		text := outer.text()
		return strings.Contains(text, "WORKSPACE_UNSAVED") && strings.Contains(text, "workspace>")
	})
	send("\x1bh")
	send("printf '__LEFT_FOCUS__\\n'\r")
	await("left input", func() bool { return strings.Contains(outer.text(), "__LEFT_FOCUS__") })
	send("\x1bl")
	send("_SAME_EDITOR")
	await("right input", func() bool { return strings.Contains(outer.text(), "_SAME_EDITOR") })
	// Send the next input in the same write as the click so routing
	// cannot depend on another paint between release and typing.
	send("\x1b[<0;38;7M\x1b[<0;38;7mprintf '__CLICK_%s__\\n' LEFT\r")
	await("mouse focuses shell", func() bool {
		text := outer.text()
		return strings.Contains(text, "● Shell") && strings.Contains(text, "__CLICK_LEFT__")
	})
	send("\x1b[<0;95;7M\x1b[<0;95;7m_OK")
	await("mouse focuses editor without moving its cursor", func() bool {
		text := outer.text()
		return strings.Contains(text, "● Nvim") && strings.Contains(text, "_SAME_EDITOR_OK")
	})
	for _, move := range []struct{ key, first, second string }{
		{"\x1bH", "● Nvim", "○ Shell"},
		{"\x1bL", "○ Shell", "● Nvim"},
	} {
		send(move.key)
		await("pane moved with the same editor focus", func() bool {
			text := outer.text()
			first, second := strings.Index(text, move.first), strings.Index(text, move.second)
			return first >= 0 && second > first && strings.Contains(text, "_SAME_EDITOR")
		})
	}
	send("\x1bz")
	await("zoom", func() bool {
		return strings.Contains(outer.text(), "WORKSPACE_UNSAVED") && !strings.Contains(outer.text(), "workspace>")
	})
	send("\x1bz")
	send("\x1bR")
	await("resize mode", func() bool { return strings.Contains(outer.text(), "Resize: arrows") })
	send("\x1b[D\r")
	await("resize saved", func() bool { return strings.Contains(outer.text(), "Saved") })
	send("\x1bu")
	await("loan returned", func() bool {
		var d core.Buffers
		_ = json.Unmarshal(invoke("buffer.inspect", core.InspectArgs{WorkspaceID: wid}), &d)
		return len(d.Buffers) == 1 && len(d.Buffers[0].Buffer.Loans) == 0
	})
	time.Sleep(100 * time.Millisecond)
	await("return source", func() bool { return !strings.Contains(outer.text(), "WORKSPACE_UNSAVED") })
	send("printf 'AFTER_%s\\n' RETURN\r")
	await("return restored the surviving pane's input", func() bool { return strings.Contains(outer.text(), "AFTER_RETURN") })
	send("\x1b2")
	await("returned unsaved", func() bool {
		return strings.Contains(outer.text(), "2 Nvim") && strings.Contains(outer.text(), "WORKSPACE_UNSAVED") && strings.Contains(outer.text(), "_SAME_EDITOR")
	})
	// Hide and restore the noisy shell using only the action picker. No stop
	// request is involved and the terminal remains in the host inventory.
	send("\x1b3")
	await("noisy shell", func() bool {
		return strings.Contains(outer.text(), "3 Shell") && strings.Contains(outer.text(), "NOISE_SCREEN")
	})
	send("\x1bo\r")
	await("shell hidden", func() bool {
		var b core.Buffers
		_ = json.Unmarshal(invoke("buffer.inspect", core.InspectArgs{WorkspaceID: wid}), &b)
		return b.Buffers[0].Buffer.Tabs[2].Root == ""
	})
	time.Sleep(100 * time.Millisecond)
	send("\x1bo")
	await("restore choice", func() bool { return strings.Contains(outer.text(), "Restore Shell") })
	send("restore shell\r")
	await("shell restored", func() bool {
		return strings.Contains(outer.text(), "NOISE_SCREEN") && strings.Contains(outer.text(), "3 Shell")
	})
	// Escape cancels a fresh split without starting anything. Choose the shell
	// recipe next; this creates a new PID while keeping three ordered tabs.
	send("\x1bv")
	await("split menu", func() bool { return strings.Contains(outer.text(), "Start Shell") })
	send("\x1b")
	time.Sleep(100 * time.Millisecond)
	send("\x1bv")
	await("fresh shell choice", func() bool { return strings.Contains(outer.text(), "Start Shell") })
	send("start shell\r")
	await("fresh shell", func() bool {
		var d core.NativeSession
		_ = json.Unmarshal(invoke("native.session", struct{}{}), &d)
		return len(d.Host.Terminals) == 4 && len(d.Buffers.Buffers[0].Buffer.Tabs) == 3
	})
	send("\x1b2")
	await("editor after fresh split", func() bool {
		return strings.Contains(outer.text(), "2 Nvim") && strings.Contains(outer.text(), "WORKSPACE_UNSAVED")
	})
	// Add a second real worktree, then navigate from cached data after the
	// control daemon is offline. Worktree switching still uses only host claims.
	gitArgs := []string{"-C", repo, "-c", "user.name=Native test", "-c", "user.email=native@example.invalid", "commit", "--allow-empty", "-qm", "fixture"}
	if out, err := exec.Command("git", gitArgs...).CombinedOutput(); err != nil {
		t.Fatalf("commit fixture: %v %s", err, out)
	}
	second := filepath.Join(base, "trees", "nav-second")
	if out, err := exec.Command("git", "-C", repo, "worktree", "add", "-q", "-b", "nav-second", second).CombinedOutput(); err != nil {
		t.Fatalf("second tree: %v %s", err, out)
	}
	var found workspace.Snapshot
	_ = json.Unmarshal(invoke("workspace.inspect", struct{}{}), &found)
	secondID := ""
	for _, w := range found.Workspaces {
		if w.Path == workspace.CanonicalPath(second) {
			secondID = w.ID
		}
	}
	if secondID == "" {
		t.Fatal("second workspace not discovered")
	}
	secondDoc := buffer.Document{Version: 1, WorkspaceID: secondID, Terminals: []buffer.Terminal{}, Tabs: []buffer.Tab{}, Loans: []buffer.Loan{}}
	secondDefs := []terminal.Definition{defs[0], defs[1], defs[2]}
	for i, name := range []string{"agent", "editor", "shell"} {
		d := secondDefs[i]
		d.WorkspaceID = secondID
		d.Directory = second
		d.Environment = map[string]string{"HOME": os.Getenv("HOME"), "PATH": os.Getenv("PATH"), "PS1": "second> "}
		var info terminal.Info
		_ = json.Unmarshal(invoke("terminal.launch", core.TerminalLaunchArgs{RequestID: "second-" + name, Definition: d}), &info)
		secondDoc.Terminals = append(secondDoc.Terminals, buffer.Terminal{ID: info.TerminalID})
		secondDoc.Tabs = append(secondDoc.Tabs, buffer.Tab{ID: name, Name: name, Root: "second-" + name, Nodes: []buffer.Node{{ID: "second-" + name, Kind: "pane", TerminalID: info.TerminalID}}})
	}
	invoke("buffer.save", core.BufferSave{Edits: []core.BufferEdit{{Buffer: secondDoc}}})
	await("cached sidebar updated", func() bool { return strings.Contains(outer.text(), "nav-second") })
	send("\x1bw")
	await("buffer picker", func() bool { return strings.Contains(outer.text(), "Switch worktree") })
	send("nav-second\r")
	await("second buffer", func() bool { return strings.Contains(outer.text(), "second>") })
	send("\x1b2")
	await("second editor", func() bool { return strings.Contains(outer.text(), "NVIM") || strings.Contains(outer.text(), "Nvim") })
	send("iSECOND_UNSAVED 界")
	await("second edit", func() bool { return strings.Contains(outer.text(), "SECOND_UNSAVED 界") })
	send("\x1b\t")
	await("MRU returns first editor", func() bool {
		return strings.Contains(outer.text(), "WORKSPACE_UNSAVED") && strings.Contains(outer.text(), "2 Nvim")
	})
	send("\x1b\t")
	await("MRU restores second editor", func() bool { return strings.Contains(outer.text(), "SECOND_UNSAVED 界") })
	send("\x1bs")
	await("sidebar focus", func() bool { return strings.Contains(outer.text(), "[Worktrees]") })
	send("\x1b")
	await("sidebar cancel", func() bool { return !strings.Contains(outer.text(), "[Worktrees]") })
	send("_FOCUS_RESTORED")
	await("sidebar cancel restored input", func() bool { return strings.Contains(outer.text(), "SECOND_UNSAVED 界_FOCUS_RESTORED") })
	send("\x1bB")
	await("sidebar hidden", func() bool { return !strings.Contains(outer.text(), "Worktrees") })
	send("\x1bB")
	await("sidebar shown", func() bool { return strings.Contains(outer.text(), "Worktrees") })
	send("\x1b\t")
	await("back to original before core stop", func() bool { return strings.Contains(outer.text(), "WORKSPACE_UNSAVED") })
	await("merge shortcut visible", func() bool { return strings.Contains(outer.text(), "M-m Merge") })
	send("\x1bo")
	await("merge visible in pane actions", func() bool {
		screen := outer.text()
		return strings.Contains(screen, "Pane actions") && strings.Contains(screen, "Merge a program from another tab or worktree")
	})
	send("merge a program\r")
	await("merge picker from pane actions", func() bool {
		return strings.Contains(outer.text(), "type to filter") && strings.Contains(outer.text(), "Merge a program") && !strings.Contains(outer.text(), "Pane actions")
	})
	send("nav-second agent\r")
	await("same running program from another worktree", func() bool {
		screen := outer.text()
		return strings.Contains(screen, "second>") && strings.Contains(screen, "WORKSPACE_UNSAVED") && strings.Contains(screen, "M-u return")
	})
	send("\x1bu")
	await("cross-worktree program returned", func() bool {
		screen := outer.text()
		return !strings.Contains(screen, "second>") && strings.Contains(screen, "WORKSPACE_UNSAVED")
	})
	// Stop/restart control while the UI and editor keep their host connections.
	if out, err := command("stop"); err != nil {
		t.Fatalf("control stop: %v %s", err, out)
	}
	send("_CORE_OFFLINE")
	await("typing without core", func() bool { return strings.Contains(outer.text(), "_CORE_OFFLINE") })
	send("\x1bw")
	await("offline picker", func() bool { return strings.Contains(outer.text(), "Switch worktree") })
	send("nav-second\r")
	await("offline buffer switch", func() bool { return strings.Contains(outer.text(), "SECOND_UNSAVED") })
	send("\x1b\t")
	await("offline history return", func() bool { return strings.Contains(outer.text(), "_CORE_OFFLINE") })
	send(strings.Repeat("\x1b\t", 10))
	time.Sleep(150 * time.Millisecond)
	await("rapid cached switching settled", func() bool {
		return strings.Contains(outer.text(), "WORKSPACE_UNSAVED") && !strings.Contains(outer.text(), "Attaching / resizing")
	})
	send("_RAPID_NAV")
	await("rapid switch retained input target", func() bool { return strings.Contains(outer.text(), "_RAPID_NAV") })
	if out, err := command("start"); err != nil {
		t.Fatalf("control restart: %v %s", err, out)
	}
	send("\x1bq")
	nativeAwait(t, func() bool { _, done := outer.clientCode(); return done })
	state, err := term.GetState(int(outer.slave.Fd()))
	if err != nil || !reflect.DeepEqual(state, outer.original) {
		t.Fatal("workspace detach failed to restore termios")
	}
	outer.close()
	outer = startNativeClientPTY(t, binary, args, 320, 44)
	await("reopen agent", func() bool { return strings.Contains(outer.text(), "workspace>") })
	// The sidebar and pane padding leave 290 program columns at this width.
	// Emit a marker at the child's right edge without echoing it in the command.
	send("\x1b[200~printf '\\033[3;290H\\100\\033[5;1H'\x1b[201~\r")
	await("program fills wide workspace", func() bool {
		outer.mu.Lock()
		defer outer.mu.Unlock()
		cell := outer.vt.CellAt(318, 6)
		return cell != nil && cell.Content == "@"
	})
	send("\x1b2")
	await("reopen unsaved", func() bool {
		return strings.Contains(outer.text(), "WORKSPACE_UNSAVED") && strings.Contains(outer.text(), "_CORE_OFFLINE")
	})
	var session core.NativeSession
	_ = json.Unmarshal(invoke("native.session", struct{}{}), &session)
	for _, old := range infos {
		found := false
		for _, now := range session.Host.Terminals {
			if now.TerminalID == old.TerminalID {
				found = true
				if now.PID != old.PID || now.Generation != old.Generation {
					t.Fatal("layout/recovery replaced program")
				}
			}
		}
		if !found {
			t.Fatal("program disappeared")
		}
	}
	send("\x1bq")
	nativeAwait(t, func() bool { _, done := outer.clientCode(); return done })
	outer.close()
	configPath := filepath.Join(base, "keys.toml")
	if err := os.WriteFile(configPath, []byte("version=1\n[bindings]\n'buffer.pick'='ctrl+b'\n[keyboard]\nprefix='ctrl+x'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	customArgs := append(slices.Clone(args), "--native-config", configPath)
	outer = startNativeClientPTY(t, binary, customArgs, 120, 32)
	await("custom-key client", func() bool { return strings.Contains(outer.text(), "workspace>") })
	send("\x02")
	await("configured buffer key", func() bool { return strings.Contains(outer.text(), "Switch worktree") })
	send("\x1b")
	await("configured picker cancelled", func() bool { return !strings.Contains(outer.text(), "Switch worktree") })
	send("printf '__SHOULD_NOT_RUN__\\n'\x01#\r")
	await("Ctrl-a still belongs to shell", func() bool { return strings.Contains(outer.text(), "#printf") })
	send("\x18n")
	await("explicit prefix next tab", func() bool {
		return strings.Contains(outer.text(), "WORKSPACE_UNSAVED") && strings.Contains(outer.text(), "2 Nvim")
	})
	if strings.Contains(outer.text(), "Prefix active") {
		t.Fatal("completed prefix left a stale prefix indicator")
	}
	// Close the original noisy pane beside the freshly split shell. Its sibling
	// expands and remains writable, without touching the unsaved editor.
	send("\x1b3\x1bh")
	await("shell before close", func() bool { return strings.Contains(outer.text(), "NOISE_SCREEN") })
	send("\x1bx")
	await("close confirmation", func() bool { return strings.Contains(outer.text(), "Close this pane?") })
	send("\r")
	await("cancel close", func() bool {
		return !strings.Contains(outer.text(), "Close this pane?") && strings.Contains(outer.text(), "NOISE_SCREEN")
	})
	send("\x1bx")
	await("confirm close again", func() bool { return strings.Contains(outer.text(), "Close this pane?") })
	send("\x1b[B\r")
	await("closed pane gone", func() bool {
		return strings.Contains(outer.text(), "Saved") && !strings.Contains(outer.text(), "NOISE_SCREEN") && !strings.Contains(outer.text(), "Close this pane?")
	})
	_ = json.Unmarshal(invoke("native.session", struct{}{}), &session)
	for _, saved := range session.Buffers.Buffers {
		if saved.Buffer.WorkspaceID == wid {
			if len(saved.Buffer.Tabs[2].Nodes) != 1 || saved.Buffer.Tabs[2].Nodes[0].TerminalID == infos[2].TerminalID {
				t.Fatal("Option-x failed to remove the stopped pane and collapse the split")
			}
		}
	}
	for _, info := range session.Host.Terminals {
		if info.TerminalID == infos[2].TerminalID && info.State == "running" {
			t.Fatal("Option-x hid a running process")
		}
	}
	send("printf '__CLOSE_SIBLING__\\n'\r")
	await("surviving shell focused", func() bool { return strings.Contains(outer.text(), "__CLOSE_SIBLING__") })
	send("\x1bx")
	await("close sole remaining pane", func() bool { return strings.Contains(outer.text(), "Close this pane?") })
	send("\x1b[B\r")
	await("close selects another populated tab", func() bool {
		return strings.Contains(outer.text(), "workspace>") && !strings.Contains(outer.text(), "__CLOSE_SIBLING__")
	})
	send("\x1b2")
	await("editor survived closing shell", func() bool {
		return strings.Contains(outer.text(), "WORKSPACE_UNSAVED") && strings.Contains(outer.text(), "_CORE_OFFLINE")
	})
	send("\x1bq")
	nativeAwait(t, func() bool { _, done := outer.clientCode(); return done })
}

func TestConcurrentNativeDaemonStartsAndAssemblyIsolation(t *testing.T) {
	base := t.TempDir()
	binary := nativeWorkspaceBinary(t, base)
	root := filepath.Join(base, "native")
	args := []string{"native", "daemon", "start", "--native-state", root, "--directory", base, "--worktree-root", filepath.Join(base, "trees")}
	defer exec.Command(binary, "native", "daemon", "stop", "--native-state", root).Run()
	var wg sync.WaitGroup
	results := make(chan rpc.Status, 12)
	errs := make(chan string, 12)
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := exec.Command(binary, args...).CombinedOutput()
			if err != nil {
				errs <- string(out)
				return
			}
			var status rpc.Status
			if err = json.Unmarshal(out, &status); err != nil {
				errs <- string(out)
				return
			}
			results <- status
		}()
	}
	wg.Wait()
	close(errs)
	close(results)
	for err := range errs {
		t.Error(err)
	}
	pid := 0
	for s := range results {
		if pid == 0 {
			pid = s.PID
		}
		if s.PID != pid || !s.Running {
			t.Fatal("native starts did not converge")
		}
	}
	legacy := exec.Command(binary, "daemon", "serve")
	legacy.Env = append(os.Environ(), "ST_STATE="+root, "ST_NEXT_SOCKET=")
	if out, err := legacy.CombinedOutput(); err == nil || !strings.Contains(string(out), "native state") {
		t.Fatal("legacy assembly adopted native state")
	}
	unmarked := filepath.Join(base, "unmarked")
	if err := os.Mkdir(unmarked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unmarked, "user-data"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(binary, "native", "daemon", "start", "--native-state", unmarked).CombinedOutput(); err == nil || !strings.Contains(string(out), "unmarked") {
		t.Fatal("native adopted unmarked state")
	}
}

func TestNativeOpenStartsConfiguredTabsOnceAndReattaches(t *testing.T) {
	base := t.TempDir()
	binary := nativeWorkspaceBinary(t, base)
	tools := filepath.Join(base, "rejecting-tools")
	invoked := filepath.Join(base, "legacy-invocations")
	if err := os.Mkdir(tools, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tmux", "fzf", "codex", "claude", "opencode"} {
		script := "#!/bin/sh\nprintf '" + name + "\\n' >> '" + invoked + "'\nexit 93\n"
		if err := os.WriteFile(filepath.Join(tools, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ST_AGENT_TOOLS", "0")
	repo := filepath.Join(base, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", "-b", "main", repo).CombinedOutput(); err != nil {
		t.Fatalf("git: %v %s", err, out)
	}
	nested := filepath.Join(repo, "nested")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(base, "config.toml")
	recipe := func(name, marker string) string {
		return "[programs." + name + "]\nrole='custom'\nfresh_argv=['/bin/sh','-c','printf x >> .launches-" + name + "; printf \"" + marker + "\\\\n\"; exec sleep 600']\ncwd='.'\n"
	}
	if err := os.WriteFile(config, []byte("version=1\ntabs=['second','first']\n[host]\nmax_terminals=2\n"+recipe("first", "OPEN_FIRST")+recipe("second", "OPEN_SECOND")), 0600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "native")
	// Flags first, no action: the default action is open.
	args := []string{"native", "--native-state", root, "--directory", nested, "--worktree-root", filepath.Join(base, "trees"), "--native-config", config}
	ctx := context.Background()
	defer func() {
		_, _ = exec.Command(binary, "native", "daemon", "stop", "--native-state", root, "--worktree-root", filepath.Join(base, "trees")).CombinedOutput()
		dir := filepath.Join(root, "native-host")
		if status, err := terminal.Call(ctx, dir, terminal.Request{Op: "hello"}); err == nil {
			_, _ = terminal.Call(ctx, dir, terminal.Request{Op: "shutdown", Epoch: status.Status.Epoch, Force: true})
		}
	}()
	inventory := func() []terminal.Info {
		status, err := terminal.Call(ctx, filepath.Join(root, "native-host"), terminal.Request{Op: "hello"})
		if err != nil {
			t.Fatal(err)
		}
		return status.Status.Terminals
	}
	outer := startNativeClientPTY(t, binary, args, 100, 28)
	send := func(keys string) {
		t.Helper()
		if err := outer.write([]byte(keys)); err != nil {
			t.Fatal(err)
		}
	}
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "OPEN_SECOND") })
	first := inventory()
	if c, err := terminal.HostCapacity(ctx, filepath.Join(root, "native-host")); err != nil || c.Terminals != 2 || c.MemoryMiB != 128 {
		t.Fatalf("native open host capacity = %+v, %v", c, err)
	}
	if len(first) != 2 {
		t.Fatalf("first open started %d terminals; want 2", len(first))
	}
	send("\x1bq")
	nativeAwait(t, func() bool { _, done := outer.clientCode(); return done })
	outer.close()
	outer = startNativeClientPTY(t, binary, args, 100, 28)
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "OPEN_SECOND") })
	send("\x1b2")
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "OPEN_FIRST") })
	again := inventory()
	if len(again) != 2 {
		t.Fatalf("reopen has %d terminals; want 2", len(again))
	}
	for _, old := range first {
		if !slices.ContainsFunc(again, func(now terminal.Info) bool {
			return now.TerminalID == old.TerminalID && now.PID == old.PID && now.Generation == old.Generation
		}) {
			t.Fatal("reopen replaced a program")
		}
	}
	for _, name := range []string{"first", "second"} {
		if data, _ := os.ReadFile(filepath.Join(repo, ".launches-"+name)); string(data) != "x" {
			t.Fatalf("%s launched %q times; want once in the worktree root", name, data)
		}
	}
	send("\x1bq")
	nativeAwait(t, func() bool { _, done := outer.clientCode(); return done })
	if data, err := os.ReadFile(invoked); err == nil {
		t.Fatalf("native open invoked legacy tools: %s", data)
	}
}

func TestNativeStateRootAndOpenTarget(t *testing.T) {
	t.Setenv("ST_NATIVE_STATE", "")
	if got := nativeStateRoot("/s/supertree/"); got != "/s/supertree-native" {
		t.Fatalf("default root = %s", got)
	}
	t.Setenv("ST_NATIVE_STATE", "/explicit")
	if got := nativeStateRoot("/s/supertree"); got != "/explicit" {
		t.Fatalf("env root = %s", got)
	}
	trees := []workspace.Workspace{{ID: "main", Path: "/r", State: "available"}, {ID: "feat", Path: "/r/.trees/feat", State: "available"}, {ID: "gone", Path: "/r/.trees/gone", State: "missing"}, {ID: "rx", Path: "/rx", State: "available"}}
	for dir, want := range map[string]string{"/r/src": "main", "/r/.trees/feat/x": "feat", "/r/.trees/gone": "main", "/rx": "rx", "/other": ""} {
		got, ok := openTarget(trees, "", dir)
		if got.ID != want || ok != (want != "") {
			t.Fatalf("%s -> %q; want %q", dir, got.ID, want)
		}
	}
	if got, ok := openTarget(trees, "feat", "/other"); !ok || got.ID != "feat" {
		t.Fatal("explicit workspace ignored")
	}
}

// The daily lifecycle through the real shell: keyboard creation runs the same
// trusted `_create`, legacy removal refuses while native programs run, and the
// guarded native removal stops them, removes the checkout and forgets the buffer.
func TestNativeKeyboardCreateAndGuardedRemoveUseTheShell(t *testing.T) {
	base := workspace.CanonicalPath(t.TempDir())
	binary := nativeWorkspaceBinary(t, base)
	checkout := filepath.Join(base, "checkout", "bin")
	if err := os.MkdirAll(checkout, 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cp", "-R", "../../bin/st", "../../bin/st-lib", checkout).CombinedOutput(); err != nil {
		t.Fatalf("copy shell: %v %s", err, out)
	}
	if out, err := exec.Command("cp", binary, filepath.Join(checkout, "st-next")).CombinedOutput(); err != nil {
		t.Fatalf("copy core: %v %s", err, out)
	}
	tools := filepath.Join(base, "rejecting-tools")
	if err := os.Mkdir(tools, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tmux", "fzf", "codex", "claude", "opencode"} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte("#!/bin/sh\nexit 93\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	repo := filepath.Join(base, "repo")
	trees := filepath.Join(base, "trees")
	for _, args := range [][]string{{"init", "-q", "-b", "main", repo}, {"-C", repo, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "init"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
	}
	legacyConfig := filepath.Join(base, "legacy-config")
	config := filepath.Join(base, "config.toml")
	if err := os.WriteFile(legacyConfig, nil, 0600); err != nil {
		t.Fatal(err)
	}
	// "ghost" is not installed: the other tabs must still open, naming it.
	if err := os.WriteFile(config, []byte("version=1\ntabs=['shell','ghost']\n[programs.ghost]\nrole='custom'\nfresh_argv=['st-test-not-installed']\ncwd='.'\n[programs.shell]\nrole='shell'\nfresh_argv=['/bin/sh','-c','printf \"TREE_%s\\\\n\" \"$(basename \"$PWD\")\"; while IFS= read -r line; do echo \"REPLY_$line\"; done']\ncwd='.'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "native")
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", base)
	t.Setenv("ST_STATE", filepath.Join(base, "state"))
	t.Setenv("ST_NATIVE_STATE", root)
	t.Setenv("ST_WORKTREE_ROOT", trees)
	t.Setenv("ST_CONFIG", legacyConfig)
	t.Setenv("ST_NATIVE_CONFIG", config)
	t.Setenv("ST_AGENT_TOOLS", "0")
	entry := filepath.Join(checkout, "st")
	// Hold confirmed removal and a second creation open until the current
	// buffer has processed input. The read-only guards still run normally.
	gate := filepath.Join(base, "remove-gate")
	t.Setenv("ST_TEST_GATE", gate)
	t.Setenv("ST_TEST_ENTRY", entry)
	wrapper := filepath.Join(base, "entry")
	if err := os.WriteFile(wrapper, []byte(`#!/bin/sh
case "$*" in
  "_create deferred "*) ST_TEST_GATE="$ST_TEST_GATE.create" ;;
  "rm feat "*"--native") ;;
  *) exec "$ST_TEST_ENTRY" "$@" ;;
esac
touch "$ST_TEST_GATE.started"
i=0
while [ ! -f "$ST_TEST_GATE" ] && [ "$i" -lt 300 ]; do
  sleep .05
  i=$((i+1))
done
[ -f "$ST_TEST_GATE" ] || exit 1
exec "$ST_TEST_ENTRY" "$@"
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ST_ENTRYPOINT", wrapper)
	ctx := context.Background()
	defer func() {
		_, _ = exec.Command(binary, "native", "daemon", "stop").CombinedOutput()
		dir := filepath.Join(root, "native-host")
		if status, err := terminal.Call(ctx, dir, terminal.Request{Op: "hello"}); err == nil {
			_, _ = terminal.Call(ctx, dir, terminal.Request{Op: "shutdown", Epoch: status.Status.Epoch, Force: true})
		}
	}()
	outer := startNativeClientPTY(t, binary, []string{"native", "--directory", repo, "--worktree-root", trees}, 110, 30)
	send := func(keys string) {
		t.Helper()
		if err := outer.write([]byte(keys)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "TREE_repo") })
	send("\x1br")
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "1/5") })
	send("\r")
	send("feat")
	send("\r")
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "3/5") })
	send("\r")
	send("\r")
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "5/5") })
	createStart := time.Now()
	if err := outer.write([]byte("\r")); err != nil {
		t.Fatal(err)
	}
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "TREE_feat") })
	t.Log("create to first program output", time.Since(createStart))
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "not started: ghost") })
	tree := ""
	out, err := exec.Command("git", "-C", repo, "worktree", "list", "--porcelain").CombinedOutput()
	for _, block := range strings.Split(string(out), "\n\n") {
		if strings.Contains(block, "branch refs/heads/feat") {
			tree, _ = strings.CutPrefix(strings.SplitN(block, "\n", 2)[0], "worktree ")
		}
	}
	if err != nil || tree == "" {
		t.Fatalf("feat worktree not created: %v %s", err, out)
	}
	rm := exec.Command(entry, "rm", "feat", "--repo", repo, "--yes")
	rm.Dir = repo
	if out, err := rm.CombinedOutput(); err == nil || !strings.Contains(string(out), "still run in this worktree") {
		t.Fatalf("legacy rm ignored the running native program: %v %s", err, out)
	}
	if _, err := os.Stat(tree); err != nil {
		t.Fatalf("refused removal changed the tree: %v", err)
	}
	send("\x1b/")
	send("buffer.remove")
	checkStart := time.Now()
	if err := outer.write([]byte("\r")); err != nil {
		t.Fatal(err)
	}
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "Confirm removal") })
	t.Log("remove to confirmation", time.Since(checkStart))
	send("\x1b[B")
	removeStart := time.Now()
	if err := outer.write([]byte("\r")); err != nil {
		t.Fatal(err)
	}
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "TREE_repo") })
	t.Log("confirm removal to previous program output", time.Since(removeStart))
	nativeAwait(t, func() bool {
		_, err := os.Stat(gate + ".started")
		screen := outer.text()
		return err == nil && strings.Contains(screen, "TREE_repo") && strings.Contains(screen, "Removing feat")
	})
	send("background\r")
	nativeAwait(t, func() bool {
		screen := outer.text()
		return strings.Contains(screen, "REPLY_background") && strings.Contains(screen, "Removing feat")
	})
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	nativeAwait(t, func() bool {
		_, err := os.Stat(tree)
		return os.IsNotExist(err) && strings.Contains(outer.text(), "Removed repo/feat")
	})
	status, err := terminal.Call(ctx, filepath.Join(root, "native-host"), terminal.Request{Op: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	featID := workspace.IDForPath(tree)
	for _, info := range status.Status.Terminals {
		if info.WorkspaceID == featID {
			t.Fatalf("removed worktree still holds host slot %s (%s)", info.TerminalID, info.State)
		}
	}
	// Type part of a command during setup. Its suffix must reach the same
	// program even if creation completes between the two writes.
	send("\x1br")
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "1/5") })
	send("\rdeferred\r\r\r")
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "5/5") })
	send("\r")
	nativeAwait(t, func() bool {
		_, err := os.Stat(gate + ".create.started")
		return err == nil && strings.Contains(outer.text(), "Creating deferred")
	})
	send("alive\rsame")
	nativeAwait(t, func() bool {
		screen := outer.text()
		return strings.Contains(screen, "REPLY_alive") && strings.Contains(screen, "Creating deferred") && strings.Contains(screen, "1s")
	})
	if err := os.WriteFile(gate+".create", nil, 0600); err != nil {
		t.Fatal(err)
	}
	nativeAwait(t, func() bool {
		screen := outer.text()
		return strings.Contains(screen, "Ready · repo/deferred") && strings.Contains(screen, "TREE_repo")
	})
	send("-terminal\r")
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "REPLY_same-terminal") })
	send("\x1bw")
	send("deferred\r")
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "TREE_deferred") })
	send("\x1bq")
	nativeAwait(t, func() bool { _, done := outer.clientCode(); return done })
}

func TestNativeConfigShowImportAndGuardWithoutHost(t *testing.T) {
	base := t.TempDir()
	entry := filepath.Join(base, "st")
	if err := os.WriteFile(entry, []byte("#!/bin/sh\n[ \"$1\" = _native-settings ] || exit 2\nprintf 'ST_WINDOWS=agent shell\\000ST_HARNESS=claude\\000ST_SHELL=/bin/zsh\\000'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ST_ENTRYPOINT", entry)
	path := filepath.Join(base, "cfg", "config.toml")
	var out bytes.Buffer
	ctx := context.Background()
	if err := nativeConfigCommand(ctx, "import", path, false, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `resume_argv = ["claude", "--continue"]`) || !strings.Contains(out.String(), `tabs = ["agent", "shell"]`) {
		t.Fatalf("import:\n%s", out.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("import without --write created a file")
	}
	out.Reset()
	if err := nativeConfigCommand(ctx, "import", path, true, &out); err != nil {
		t.Fatal(err)
	}
	if err := nativeConfigCommand(ctx, "import", path, true, &out); err == nil {
		t.Fatal("import overwrote an existing config")
	}
	out.Reset()
	if err := nativeConfigCommand(ctx, "show", path, false, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "# source: "+path) || !strings.Contains(out.String(), `fresh_argv = ["/bin/zsh", "-l"]`) {
		t.Fatalf("show:\n%s", out.String())
	}
	if err := nativeGuard(ctx, filepath.Join(base, "no-native"), base, &out); err != nil {
		t.Fatalf("guard without a host: %v", err)
	}
	stopped := filepath.Join(base, "stopped")
	if err := os.MkdirAll(filepath.Join(stopped, "native-host"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := nativeGuard(ctx, stopped, base, &out); err != nil {
		t.Fatalf("guard with a host that is not listening: %v", err)
	}
	// A host namespace that cannot be checked refuses rather than passing.
	broken := filepath.Join(base, "broken")
	if err := os.MkdirAll(filepath.Join(broken, "native-host"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A restrictive umask can remove the permissions this fixture exercises.
	if err := os.Chmod(filepath.Join(broken, "native-host"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := nativeGuard(ctx, broken, base, &out); err == nil || !strings.Contains(err.Error(), "native guard: cannot check") {
		t.Fatalf("guard passed an uncheckable host: %v", err)
	}
	legacy := filepath.Join(base, "legacy-state")
	t.Setenv("ST_NATIVE_STATE", "")
	rememberNativeRoot(legacy, nativeStateRoot(legacy))
	for i := 0; i < 20; i++ {
		rememberNativeRoot(legacy, filepath.Join(base, fmt.Sprintf("root-%d", i)))
	}
	rememberNativeRoot(legacy, filepath.Join(base, "root-19"))
	roots := nativeRoots(legacy)
	if len(roots) != 20 || roots[19] != filepath.Join(base, "root-19") || slices.Contains(roots, nativeStateRoot(legacy)) {
		t.Fatalf("remembered roots = %v", roots)
	}
}

func TestNativeRemovalGuardFollowsMovedWorktreeIdentity(t *testing.T) {
	base := workspace.CanonicalPath(t.TempDir())
	repo := filepath.Join(base, "repo")
	old := filepath.Join(base, "old")
	moved := filepath.Join(base, "moved")
	git := func(args ...string) {
		t.Helper()
		if b, e := exec.Command("git", args...).CombinedOutput(); e != nil {
			t.Fatalf("git %v: %v %s", args, e, b)
		}
	}
	git("init", "-q", "-b", "main", repo)
	git("-C", repo, "-c", "user.name=Review", "-c", "user.email=review@example.test", "commit", "--allow-empty", "-qm", "initial")
	git("-C", repo, "worktree", "add", "-qb", "feature", old)
	root := filepath.Join(base, "native")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, e := core.OpenNative(ctx, workspace.Options{StateDir: root, Directory: repo, WorktreeRoot: base})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s, _ := c.Snapshot("")
	wid := ""
	for _, w := range s.Workspaces {
		if w.Path == old {
			wid = w.ID
		}
	}
	if wid == "" {
		t.Fatal("no original workspace")
	}
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- terminal.ServeReady(ctx, filepath.Join(root, "native-host"), func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	}
	defer func() {
		cancel()
		if e := <-done; e != nil {
			t.Error(e)
		}
	}()
	r, e := c.Registry(func(context.Context, core.InspectArgs) (workspace.Snapshot, error) { return c.Snapshot("") })
	if e != nil {
		t.Fatal(e)
	}
	args, _ := json.Marshal(core.TerminalLaunchArgs{RequestID: "guard-test", Definition: terminal.Definition{WorkspaceID: wid, Executable: "/bin/sleep", Args: []string{"120"}, Directory: old, Environment: map[string]string{"PATH": os.Getenv("PATH")}, Columns: 80, Rows: 24}})
	if _, e = r.Invoke(ctx, "terminal.launch", args); e != nil {
		t.Fatal(e)
	}
	if e = nativeGuard(ctx, root, old, &bytes.Buffer{}); e == nil {
		t.Fatal("baseline guard failed")
	}
	git("-C", repo, "worktree", "move", old, moved)
	if e = c.Refresh(ctx, repo, core.Origin{}); e != nil {
		t.Fatal(e)
	}
	s, _ = c.Snapshot("")
	found := false
	for _, w := range s.Workspaces {
		found = found || w.ID == wid && w.Path == moved
	}
	if !found {
		t.Fatal("move did not preserve durable workspace identity")
	}
	if e = nativeGuard(ctx, root, moved, &bytes.Buffer{}); e == nil {
		t.Fatalf("removal guard missed running native program after Git moved worktree: durableID=%s pathHash=%s", wid, workspace.IDForPath(moved))
	}
}

func TestNativeRemovalGuardProtectsBackgroundJobs(t *testing.T) {
	base := workspace.CanonicalPath(t.TempDir())
	root := filepath.Join(base, "native")
	dir := filepath.Join(root, "native-host")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- terminal.ServeReady(ctx, dir, func() { close(ready) }) }()
	select {
	case <-ready:
	case e := <-done:
		t.Fatal(e)
	}
	defer func() {
		cancel()
		if e := <-done; e != nil {
			t.Error(e)
		}
	}()
	h, e := terminal.Call(ctx, dir, terminal.Request{Op: "hello"})
	if e != nil {
		t.Fatal(e)
	}
	l := terminal.Launch{RequestID: "background", TerminalID: "background", Generation: 1, Definition: terminal.Definition{WorkspaceID: workspace.IDForPath(base), Executable: "/bin/sh", Args: []string{"-c", "set -m; (trap '' HUP TERM; exec /bin/sleep 120) & sleep .1; exit 9"}, Directory: base, Environment: map[string]string{"PATH": "/usr/bin:/bin"}, Columns: 80, Rows: 24}}
	if _, e = terminal.Call(ctx, dir, terminal.Request{Op: "ensure", Epoch: h.Status.Epoch, Launch: &l}); e != nil {
		t.Fatal(e)
	}
	target := terminal.Target{TerminalID: l.TerminalID, Generation: 1}
	deadline := time.Now().Add(3 * time.Second)
	for {
		r, e := terminal.Call(ctx, dir, terminal.Request{Op: "inspect", Epoch: h.Status.Epoch, Target: &target})
		if e != nil {
			t.Fatal(e)
		}
		if r.Info.State == "exited" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("leader did not exit")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, e = terminal.Call(ctx, dir, terminal.Request{Op: "retire", Epoch: h.Status.Epoch, Target: &target}); e == nil {
		t.Fatal("no live session members remain")
	}
	if e = nativeGuard(ctx, root, base, &bytes.Buffer{}); e == nil {
		t.Fatal("removal guard allowed deletion while exited terminal still owns a live background job")
	}
}

func TestNativeRootsRegistrationPreservesConcurrentHosts(t *testing.T) {
	legacy := filepath.Join(t.TempDir(), "legacy")
	t.Setenv("ST_NATIVE_STATE", "")
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- rememberNativeRoot(legacy, filepath.Join(legacy, fmt.Sprintf("host-%02d", i)))
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	roots, err := readNativeRoots(legacy)
	if err != nil || len(roots) != 32 {
		t.Fatalf("lost hosts: %d, %v", len(roots), err)
	}
	if err := os.WriteFile(nativeRootsFile(legacy), []byte("not-an-absolute-root\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readNativeRoots(legacy); err == nil {
		t.Fatal("corrupt registry was ignored")
	}
	if err := rememberNativeRoot(legacy, filepath.Join(legacy, "new")); err == nil {
		t.Fatal("corrupt registry was overwritten")
	}
}

func TestNativeRemovalGuardProtectsLiveHostWithMissingEndpoint(t *testing.T) {
	base := workspace.CanonicalPath(t.TempDir())
	root := filepath.Join(base, "native")
	dir := filepath.Join(root, "native-host")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- terminal.ServeReady(ctx, dir, func() { close(ready) }) }()
	select {
	case <-ready:
	case e := <-done:
		t.Fatal(e)
	case <-time.After(5 * time.Second):
		t.Fatal("host startup timed out")
	}
	defer func() {
		cancel()
		if e := <-done; e != nil {
			t.Error(e)
		}
	}()
	h, e := terminal.Call(ctx, dir, terminal.Request{Op: "hello"})
	if e != nil {
		t.Fatal(e)
	}
	l := terminal.Launch{RequestID: "test", TerminalID: "test", Generation: 1, Definition: terminal.Definition{WorkspaceID: workspace.IDForPath(base), Executable: "/bin/sleep", Args: []string{"120"}, Directory: base, Environment: map[string]string{"PATH": "/usr/bin:/bin"}, Columns: 80, Rows: 24}}
	if _, e = terminal.Call(ctx, dir, terminal.Request{Op: "ensure", Epoch: h.Status.Epoch, Launch: &l}); e != nil {
		t.Fatal(e)
	}
	if e = os.Remove(filepath.Join(os.Getenv("SUPERTREE_TEST_SANDBOX"), "native-sockets", h.Status.Namespace+".sock")); e != nil {
		t.Fatal(e)
	}
	running, e := terminal.Running(dir)
	if e != nil || !running {
		t.Fatalf("host stopped unexpectedly: %v %v", running, e)
	}
	if e = nativeGuard(ctx, root, base, &bytes.Buffer{}); e == nil {
		t.Fatal("guard allowed removal while a live host and program survive a missing socket endpoint")
	}
}

func TestNativeRegistryRejectsStateOutsideTestScope(t *testing.T) {
	sandbox := t.TempDir()
	outside := t.TempDir()
	t.Setenv("SUPERTREE_TEST_SANDBOX", sandbox)
	t.Setenv("ST_NATIVE_STATE", "")
	if err := rememberNativeRoot(outside, filepath.Join(sandbox, "native")); err == nil {
		t.Fatal("registry escaped test namespace")
	}
	if _, err := os.Stat(nativeRootsFile(outside)); !os.IsNotExist(err) {
		t.Fatal("unsafe test wrote registry metadata")
	}
	if _, err := readNativeRoots(outside); err == nil {
		t.Fatal("unsafe test read registry metadata")
	}
}
