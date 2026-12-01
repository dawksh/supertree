package core_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/store"
	"github.com/dawksh/supertree/internal/terminal"
)

func TestNativeLiveEditsBorrowReturnAndControlRestart(t *testing.T) {
	options, repo := fixture(t)
	tree := filepath.Join(options.WorktreeRoot, "feature")
	git(t, repo, "worktree", "add", "-q", "-b", "feature", tree)
	rejectLegacyTools(t)
	ctx := context.Background()
	dir := filepath.Join(options.StateDir, "native-host")
	hostCtx, stopHost := context.WithCancel(ctx)
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- terminal.ServeReady(hostCtx, dir, func() { close(ready) }) }()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("host startup")
	}
	defer func() {
		stopHost()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	c, err := core.OpenNative(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if c != nil {
			c.Close()
		}
	}()
	r := nativeRegistry(t, c)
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
		t.Fatal("missing fixtures")
	}
	infos := []terminal.Info{}
	defs := []terminal.Definition{}
	for i, wid := range []string{a, a, b} {
		cwd := repo
		if wid == b {
			cwd = tree
		}
		definition := terminal.Definition{WorkspaceID: wid, Executable: "/bin/sh", Args: []string{"-c", "exec cat"}, Directory: cwd, Environment: map[string]string{"PATH": "/usr/bin:/bin"}, Columns: 80, Rows: 24}
		defs = append(defs, definition)
		value, err := callNative(ctx, r, "terminal.launch", core.TerminalLaunchArgs{RequestID: []string{"agent", "editor", "other"}[i], Definition: definition})
		if err != nil {
			t.Fatal(err)
		}
		infos = append(infos, value.(terminal.Info))
	}
	docA := nativeDocument(a, "agent", "editor", "shell")
	docA.Terminals = nil
	for i := range 2 {
		docA.Terminals = append(docA.Terminals, buffer.Terminal{ID: infos[i].TerminalID})
		docA.Tabs[i].Nodes[0].TerminalID = infos[i].TerminalID
	}
	docA.Tabs[2].Root = ""
	docA.Tabs[2].Nodes = []buffer.Node{}
	docB := nativeDocument(b, "agent")
	docB.Terminals = []buffer.Terminal{{ID: infos[2].TerminalID}}
	docB.Tabs[0].Nodes[0].TerminalID = infos[2].TerminalID
	if _, err = callNative(ctx, r, "buffer.save", core.BufferSave{Edits: []core.BufferEdit{{Buffer: docA}, {Buffer: docB}}}); err != nil {
		t.Fatal(err)
	}
	session := func() core.NativeSession {
		t.Helper()
		value, err := callNative(ctx, r, "native.session", struct{}{})
		if err != nil {
			t.Fatal(err)
		}
		return value.(core.NativeSession)
	}
	state := session()
	if len(state.Programs) != 3 {
		t.Fatal("missing safe program labels")
	}
	encoded, _ := json.Marshal(state)
	if strings.Contains(string(encoded), "exec cat") || strings.Contains(string(encoded), "/usr/bin:/bin") {
		t.Fatal("navigation labels exposed launch arguments or environment values")
	}
	for _, program := range state.Programs {
		if program.Label != "sh" {
			t.Fatal("program title did not reflect its executable")
		}
	}
	view, err := terminal.OpenView(ctx, dir, a)
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	revisions := func(s core.NativeSession) map[string]int64 {
		m := map[string]int64{}
		for _, b := range s.Buffers.Buffers {
			m[b.Buffer.WorkspaceID] = b.Revision
		}
		return m
	}
	binding := func(id string) terminal.Binding {
		for _, b := range state.Bindings {
			if b.TerminalID == id {
				return b
			}
		}
		t.Fatal("missing binding")
		return terminal.Binding{}
	}
	writer, err := terminal.DialManagedAttachment(ctx, dir, terminal.Target{TerminalID: infos[1].TerminalID, Generation: 1}, false, view.Claim.Token, binding(infos[1].TerminalID).Version)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	merge := core.PaneArgs{RequestID: "merge", WorkspaceID: a, ExpectedRevisions: map[string]int64{a: 1}, View: view.Claim.Token, Source: buffer.Location{WorkspaceID: a, TabID: "editor", PaneID: "editor-pane"}, Destination: buffer.Location{WorkspaceID: a, TabID: "agent", PaneID: "merged"}, Change: buffer.Change{TargetPaneID: "agent-pane", SplitID: "merge-split", Axis: "columns", Ratio: 50}}
	if _, err = callNative(ctx, r, "tab.merge", merge); err != nil {
		t.Fatal(err)
	}
	select {
	case <-writer.Done():
	case <-time.After(time.Second):
		t.Fatal("old writer survived merge")
	}
	if _, err = callNative(ctx, r, "tab.merge", merge); err != nil {
		t.Fatal("identical replay", err)
	}
	changed := merge
	changed.Change.Ratio = 60
	if _, err = callNative(ctx, r, "tab.merge", changed); err == nil {
		t.Fatal("changed request payload accepted")
	}
	state = session()
	saved := state.Buffers.Buffers[slices.IndexFunc(state.Buffers.Buffers, func(s core.SavedBuffer) bool { return s.Buffer.WorkspaceID == a })]
	if len(saved.Buffer.Loans) != 1 || len(saved.Buffer.Tabs) != 3 {
		t.Fatal("merge invented a tab or lost loan")
	}
	if _, err = callNative(ctx, r, "buffer.save", core.BufferSave{Edits: []core.BufferEdit{{ExpectedRevision: saved.Revision, Buffer: saved.Buffer}}}); err == nil {
		t.Fatal("raw save bypassed managed placement")
	}
	ret := core.PaneArgs{RequestID: "return-local", WorkspaceID: a, ExpectedRevisions: map[string]int64{a: saved.Revision}, View: view.Claim.Token, LoanID: saved.Buffer.Loans[0].ID}
	if _, err = callNative(ctx, r, "terminal.return", ret); err != nil {
		t.Fatal(err)
	}
	state = session()
	borrow := core.PaneArgs{RequestID: "borrow", WorkspaceID: a, ExpectedRevisions: revisions(state), View: view.Claim.Token, Source: buffer.Location{WorkspaceID: b, TabID: "agent", PaneID: "agent-pane"}, Destination: buffer.Location{WorkspaceID: a, TabID: "agent", PaneID: "foreign"}, Change: buffer.Change{TargetPaneID: "agent-pane", SplitID: "borrow-split", Axis: "columns", Ratio: 50}}
	if _, err = callNative(ctx, r, "terminal.borrow", borrow); err != nil {
		t.Fatal(err)
	}
	state = session()
	// The view belongs to the host, so stopping/reopening control neither grants
	// a second writer nor changes any PID, generation or worktree ownership.
	if err = c.Close(); err != nil {
		t.Fatal(err)
	}
	c, err = core.OpenNative(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	r = nativeRegistry(t, c)
	state = session()
	if competing, err := terminal.OpenView(ctx, dir, a); err == nil {
		competing.Close()
		t.Fatal("control restart forgot host-held view")
	}
	var loan buffer.Loan
	for _, s := range state.Buffers.Buffers {
		for _, l := range s.Buffer.Loans {
			if l.TerminalID == infos[2].TerminalID {
				loan = l
			}
		}
	}
	if loan.ID == "" {
		t.Fatal("loan disappeared across control restart")
	}
	ret = core.PaneArgs{RequestID: "return-cross", WorkspaceID: a, ExpectedRevisions: revisions(state), View: view.Claim.Token, LoanID: loan.ID}
	if _, err = callNative(ctx, r, "terminal.return", ret); err != nil {
		t.Fatal(err)
	}
	state = session()
	fresh := core.PaneArgs{RequestID: "fresh", Recipe: "agent", WorkspaceID: a, ExpectedRevisions: map[string]int64{a: revisions(state)[a]}, View: view.Claim.Token, Definition: &defs[0], Change: buffer.Change{TabID: "shell"}}
	if _, err = callNative(ctx, r, "pane.split", fresh); err != nil {
		t.Fatal(err)
	}
	if _, err = callNative(ctx, r, "pane.split", fresh); err != nil {
		t.Fatal(err)
	}
	state = session()
	foundRecipe := false
	for _, name := range state.Recipes {
		foundRecipe = foundRecipe || name == "agent"
	}
	if !foundRecipe {
		t.Fatal("fresh split lost its atomically saved recipe")
	}
	if len(state.Host.Terminals) != 4 {
		t.Fatal("fresh retry spawned a duplicate")
	}
	for _, old := range infos {
		now := state.Host.Terminals[slices.IndexFunc(state.Host.Terminals, func(i terminal.Info) bool { return i.TerminalID == old.TerminalID })]
		if now.PID != old.PID || now.Generation != old.Generation || now.WorkspaceID != old.WorkspaceID {
			t.Fatal("placement changed runtime identity")
		}
	}
	// Inject an interrupted hide after the input fence. Reopening control must
	// commit from its durable intent, never infer completion from diagnostic PID.
	state = session()
	oldBinding := binding(infos[0].TerminalID)
	after := oldBinding
	after.Version++
	after.Location = buffer.Location{}
	op := terminal.Placement{OperationID: "crash-hide", View: view.Claim.Token, Before: []terminal.Binding{oldBinding}, After: []terminal.Binding{after}}
	var selected core.SavedBuffer
	for _, s := range state.Buffers.Buffers {
		if s.Buffer.WorkspaceID == a {
			selected = s
		}
	}
	next, err := buffer.Edit(selected.Buffer, buffer.Change{Operation: "hide", TabID: "agent", PaneID: "agent-pane"})
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(options.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	intent := map[string]any{"kind": "pane.edit", "fingerprint": "injected-crash", "epoch": state.Host.Epoch, "phase": "intent", "edits": []core.BufferEdit{{ExpectedRevision: selected.Revision, Buffer: next}}, "placement": op}
	if _, err = s.PutDocument(ctx, "native-placement-operation-v1", "crash-hide", intent, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = terminal.Call(ctx, dir, terminal.Request{Op: "placement.prepare", Epoch: state.Host.Epoch, Placement: &op}); err != nil {
		t.Fatal(err)
	}
	c.Close()
	c, err = core.OpenNative(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	r = nativeRegistry(t, c)
	state = session()
	raw, _ := s.Documents(ctx, "native-placement-operation-v1")
	for _, d := range raw {
		if d.ID == "crash-hide" {
			var value map[string]any
			_ = json.Unmarshal(d.Data, &value)
			if value["phase"] != "complete" {
				t.Fatal("interrupted operation not settled")
			}
		}
	}
	// Inject the second crash window: metadata and operation phase committed,
	// but the host still holds the prepared old placement.
	oldBinding = after
	after = oldBinding
	after.Version++
	after.Location = buffer.Location{WorkspaceID: a, TabID: "shell", PaneID: "restored-agent"}
	op = terminal.Placement{OperationID: "crash-after-commit", View: view.Claim.Token, Before: []terminal.Binding{oldBinding}, After: []terminal.Binding{after}}
	for _, doc := range state.Buffers.Buffers {
		if doc.Buffer.WorkspaceID == a {
			selected = doc
		}
	}
	next, err = buffer.Edit(selected.Buffer, buffer.Change{Operation: "place", TabID: "shell", PaneID: "restored-agent", TerminalID: infos[0].TerminalID, TargetPaneID: selected.Buffer.Tabs[2].Root, SplitID: "restored-split", Axis: "columns", Ratio: 50})
	if err != nil {
		t.Fatal(err)
	}
	intent = map[string]any{"kind": "pane.edit", "fingerprint": "injected-committed", "epoch": state.Host.Epoch, "phase": "committed", "edits": []core.BufferEdit{{ExpectedRevision: selected.Revision, Buffer: next}}, "placement": op}
	if _, err = terminal.Call(ctx, dir, terminal.Request{Op: "placement.prepare", Epoch: state.Host.Epoch, Placement: &op}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.PutDocuments(ctx, []store.DocumentUpdate{{Kind: "native-buffer-v1", ID: a, ExpectedRevision: selected.Revision, Value: next}, {Kind: "native-placement-operation-v1", ID: op.OperationID, Value: intent}}); err != nil {
		t.Fatal(err)
	}
	c.Close()
	c, err = core.OpenNative(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	r = nativeRegistry(t, c)
	state = session()
	if got := binding(infos[0].TerminalID); got != after {
		t.Fatal("committed placement was rolled back or not applied")
	}
	// An old-epoch pending launch is settled without executing its definition.
	lost := map[string]any{"kind": "pane.split", "fingerprint": "injected-lost-host", "epoch": "old-host-epoch", "phase": "committed", "placement": terminal.Placement{OperationID: "lost-host"}, "launch": terminal.Launch{RequestID: "must-not-run", TerminalID: "must-not-run", Generation: 1, Definition: defs[0]}}
	if _, err = s.PutDocument(ctx, "native-placement-operation-v1", "lost-host", lost, 0); err != nil {
		t.Fatal(err)
	}
	count := len(state.Host.Terminals)
	state = session()
	if len(state.Host.Terminals) != count {
		t.Fatal("old host operation relaunched a program")
	}
	s.Close()
	if b := binding(infos[0].TerminalID); b.Location.PaneID != "restored-agent" {
		t.Fatal("recovered placement did not update binding")
	}
}
