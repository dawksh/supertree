package terminal

import (
	"context"
	"net"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/buffer"
)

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
