package core_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/terminal"
)

func TestRetireRequiresHiddenStoppedOwnershipAndReconcilesLostReply(t *testing.T) {
	options, repo := fixture(t)
	rejectLegacyTools(t)
	ctx := context.Background()
	dir := filepath.Join(options.StateDir, "native-host")
	hostCtx, cancel := context.WithCancel(ctx)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- terminal.ServeReady(hostCtx, dir, func() { close(ready) }) }()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("host startup")
	}
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	c, err := core.OpenNative(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r := nativeRegistry(t, c)
	snapshot, _ := c.Snapshot("")
	wid := snapshot.Workspaces[0].ID
	launch := func(id, script string) terminal.Info {
		v, err := callNative(ctx, r, "terminal.launch", core.TerminalLaunchArgs{RequestID: id, Definition: terminal.Definition{WorkspaceID: wid, Executable: "/bin/sh", Args: []string{"-c", script}, Directory: repo, Environment: map[string]string{"PATH": "/bin:/usr/bin"}, Columns: 80, Rows: 24}})
		if err != nil {
			t.Fatal(err)
		}
		return v.(terminal.Info)
	}
	visible := launch("visible", "exec cat")
	hidden := launch("hidden", "exec cat")
	doc := nativeDocument(wid, "shell")
	doc.Terminals = []buffer.Terminal{{ID: visible.TerminalID}, {ID: hidden.TerminalID}}
	doc.Tabs[0].Nodes[0].TerminalID = visible.TerminalID
	if _, err = callNative(ctx, r, "buffer.save", core.BufferSave{Edits: []core.BufferEdit{{Buffer: doc}}}); err != nil {
		t.Fatal(err)
	}
	retire := core.TerminalRetireArgs{WorkspaceID: wid, ExpectedRevision: 1, Target: terminal.Target{TerminalID: hidden.TerminalID, Generation: 1}}
	if _, err = callNative(ctx, r, "terminal.retire", retire); err == nil {
		t.Fatal("retired running program")
	}
	bad := retire
	bad.Target.TerminalID = visible.TerminalID
	if _, err = callNative(ctx, r, "terminal.retire", bad); err == nil {
		t.Fatal("retired placed program")
	}
	if _, err = callNative(ctx, r, "terminal.stop", core.TerminalActionArgs{WorkspaceID: wid, Target: retire.Target}); err != nil {
		t.Fatal(err)
	}
	bad = retire
	bad.ExpectedRevision = 99
	if _, err = callNative(ctx, r, "terminal.retire", bad); err == nil {
		t.Fatal("retired with stale revision")
	}
	hello, err := terminal.Call(ctx, dir, terminal.Request{Op: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	// Model a host success whose reply the controller never saw.
	if _, err = terminal.Call(ctx, dir, terminal.Request{Op: "retire", Epoch: hello.Status.Epoch, Target: &retire.Target}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(options.StateDir, "next", "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TRIGGER refuse_retire BEFORE UPDATE ON documents WHEN OLD.kind='native-buffer-v1' BEGIN SELECT RAISE(ABORT,'fixture metadata failure'); END`); err != nil {
		t.Fatal(err)
	}
	_, err = callNative(ctx, r, "terminal.retire", retire)
	if err == nil {
		t.Fatal("metadata failure injection did not stop retirement")
	}
	if _, err = db.Exec("DROP TRIGGER refuse_retire"); err != nil {
		t.Fatal(err)
	}
	// A new controller reconciles the durable intent even though the retired
	// terminal no longer has an inventory row or picker generation.
	if err = c.Close(); err != nil {
		t.Fatal(err)
	}
	c, err = core.OpenNative(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r = nativeRegistry(t, c)
	v, err := callNative(ctx, r, "native.session", struct{}{})
	if err != nil {
		t.Fatal("could not reconcile retirement after restart", err)
	}
	saved := v.(core.NativeSession).Buffers.Buffers[0]
	if len(saved.Buffer.Terminals) != 1 || saved.Buffer.Terminals[0].ID != visible.TerminalID {
		t.Fatal("retirement removed sibling metadata")
	}
	after, err := terminal.Call(ctx, dir, terminal.Request{Op: "hello"})
	if err != nil || len(after.Status.Terminals) != 1 || after.Status.Terminals[0].PID != visible.PID {
		t.Fatal("retirement replaced sibling program", err)
	}
}
