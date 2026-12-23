package terminal

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/buffer"
)

func TestInitialAttachmentGeometryPreservesWriterAndProgram(t *testing.T) {
	dir, status, launch, original := attachFixture(t, "exec cat")
	target := Target{launch.TerminalID, launch.Generation}
	a, err := DialManagedAttachmentSized(context.Background(), dir, target, false, "", 0, MaxColumns, 30)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if a.Attached.Geometry == 0 {
		t.Fatal("new host did not acknowledge the initial geometry")
	}
	first := nextSnapshot(t, a, func(Snapshot) bool { return true })
	if first.Screen.Columns != MaxColumns || first.Screen.Height != 30 || first.Screen.Geometry != a.Attached.Geometry || len(first.Screen.Cells) != MaxColumns*30 {
		t.Fatal("first snapshot used obsolete or partial geometry", first.Screen.Columns, first.Screen.Height)
	}
	if other, err := DialManagedAttachmentSized(context.Background(), dir, target, false, "", 0, 40, 10); err == nil {
		other.Close()
		t.Fatal("initial geometry bypassed the existing writer")
	} else {
		assertCode(t, err, "writer_busy")
	}
	inspection := mustCall(t, dir, Request{Op: "screen", Epoch: status.Epoch, Target: &target, Rows: 1})
	current := mustCall(t, dir, Request{Op: "inspect", Epoch: status.Epoch, Target: &target}).Info
	if inspection.Screen.Columns != MaxColumns || inspection.Screen.Height != 30 || current.PID != original.PID {
		t.Fatal("refused attachment changed geometry or replaced program")
	}
	// A v1 viewer that lacks wide-screen negotiation still receives a valid
	// snapshot while the modern writer keeps the actual PTY wide.
	conn, hello, err := dialHost(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err = conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err = writeFrame(conn, Request{Version: ProtocolVersion, Namespace: hello.Namespace, Epoch: hello.Epoch, Op: "attach", Target: &target, ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"attached", "snapshot_begin", "snapshot_chunk"} {
		var response Response
		if err = readFrame(conn, &response, MaxMessage); err != nil || response.Event != event {
			t.Fatalf("legacy attach expected %q, got %q: %v", event, response.Event, err)
		}
		if event != "attached" && (response.Screen == nil || response.Screen.Columns != legacyMaxColumns) {
			t.Fatalf("legacy viewer got an incompatible frame at %s", event)
		}
	}
	inspection = mustCall(t, dir, Request{Op: "screen", Epoch: status.Epoch, Target: &target, Rows: 1})
	if inspection.Screen.Columns != MaxColumns {
		t.Fatal("legacy read-only attachment resized the wide terminal")
	}
}

func TestInitialAttachmentGeometryRejectsUnownedAndReadOnlyChanges(t *testing.T) {
	dir, status, launch, _ := attachFixture(t, "exec cat")
	target := Target{launch.TerminalID, launch.Generation}
	binding := Binding{TerminalID: target.TerminalID, Version: 1, Location: buffer.Location{WorkspaceID: "owner", TabID: "tab", PaneID: "pane"}}
	mustCall(t, dir, Request{Op: "placement", Epoch: status.Epoch, Placement: &Placement{OperationID: "initial", After: []Binding{binding}}})
	_, err := DialManagedAttachmentSized(context.Background(), dir, target, false, "", 0, 90, 30)
	assertCode(t, err, "managed_terminal")
	for _, size := range []*Size{{Columns: 90, Rows: 30}, {Columns: MaxColumns + 1, Rows: 30}} {
		conn, hello, err := dialHost(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		request := Request{Version: ProtocolVersion, Namespace: hello.Namespace, Epoch: hello.Epoch, Op: "attach", Target: &target, ReadOnly: true, InitialSize: size}
		if err := writeFrame(conn, request); err != nil {
			t.Fatal(err)
		}
		var result Response
		if err := readFrame(conn, &result, MaxMessage); err != nil {
			t.Fatal(err)
		}
		conn.Close()
		if result.Error == nil || result.Error.Code != "invalid_arguments" {
			t.Fatal("read-only initial geometry was not rejected", result.Error)
		}
	}
	inspection := mustCall(t, dir, Request{Op: "screen", Epoch: status.Epoch, Target: &target, Rows: 1})
	if inspection.Screen.Columns != launch.Definition.Columns || inspection.Screen.Height != launch.Definition.Rows {
		t.Fatal("unauthorized initial geometry changed the retained screen")
	}
}

func TestInitialGeometryRetainsExitedScreen(t *testing.T) {
	dir, status, launch, _ := attachFixture(t, "printf FINAL")
	target := Target{launch.TerminalID, launch.Generation}
	await(t, func() bool {
		return mustCall(t, dir, Request{Op: "inspect", Epoch: status.Epoch, Target: &target}).Info.State == "exited"
	})
	a, err := DialManagedAttachmentSized(context.Background(), dir, target, false, "", 0, 90, 30)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	f := nextSnapshot(t, a, func(Snapshot) bool { return true })
	if a.Attached.Geometry != 0 || f.Screen.Columns != launch.Definition.Columns || f.Screen.Height != launch.Definition.Rows || f.Info.State != "exited" {
		t.Fatal("initial geometry discarded or resized exited output")
	}
}

func TestInitialGeometryAdmissionFailureDoesNotResize(t *testing.T) {
	definition := testLaunch(t.TempDir(), "bounded", "exec cat").Definition
	p, err := startProcess(definition)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.stop(true); p.dispose() }()
	for i := 0; i < 32; i++ {
		_, _, _, unsubscribe, err := p.subscribe(Info{})
		if err != nil {
			t.Fatal(err)
		}
		defer unsubscribe()
	}
	_, _, _, _, err = p.subscribeSized(Info{}, &Size{Columns: 90, Rows: 30}, MaxColumns, false)
	assertCode(t, err, "resource_limit")
	frame, _, err := p.capture(Info{}, true, MaxColumns, false)
	if err != nil || frame.Columns != definition.Columns || frame.Height != definition.Rows || frame.Geometry != 1 {
		t.Fatal("refused subscription resized the existing terminal", frame.Columns, frame.Height, frame.Geometry, err)
	}
}

func TestInitialGeometryFallsBackWithoutNewFieldsForOlderHost(t *testing.T) {
	dir := privateTestDir(t)
	canonical, _ := privateDir(dir, false)
	endpoint, err := listen(canonical)
	if err != nil {
		t.Fatal(err)
	}
	defer endpoint.Close()
	requests := make(chan map[string]json.RawMessage, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := endpoint.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		var hello Request
		if readFrame(conn, &hello, MaxRequest) != nil || hello.Op != "hello" {
			return
		}
		status := Status{Version: ProtocolVersion, Namespace: namespace(canonical), Epoch: "older-host", Capabilities: []string{"screen-stream-v1", "single-writer-input-v1"}}
		if writeFrame(conn, Response{Status: &status}) != nil {
			return
		}
		var request map[string]json.RawMessage
		if readFrame(conn, &request, MaxRequest) != nil {
			return
		}
		requests <- request
		info := Info{TerminalID: "legacy", Generation: 1, HostEpoch: status.Epoch}
		if writeFrame(conn, Response{Event: "attached", Attached: &Attached{Info: info, Lease: "old-lease"}}) != nil {
			return
		}
		var resize Request
		if readFrame(conn, &resize, MaxRequest) != nil || resize.Op != "resize" || resize.Resize == nil || resize.Resize.Columns != legacyMaxColumns || resize.Resize.Rows != 30 {
			return
		}
		_ = writeFrame(conn, Response{Event: "ack", Ack: &Ack{Number: resize.Resize.Number, Geometry: 3}})
		var closed Request
		_ = readFrame(conn, &closed, MaxRequest)
	}()
	a, err := DialManagedAttachmentSized(context.Background(), dir, Target{"legacy", 1}, false, "", 0, MaxColumns, 30)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if a.Attached.Geometry != 0 {
		t.Fatal("older host falsely acknowledged initial geometry")
	}
	request := <-requests
	if _, exists := request["initial_size"]; exists {
		t.Fatal("sent an unnegotiated field to an older strict host")
	}
	if _, exists := request["screen_runs"]; exists {
		t.Fatal("sent an unnegotiated screen codec field to an older strict host")
	}
	if _, exists := request["wide_screen"]; exists {
		t.Fatal("sent an unnegotiated wide screen field to an older strict host")
	}
	if _, exists := request["hyperlinks"]; exists {
		t.Fatal("sent an unnegotiated hyperlink field to an older strict host")
	}
	geometry, err := a.Resize(context.Background(), MaxColumns, 30)
	if err != nil || geometry != 3 {
		t.Fatal("older host's normal resize fallback failed", geometry, err)
	}
	a.Close()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("older host fixture did not close")
	}
}
