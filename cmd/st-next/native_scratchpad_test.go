package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workspace"
)

func TestNativeScratchpadsWithRealEditorAndRecovery(t *testing.T) {
	nvim, err := exec.LookPath("nvim")
	if err != nil {
		t.Skip("real Neovim is required")
	}
	base := t.TempDir()
	repo, other := filepath.Join(base, "repo"), filepath.Join(base, "other")
	root, config := filepath.Join(base, "native"), filepath.Join(base, "native.toml")
	t.Setenv("ST_NATIVE_STATE", root)
	t.Setenv("ST_NATIVE_CONFIG", config)
	t.Setenv("ST_WORKTREE_ROOT", filepath.Join(base, "trees"))
	t.Setenv("ST_AGENT_TOOLS", "0")
	if err := os.WriteFile(config, []byte(fmt.Sprintf(`version=1
tabs=["shell"]
[programs.shell]
role="shell"
fresh_argv=["/bin/sh", "-i"]
cwd="."
[programs.shell.env]
PS1="SCRATCHPAD_SHELL> "
[programs.editor]
role="editor"
fresh_argv=[%q, "--clean"]
cwd="."
`, nvim)), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(exe string, args ...string) string {
		t.Helper()
		out, err := exec.Command(exe, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", exe, args, err, out)
		}
		return string(out)
	}
	run("git", "init", "-q", "-b", "main", repo)
	run("git", "-C", repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "base", "--allow-empty")
	run("git", "-C", repo, "worktree", "add", "-qb", "other", other)
	binary := nativeWorkspaceBinary(t, base)
	dir := filepath.Join(root, "native-host")
	t.Cleanup(func() {
		_, _ = exec.Command(binary, "native", "daemon", "stop").CombinedOutput()
		ctx := context.Background()
		if hello, err := terminal.Call(ctx, dir, terminal.Request{Op: "hello"}); err == nil {
			_, _ = terminal.Call(ctx, dir, terminal.Request{Op: "shutdown", Epoch: hello.Status.Epoch, Force: true})
			nativeAwait(t, func() bool { running, err := terminal.Running(dir); return err == nil && !running })
		}
	})
	args := []string{"native", "open", "--directory", repo}
	outer := startNativeClientPTY(t, binary, args, 110, 30)
	await := func(marker string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if strings.Contains(outer.text(), marker) {
				return
			}
			if _, done := outer.clientCode(); done {
				break
			}
		}
		t.Fatalf("waiting for %q:\n%s", marker, outer.text())
	}
	send := func(keys string) {
		t.Helper()
		if err := outer.write([]byte(keys)); err != nil {
			t.Fatal(err)
		}
	}
	picker := func() {
		t.Helper()
		send("\x1b ")
		await("Actions")
		send("scratchpad.pick\r")
		await("New scratchpad")
	}
	create := func(title, body string) {
		t.Helper()
		send("New scratchpad\r")
		await("Name the scratchpad")
		send(title + "\r")
		await("scratchpad.md")
		send("i" + body + "\x1b:wq\r")
		await("Scratchpad saved")
	}
	call := func(method string, args, result any) error {
		t.Helper()
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := rpc.Call(ctx, rpc.SocketPath(root), method, raw, rpc.Meta{})
		if err != nil {
			return err
		}
		return json.Unmarshal(out, result)
	}
	mustCall := func(method string, args, result any) {
		t.Helper()
		if err := call(method, args, result); err != nil {
			t.Fatal(method, err)
		}
	}
	await("SCRATCHPAD_SHELL>")
	send("marker=kept\r")
	picker()
	create("Review notes", "private context 界")
	picker()
	create("Questions", "follow up")

	var snapshot workspace.Snapshot
	mustCall("workspace.inspect", core.InspectArgs{}, &snapshot)
	var wid, oid string
	for _, checkout := range snapshot.Workspaces {
		switch checkout.Branch {
		case "main":
			wid = checkout.ID
		case "other":
			oid = checkout.ID
		}
	}
	if wid == "" || oid == "" {
		t.Fatalf("missing worktrees: %+v", snapshot.Workspaces)
	}
	var notes []core.ScratchpadInfo
	mustCall("scratchpad.list", core.InspectArgs{WorkspaceID: wid}, &notes)
	if len(notes) != 2 || notes[1].Title != "Review notes" || notes[1].Revision != 2 {
		t.Fatalf("unexpected scratchpads: %+v", notes)
	}
	id := notes[1].ID
	var original core.Scratchpad
	mustCall("scratchpad.read", core.ScratchpadArgs{WorkspaceID: wid, ID: id}, &original)
	if original.Text != "private context 界\n" {
		t.Fatalf("unexpected saved text: %q", original.Text)
	}
	mustCall("scratchpad.list", core.InspectArgs{WorkspaceID: oid}, &notes)
	if len(notes) != 0 {
		t.Fatal("scratchpads appeared in another worktree")
	}
	var rpcErr *command.Error
	if err := call("scratchpad.read", core.ScratchpadArgs{WorkspaceID: oid, ID: id}, &original); !errors.As(err, &rpcErr) || rpcErr.Code != "not_found" {
		t.Fatalf("cross-worktree read: %v", err)
	}

	picker()
	send("Review notes\r")
	await("private context 界")
	update := core.ScratchpadSave{WorkspaceID: wid, ID: id, ExpectedRevision: 2, Text: "another edit\n"}
	var newer core.Scratchpad
	mustCall("scratchpad.save", update, &newer)
	mustCall("scratchpad.save", update, &newer) // Retry after a lost reply.
	if newer.Revision != 3 {
		t.Fatalf("unexpected retry revision: %d", newer.Revision)
	}
	send("ggdGiunsaved draft\x1b:wq\r")
	await("The scratchpad changed since it was opened")
	picker()
	send("Recover Review notes\r")
	await("Recover as a new scratchpad")
	send("\r")
	await("Scratchpad recovered")
	mustCall("scratchpad.read", core.ScratchpadArgs{WorkspaceID: wid, ID: id}, &original)
	if original.Text != "another edit\n" || original.Revision != 3 {
		t.Fatalf("recovery replaced the current revision: %+v", original)
	}
	send("printf 'shell_%s\\n' \"$marker\"\r")
	await("shell_kept")
	send("\x1bq")
	nativeAwait(t, func() bool { _, done := outer.clientCode(); return done })
	outer.close()
	run(binary, "native", "daemon", "stop")
	outer = startNativeClientPTY(t, binary, args, 110, 30)
	await("SCRATCHPAD_SHELL>")
	picker()
	await("Review notes (recovered)")
	mustCall("scratchpad.list", core.InspectArgs{WorkspaceID: wid}, &notes)
	if len(notes) != 3 || notes[2].Title != "Review notes (recovered)" {
		t.Fatalf("unexpected notes after reconnect: %+v", notes)
	}
	var recovered core.Scratchpad
	mustCall("scratchpad.read", core.ScratchpadArgs{WorkspaceID: wid, ID: notes[2].ID}, &recovered)
	if recovered.Text != "unsaved draft\n" {
		t.Fatalf("recovered text: %q", recovered.Text)
	}
	if status := run("git", "-C", repo, "status", "--porcelain"); status != "" {
		t.Fatalf("scratchpad left files in Git: %s", status)
	}
}
