package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/store"
	"github.com/dawksh/supertree/internal/terminal"
)

func TestNativeCloseStopsAndRemovesOnlySelectedPane(t *testing.T) {
	options, repo := fixture(t)
	tree := filepath.Join(options.WorktreeRoot, "feature")
	git(t, repo, "worktree", "add", "-q", "-b", "feature", tree)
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
	defer func() { c.Close() }()
	r := nativeRegistry(t, c)
	invoke := func(name string, args any) any {
		t.Helper()
		value, err := callNative(ctx, r, name, args)
		if err != nil {
			t.Fatal(name, err)
		}
		return value
	}
	reject := func(code string, args core.PaneArgs) {
		t.Helper()
		_, err := callNative(ctx, r, "pane.close", args)
		var coded *command.Error
		if !errors.As(err, &coded) || coded.Code != code {
			t.Fatalf("want %s, got %v", code, err)
		}
	}
	snapshot, _ := c.Snapshot("")
	a, b := "", ""
	for _, w := range snapshot.Workspaces {
		if w.Path == repo {
			a = w.ID
		} else if w.Path == tree {
			b = w.ID
		}
	}
	if a == "" || b == "" {
		t.Fatal("missing worktrees")
	}
	launch := func(id, wid, script string) terminal.Info {
		t.Helper()
		cwd := repo
		if wid == b {
			cwd = tree
		}
		return invoke("terminal.launch", core.TerminalLaunchArgs{RequestID: id, Definition: terminal.Definition{WorkspaceID: wid, Executable: "/bin/sh", Args: []string{"-c", script}, Directory: cwd, Environment: map[string]string{"PATH": "/usr/bin:/bin"}, Columns: 80, Rows: 24}}).(terminal.Info)
	}
	sibling := launch("sibling", a, "exec cat")
	extra := launch("extra", a, "exec cat")
	foreign := launch("foreign", b, "exec cat")
	stubborn := launch("stubborn", a, `trap '' HUP TERM; printf 'IGNORE_READY\n'; while :; do sleep 1; done`)
	docA, docB := nativeDocument(a, "agent", "editor", "shell"), nativeDocument(b, "agent")
	docA.Terminals = []buffer.Terminal{{ID: sibling.TerminalID}, {ID: extra.TerminalID}, {ID: stubborn.TerminalID}}
	for i, info := range []terminal.Info{sibling, extra, stubborn} {
		docA.Tabs[i].Nodes[0].TerminalID = info.TerminalID
	}
	docB.Terminals = []buffer.Terminal{{ID: foreign.TerminalID}}
	docB.Tabs[0].Nodes[0].TerminalID = foreign.TerminalID
	invoke("buffer.save", core.BufferSave{Edits: []core.BufferEdit{{Buffer: docA}, {Buffer: docB}}})
	session := func() core.NativeSession {
		t.Helper()
		return invoke("native.session", struct{}{}).(core.NativeSession)
	}
	state := session()
	view, err := terminal.OpenView(ctx, dir, a)
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	revisions := func() map[string]int64 {
		m := map[string]int64{}
		for _, s := range state.Buffers.Buffers {
			m[s.Buffer.WorkspaceID] = s.Revision
		}
		return m
	}
	closeArgs := func(id, tab, pane string, info terminal.Info) core.PaneArgs {
		return core.PaneArgs{RequestID: id, WorkspaceID: a, ExpectedRevisions: revisions(), View: view.Claim.Token, Change: buffer.Change{TabID: tab, PaneID: pane}, Target: &terminal.Target{TerminalID: info.TerminalID, Generation: info.Generation}}
	}
	active := func(id string) bool {
		t.Helper()
		response, err := terminal.Call(ctx, dir, terminal.Request{Op: "activity", Epoch: state.Host.Epoch})
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range response.Active {
			if i.TerminalID == id {
				return true
			}
		}
		return false
	}
	// Merge into the first tab just like an extra program beside the shell.
	invoke("tab.merge", core.PaneArgs{RequestID: "merge-extra", WorkspaceID: a, ExpectedRevisions: revisions(), View: view.Claim.Token, Source: buffer.Location{WorkspaceID: a, TabID: "editor", PaneID: "editor-pane"}, Destination: buffer.Location{WorkspaceID: a, TabID: "agent", PaneID: "extra-pane"}, Change: buffer.Change{TargetPaneID: "agent-pane", SplitID: "extra-split", Axis: "columns", Ratio: 50}})
	state = session()
	closeExtra := closeArgs("close-extra", "agent", "extra-pane", extra)
	stale := closeExtra
	stale.ExpectedRevisions = map[string]int64{a: 1, b: 1}
	reject("conflict", stale)
	stale = closeExtra
	stale.View = "stale-view"
	_, err = callNative(ctx, r, "pane.close", stale)
	if err == nil {
		t.Fatal("stale view accepted")
	}
	stale = closeExtra
	target := *stale.Target
	target.Generation++
	stale.Target = &target
	reject("stale_generation", stale)
	stale = closeExtra
	target = *stale.Target
	target.TerminalID = sibling.TerminalID
	stale.Target = &target
	reject("invalid_arguments", stale)
	if !active(extra.TerminalID) || !active(sibling.TerminalID) {
		t.Fatal("invalid close stopped a program")
	}
	invoke("pane.close", closeExtra)
	state = session()
	if active(extra.TerminalID) || !active(sibling.TerminalID) {
		t.Fatal("close did not stop exactly its target")
	}
	for _, saved := range state.Buffers.Buffers {
		if saved.Buffer.WorkspaceID != a {
			continue
		}
		if len(saved.Buffer.Loans) != 0 || saved.Buffer.Tabs[0].Root != "agent-pane" || saved.Buffer.Tabs[1].Root != "editor-pane" {
			t.Fatal("merged close failed to collapse and return the stopped source")
		}
	}
	// Replaying a lost reply must not stop a later explicitly restarted generation.
	restarted := invoke("terminal.restart", core.TerminalActionArgs{WorkspaceID: a, RequestID: "restart-extra", Target: *closeExtra.Target}).(terminal.Info)
	invoke("pane.close", closeExtra)
	state = session()
	if restarted.Generation != 2 || !active(extra.TerminalID) {
		t.Fatal("close replay stopped the new generation")
	}
	// Cross-worktree close removes the destination and returns a stopped source.
	invoke("terminal.borrow", core.PaneArgs{RequestID: "borrow", WorkspaceID: a, ExpectedRevisions: revisions(), View: view.Claim.Token, Source: buffer.Location{WorkspaceID: b, TabID: "agent", PaneID: "agent-pane"}, Destination: buffer.Location{WorkspaceID: a, TabID: "agent", PaneID: "foreign-pane"}, Change: buffer.Change{TargetPaneID: "agent-pane", SplitID: "foreign-split", Axis: "columns", Ratio: 50}})
	state = session()
	borrowed := closeArgs("close-borrowed", "agent", "foreign-pane", foreign)
	sourceView, err := terminal.OpenView(ctx, dir, b)
	if err != nil {
		t.Fatal(err)
	}
	reject("writer_busy", borrowed)
	sourceView.Close()
	if !active(foreign.TerminalID) {
		t.Fatal("source view conflict stopped the borrowed program")
	}
	borrowed.RequestID = "close-borrowed-after-view"
	missing := borrowed
	missing.ExpectedRevisions = map[string]int64{a: revisions()[a]}
	reject("invalid_arguments", missing)
	if !active(foreign.TerminalID) {
		t.Fatal("missing source revision stopped foreign program")
	}
	invoke("pane.close", borrowed)
	state = session()
	if active(foreign.TerminalID) || !active(sibling.TerminalID) {
		t.Fatal("borrowed close stopped wrong terminal")
	}
	for _, saved := range state.Buffers.Buffers {
		if len(saved.Buffer.Loans) != 0 {
			t.Fatal("close left a dangling loan")
		}
	}
	// A refused graceful stop keeps its placement, ready for a separately confirmed force.
	deadline := time.Now().Add(5 * time.Second)
	for {
		response, err := terminal.Call(ctx, dir, terminal.Request{Op: "screen", Epoch: state.Host.Epoch, Target: &terminal.Target{TerminalID: stubborn.TerminalID, Generation: 1}})
		if err != nil {
			t.Fatal(err)
		}
		text := ""
		for _, cell := range response.Screen.Cells {
			text += cell.Text
		}
		if strings.Contains(text, "IGNORE_READY") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stubborn process not ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stubbornClose := closeArgs("close-stubborn", "shell", "shell-pane", stubborn)
	before := revisions()[a]
	reject("stop_pending", stubbornClose)
	state = session()
	if revisions()[a] != before || !active(stubborn.TerminalID) {
		t.Fatal("failed stop removed or forced the pane")
	}
	stubbornClose.RequestID = "force-close-stubborn"
	stubbornClose.Force = true
	invoke("pane.close", stubbornClose)
	state = session()
	if active(stubborn.TerminalID) {
		t.Fatal("forced close left jobs running")
	}
	for _, saved := range state.Buffers.Buffers {
		if saved.Buffer.WorkspaceID == a && saved.Buffer.Tabs[2].Root != "" {
			t.Fatal("ordinary close left its stopped pane visible")
		}
	}
	// Recover an interrupted close after stop succeeded but before metadata commit.
	closing := closeArgs("unused", "agent", "agent-pane", sibling)
	var saved core.SavedBuffer
	var beforeBinding terminal.Binding
	for _, s := range state.Buffers.Buffers {
		if s.Buffer.WorkspaceID == a {
			saved = s
		}
	}
	for _, binding := range state.Bindings {
		if binding.TerminalID == sibling.TerminalID {
			beforeBinding = binding
		}
	}
	next, err := buffer.Edit(saved.Buffer, buffer.Change{Operation: "hide", TabID: "agent", PaneID: "agent-pane"})
	if err != nil {
		t.Fatal(err)
	}
	after := beforeBinding
	after.Version++
	after.Location = buffer.Location{}
	placement := terminal.Placement{OperationID: "interrupted-close", View: view.Claim.Token, Before: []terminal.Binding{beforeBinding}, After: []terminal.Binding{after}}
	intent := map[string]any{"kind": "pane.close", "fingerprint": "injected-close", "epoch": state.Host.Epoch, "phase": "intent", "edits": []core.BufferEdit{{ExpectedRevision: saved.Revision, Buffer: next}}, "placement": placement, "stop": closing.Target}
	s, err := store.Open(options.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.PutDocument(ctx, "native-placement-operation-v1", placement.OperationID, intent, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = terminal.Call(ctx, dir, terminal.Request{Op: "placement.prepare", Epoch: state.Host.Epoch, Placement: &placement}); err != nil {
		t.Fatal(err)
	}
	if _, err = terminal.Call(ctx, dir, terminal.Request{Op: "stop", Epoch: state.Host.Epoch, Target: closing.Target}); err != nil {
		t.Fatal(err)
	}
	_, err = callNative(ctx, r, "terminal.restart", core.TerminalActionArgs{WorkspaceID: a, RequestID: "unsafe-restart", Target: *closing.Target})
	var coded *command.Error
	if !errors.As(err, &coded) || coded.Code != "placement_pending" {
		t.Fatalf("pending close allowed restart: %v", err)
	}
	c.Close()
	c, err = core.OpenNative(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	r = nativeRegistry(t, c)
	state = session()
	if active(sibling.TerminalID) || !active(extra.TerminalID) {
		t.Fatal("recovery changed the wrong process")
	}
	for _, saved := range state.Buffers.Buffers {
		if saved.Buffer.WorkspaceID == a && saved.Buffer.Tabs[0].Root != "" {
			t.Fatal("recovery left the stopped pane")
		}
	}
	docs, err := s.Documents(ctx, "native-placement-operation-v1")
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range docs {
		if doc.ID == placement.OperationID {
			var op map[string]any
			if json.Unmarshal(doc.Data, &op) != nil || op["phase"] != "complete" {
				t.Fatal("close journal did not settle")
			}
		}
	}
}
