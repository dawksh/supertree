package terminal

import (
	"context"
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/buffer"
)

func TestAuthoritativePlacementPrunesOnlyProvenUnusedBindings(t *testing.T) {
	dir := privateTestDir(t)
	h, err := loadHost(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	ctx := context.Background()
	live := testLaunch(dir, "owned", "exec cat")
	info, err := h.ensure(ctx, live, false)
	if err != nil {
		t.Fatal(err)
	}
	// Model a durable receipt whose commit acknowledgement was lost before
	// h.current was installed. It must survive even without a cached identity.
	save := h.save
	h.save = func(dir string, j journal) error {
		if err := save(dir, j); err != nil {
			return err
		}
		return os.ErrPermission
	}
	_, err = h.ensure(ctx, testLaunch(dir, "uncertain", "exit 0"), false)
	assertCode(t, err, "receipt_uncertain")
	h.save = save
	if h.current["uncertain"] != "" || h.processes["uncertain"] != nil {
		t.Fatal("uncertain receipt fixture has an in-memory runtime")
	}
	kept := []string{"owned", "uncertain", "writer", "reader", "prepared-before", "prepared-after"}
	for _, id := range kept {
		h.bindings[id] = Binding{TerminalID: id, Version: 1}
	}
	h.writers["writer"] = "lease"
	h.writerHandles["reader"] = &writerHandle{}
	h.prepared["pending"] = Placement{OperationID: "pending", Before: []Binding{{TerminalID: "prepared-before"}}, After: []Binding{{TerminalID: "prepared-after"}}}
	for n := len(kept); n < 128; n++ {
		id := fmt.Sprintf("never-admitted-%d", n)
		h.bindings[id] = Binding{TerminalID: id, Version: 1}
	}
	request := Request{Epoch: h.journal.Epoch, Op: "placement", Placement: &Placement{OperationID: "partial", After: []Binding{{TerminalID: "new", Version: 1}}}}
	if r := h.placement(ctx, request); r.Error == nil || r.Error.Code != "resource_limit" || len(h.bindings) != 128 {
		t.Fatal("partial reconciliation pruned bindings", r.Error)
	}
	request.Placement.OperationID = "initial"
	request.Placement.After[0].Version = 2
	if r := h.placement(ctx, request); r.Error == nil || r.Error.Code != "invalid_arguments" || len(h.bindings) != 128 {
		t.Fatal("invalid authoritative reconciliation changed bindings", r.Error)
	}
	request.Placement.After[0].Version = 1
	if r := h.placement(ctx, request); r.Error != nil {
		t.Fatal(r.Error)
	}
	if len(h.bindings) != len(kept)+1 {
		t.Fatal("unused bindings were not reclaimed at capacity", len(h.bindings))
	}
	for _, id := range append(kept, "new") {
		if _, ok := h.bindings[id]; !ok {
			t.Fatal("reconciliation pruned a protected binding", id)
		}
	}
	now := h.info(h.journal.Receipts[h.current["owned"]])
	if now.PID != info.PID || now.Generation != info.Generation || now.State != "running" {
		t.Fatal("binding cleanup replaced an existing program", now)
	}
	if err := h.processes["owned"].writeBytes([]byte("still usable\n")); err != nil {
		t.Fatal("binding cleanup disrupted existing input", err)
	}
}

func TestBindingPrunePreservesStateWhenLedgerCannotBeInspected(t *testing.T) {
	h, err := loadHost(privateTestDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	h.bindings["preserve"] = Binding{TerminalID: "preserve", Version: 1}
	if err := h.ledger.db.Close(); err != nil {
		t.Fatal(err)
	}
	r := h.placement(context.Background(), Request{Epoch: h.journal.Epoch, Op: "placement", Placement: &Placement{OperationID: "initial"}})
	if r.Error == nil || r.Error.Code != "receipt_uncertain" || len(h.bindings) != 1 {
		t.Fatal("uncertain ledger lookup discarded a binding", r.Error)
	}
}

func TestManagedPlacementFencesWriterAndPreservesPTY(t *testing.T) {
	dir, status := testHost(t)
	ctx := context.Background()
	launch := Launch{RequestID: "managed-start", TerminalID: "managed", Generation: 1, Definition: Definition{WorkspaceID: "owner", Executable: "/bin/sh", Args: []string{"-c", "exec cat"}, Directory: dir, Environment: map[string]string{"PATH": "/bin:/usr/bin"}, Columns: 80, Rows: 24}}
	info := mustCall(t, dir, Request{Op: "ensure", Epoch: status.Epoch, Launch: &launch}).Info
	old := Binding{TerminalID: info.TerminalID, Location: buffer.Location{WorkspaceID: "owner", TabID: "agent", PaneID: "agent-pane"}, Version: 1}
	mustCall(t, dir, Request{Op: "placement", Epoch: status.Epoch, Placement: &Placement{OperationID: "initial", After: []Binding{old}}})
	if a, err := DialAttachment(ctx, dir, Target{info.TerminalID, 1}, false); err == nil {
		a.Close()
		t.Fatal("unmanaged writer bypassed placement")
	}
	view, err := OpenView(ctx, dir, "owner")
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if other, err := OpenView(ctx, dir, "owner"); err == nil {
		other.Close()
		t.Fatal("two writable buffer views")
	}
	a, err := DialManagedAttachment(ctx, dir, Target{info.TerminalID, 1}, false, view.Claim.Token, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	key := uv.Key{Code: 'x', Text: "x"}
	if err = a.SendInput(ctx, &key, "", false); err != nil {
		t.Fatal(err)
	}
	readonly, err := DialAttachment(ctx, dir, Target{info.TerminalID, 1}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer readonly.Close()
	after := old
	after.Version++
	after.Location = buffer.Location{WorkspaceID: "destination", TabID: "vim", PaneID: "borrowed"}
	op := Placement{OperationID: "move", View: view.Claim.Token, Before: []Binding{old}, After: []Binding{after}}
	other, err := OpenView(ctx, dir, "destination")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Call(ctx, dir, Request{Op: "placement.prepare", Epoch: status.Epoch, Placement: &op}); err == nil {
		t.Fatal("stole destination view")
	}
	other.Close()
	deadline := time.Now().Add(3 * time.Second)
	for {
		_, err = Call(ctx, dir, Request{Op: "placement.prepare", Epoch: status.Epoch, Placement: &op})
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	mustCall(t, dir, Request{Op: "placement.prepare", Epoch: status.Epoch, Placement: &op})
	select {
	case <-a.Done():
	case <-time.After(time.Second):
		t.Fatal("source writer did not quiesce")
	}
	if err = a.SendInput(ctx, &key, "", false); err == nil {
		t.Fatal("fenced writer still accepted input")
	}
	if stale, err := DialManagedAttachment(ctx, dir, Target{info.TerminalID, 1}, false, view.Claim.Token, 1); err == nil {
		stale.Close()
		t.Fatal("source reacquired writer while prepared")
	}
	mustCall(t, dir, Request{Op: "placement.finish", Epoch: status.Epoch, Placement: &op})
	mustCall(t, dir, Request{Op: "placement.finish", Epoch: status.Epoch, Placement: &op})
	dest, err := OpenView(ctx, dir, "destination")
	if err != nil {
		t.Fatal(err)
	}
	defer dest.Close()
	attached, err := DialManagedAttachment(ctx, dir, Target{info.TerminalID, 1}, false, dest.Claim.Token, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer attached.Close()
	if err = attached.SendInput(ctx, &key, "", false); err != nil {
		t.Fatal(err)
	}
	select {
	case frame := <-attached.Snapshots():
		if frame.Screen.Binding != 2 {
			t.Fatal("old placement frame accepted")
		}
	case <-time.After(time.Second):
		t.Fatal("no managed snapshot")
	}
	now := mustCall(t, dir, Request{Op: "inspect", Epoch: status.Epoch, Target: &Target{info.TerminalID, 1}}).Info
	if now.PID != info.PID || now.Generation != info.Generation || now.WorkspaceID != "owner" {
		t.Fatal("transfer replaced or reowned program")
	}
}

func TestManagedAbortReleasesFenceWithoutResizing(t *testing.T) {
	dir, status := testHost(t)
	ctx := context.Background()
	old := Binding{TerminalID: "not-started", Version: 1, Location: buffer.Location{WorkspaceID: "owner", TabID: "agent", PaneID: "p"}}
	mustCall(t, dir, Request{Op: "placement", Epoch: status.Epoch, Placement: &Placement{OperationID: "initial", After: []Binding{old}}})
	view, err := OpenView(ctx, dir, "owner")
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	after := old
	after.Version++
	after.Location = buffer.Location{}
	op := Placement{OperationID: "hide", View: view.Claim.Token, Before: []Binding{old}, After: []Binding{after}}
	mustCall(t, dir, Request{Op: "placement.prepare", Epoch: status.Epoch, Placement: &op})
	mustCall(t, dir, Request{Op: "placement.abort", Epoch: status.Epoch, Placement: &op})
	bindings := mustCall(t, dir, Request{Op: "placement", Epoch: status.Epoch}).Bindings
	if len(bindings) != 1 || bindings[0] != old {
		t.Fatal("abort changed binding")
	}
}

func TestPlacementCannotFinishOrAbortBeforeInputReaderBarrier(t *testing.T) {
	dir := privateTestDir(t)
	h, err := loadHost(dir)
	if err != nil {
		t.Fatal(err)
	}
	old := Binding{TerminalID: "terminal", Version: 1, Location: buffer.Location{WorkspaceID: "owner", TabID: "tab", PaneID: "pane"}}
	after := old
	after.Version = 2
	after.Location = buffer.Location{}
	h.bindings[old.TerminalID] = old
	server, peer := net.Pipe()
	defer peer.Close()
	defer server.Close()
	readerDone := make(chan struct{})
	h.writers[old.TerminalID] = "old-lease"
	h.writerHandles[old.TerminalID] = &writerHandle{conn: server, done: readerDone, view: "view"}
	op := Placement{OperationID: "fence", View: "view", Before: []Binding{old}, After: []Binding{after}}
	req := Request{Epoch: h.journal.Epoch, Op: "placement.prepare", Placement: &op}
	replies := make(chan Response, 2)
	go func() { replies <- h.placement(context.Background(), req) }()
	deadline := time.Now().Add(time.Second)
	for {
		h.mu.Lock()
		pending := len(h.prepared) == 1
		h.mu.Unlock()
		if pending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no prepare")
		}
		time.Sleep(time.Millisecond)
	}
	go func() { replies <- h.placement(context.Background(), req) }()
	for _, phase := range []string{"placement.finish", "placement.abort"} {
		r := h.placement(context.Background(), Request{Epoch: h.journal.Epoch, Op: phase, Placement: &op})
		if r.Error == nil || r.Error.Code != "placement_pending" {
			t.Fatal("binding changed before old input reader finished", phase)
		}
	}
	select {
	case <-replies:
		t.Fatal("prepare acknowledged an unfinished input reader")
	default:
	}
	close(readerDone)
	for range 2 {
		select {
		case r := <-replies:
			if r.Error != nil {
				t.Fatal(r.Error)
			}
		case <-time.After(time.Second):
			t.Fatal("prepare did not finish")
		}
	}
	r := h.placement(context.Background(), Request{Epoch: h.journal.Epoch, Op: "placement.finish", Placement: &op})
	if r.Error != nil {
		t.Fatal(r.Error)
	}
	// A later view must not inherit the old, closed writer handle.
	next := after
	next.Version++
	next.Location = old.Location
	reverse := Placement{OperationID: "restore", View: "new-view", Before: []Binding{after}, After: []Binding{next}}
	r = h.placement(context.Background(), Request{Epoch: h.journal.Epoch, Op: "placement.prepare", Placement: &reverse})
	if r.Error != nil {
		t.Fatal("closed writer handle blocked a later view", r.Error)
	}
}
