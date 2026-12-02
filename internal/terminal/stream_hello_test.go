package terminal

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/buffer"
)

func TestKnownAttachmentClosedOlderDecoderAllowsOriginalAcquisitionRetry(t *testing.T) {
	dir := privateTestDir(t)
	canonical, _ := privateDir(dir, false)
	endpoint, err := listen(canonical)
	if err != nil {
		t.Fatal(err)
	}
	defer endpoint.Close()
	operations := make(chan []string, 1)
	go func() {
		ops := []string{}
		defer func() { operations <- ops }()
		conn, err := endpoint.Accept()
		if err != nil {
			return
		}
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		var request Request
		if readFrame(conn, &request, MaxRequest) != nil {
			conn.Close()
			return
		}
		ops = append(ops, request.Op)
		// An older strict decoder closes on the new size/encoding fields
		// before it can send an explicit handshake refusal.
		conn.Close()
		conn, err = endpoint.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		if readFrame(conn, &request, MaxRequest) != nil {
			return
		}
		ops = append(ops, request.Op)
		older := Status{Version: ProtocolVersion, Namespace: namespace(canonical), Epoch: "older-host", Capabilities: []string{"screen-stream-v1", "single-writer-input-v1"}}
		if writeFrame(conn, Response{Status: &older}) != nil {
			return
		}
		var fields map[string]json.RawMessage
		if readFrame(conn, &fields, MaxRequest) != nil {
			return
		}
		var operation string
		_ = json.Unmarshal(fields["op"], &operation)
		ops = append(ops, operation)
		if _, present := fields["initial_size"]; present {
			return
		}
		if _, present := fields["screen_runs"]; present {
			return
		}
		info := Info{TerminalID: "original", Generation: 1, HostEpoch: older.Epoch}
		if writeFrame(conn, Response{Event: "attached", Attached: &Attached{Info: info, Lease: "lease"}}) != nil {
			return
		}
		_ = readFrame(conn, &request, MaxRequest)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	known := Status{Version: ProtocolVersion, Namespace: namespace(canonical), Epoch: "newer-host", Capabilities: []string{"stream-hello-v1", "attach-size-v1", "screen-runs-v1", "screen-stream-v1", "single-writer-input-v1"}}
	a, err := DialManagedAttachmentKnown(ctx, dir, Target{"original", 1}, "", 0, Size{90, 30}, known)
	if err == nil {
		a.Close()
		t.Fatal("lost welcome was silently treated as a successful attachment")
	}
	// Before any input, the UI retries acquisition without its stale hint.
	a, err = DialManagedAttachmentSized(ctx, dir, Target{"original", 1}, false, "", 0, 90, 30)
	if err != nil {
		t.Fatal(err)
	}
	if a.Attached.Geometry != 0 || a.Attached.Info.HostEpoch != "older-host" {
		t.Fatal("original negotiation did not use the replacement host")
	}
	a.Close()
	select {
	case got := <-operations:
		if !reflect.DeepEqual(got, []string{"attach", "hello", "attach"}) {
			t.Fatal("acquisition retry sent input or skipped original negotiation", got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestKnownStreamEpochAndBindingFencesPrecedeGeometry(t *testing.T) {
	dir, status, launch, original := attachFixture(t, "exec cat")
	target := Target{launch.TerminalID, launch.Generation}
	ctx := context.Background()
	stale := status
	stale.Epoch = "stale-host"
	_, err := DialManagedAttachmentKnown(ctx, dir, target, "", 0, Size{90, 30}, stale)
	assertCode(t, err, "stale_epoch")
	wrong := status
	wrong.Namespace = "wrong-namespace"
	_, err = DialManagedAttachmentKnown(ctx, dir, target, "", 0, Size{90, 30}, wrong)
	assertCode(t, err, "protocol_mismatch")
	inspection := mustCall(t, dir, Request{Op: "screen", Epoch: status.Epoch, Target: &target, Rows: 1})
	if inspection.Screen.Columns != launch.Definition.Columns || inspection.Screen.Height != launch.Definition.Rows {
		t.Fatal("refused known-host stream changed geometry")
	}
	binding := Binding{TerminalID: target.TerminalID, Version: 1, Location: buffer.Location{WorkspaceID: "owner", TabID: "tab", PaneID: "pane"}}
	mustCall(t, dir, Request{Op: "placement", Epoch: status.Epoch, Placement: &Placement{OperationID: "initial", After: []Binding{binding}}})
	v, err := OpenViewKnown(ctx, dir, "owner", status)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	_, err = DialManagedAttachmentKnown(ctx, dir, target, v.Claim.Token, 2, Size{90, 30}, status)
	assertCode(t, err, "managed_terminal")
	a, err := DialManagedAttachmentKnown(ctx, dir, target, v.Claim.Token, 1, Size{90, 30}, status)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	f := nextSnapshot(t, a, func(Snapshot) bool { return true })
	if f.Screen.Columns != 90 || f.Screen.Height != 30 || f.Info.PID != original.PID || f.Screen.Binding != 1 {
		t.Fatal("known-host stream changed program identity or initial frame")
	}
}

func TestNonStreamOperationsStillRequireHello(t *testing.T) {
	dir, status := testHost(t)
	for _, operation := range []string{"ensure", "stop", "input", "placement", "shutdown"} {
		conn, _, err := connectHostSocket(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		request := Request{Version: ProtocolVersion, Namespace: status.Namespace, Epoch: status.Epoch, Op: operation, Force: true}
		if err = writeFrame(conn, request); err != nil {
			t.Fatal(err)
		}
		var response Response
		err = readFrame(conn, &response, MaxMessage)
		conn.Close()
		if err != nil || response.Error == nil || response.Error.Code != "protocol_mismatch" {
			t.Fatal("non-stream operation bypassed hello", operation, err, response.Error)
		}
	}
	if got := mustCall(t, dir, Request{Op: "hello"}).Status; got.Epoch != status.Epoch || len(got.Terminals) != 0 {
		t.Fatal("rejected operations changed host state")
	}
}

func TestKnownViewSkipsHelloAndRenegotiatesOnlyExplicitRefusal(t *testing.T) {
	for _, refuse := range []bool{false, true} {
		name := "direct"
		if refuse {
			name = "replaced-older-host"
		}
		t.Run(name, func(t *testing.T) {
			dir := privateTestDir(t)
			canonical, _ := privateDir(dir, false)
			endpoint, err := listen(canonical)
			if err != nil {
				t.Fatal(err)
			}
			defer endpoint.Close()
			status := Status{Version: ProtocolVersion, Namespace: namespace(canonical), Epoch: "known-host", Capabilities: []string{"stream-hello-v1", "native-view-v1"}}
			operations := make(chan []string, 1)
			go func() {
				ops := []string{}
				defer func() { operations <- ops }()
				for attempt := 0; attempt < 2; attempt++ {
					conn, err := endpoint.Accept()
					if err != nil {
						return
					}
					defer conn.Close()
					_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
					var request Request
					if readFrame(conn, &request, MaxRequest) != nil {
						return
					}
					ops = append(ops, request.Op)
					if refuse && attempt == 0 {
						_ = writeFrame(conn, responseError(failure("protocol_mismatch", "hello required")))
						conn.Close()
						continue
					}
					if refuse {
						older := status
						older.Capabilities = []string{"native-view-v1"}
						if writeFrame(conn, Response{Status: &older}) != nil || readFrame(conn, &request, MaxRequest) != nil {
							return
						}
						ops = append(ops, request.Op)
					}
					if request.Op != "view" || request.Claim == nil {
						return
					}
					if writeFrame(conn, Response{View: &ViewClaim{WorkspaceID: request.Claim.WorkspaceID, Token: "view-token"}}) != nil {
						return
					}
					_ = readFrame(conn, &request, MaxRequest)
					return
				}
			}()
			v, err := OpenViewKnown(context.Background(), dir, "owner", status)
			if err != nil {
				t.Fatal(err)
			}
			v.Close()
			want := []string{"view"}
			if refuse {
				want = []string{"view", "hello", "view"}
			}
			select {
			case got := <-operations:
				if !reflect.DeepEqual(got, want) {
					t.Fatal("unexpected stream negotiation", got, want)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("stream fixture did not finish")
			}
		})
	}
}

func TestKnownViewCancellationClosesPendingWelcome(t *testing.T) {
	dir := privateTestDir(t)
	canonical, _ := privateDir(dir, false)
	endpoint, err := listen(canonical)
	if err != nil {
		t.Fatal(err)
	}
	defer endpoint.Close()
	requested, disconnected := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(disconnected)
		conn, err := endpoint.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		var request Request
		if readFrame(conn, &request, MaxRequest) != nil {
			return
		}
		close(requested)
		_ = readFrame(conn, &request, MaxRequest)
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		v, err := OpenViewKnown(ctx, dir, "owner", Status{Version: ProtocolVersion, Namespace: namespace(canonical), Epoch: "known-host", Capabilities: []string{"stream-hello-v1", "native-view-v1"}})
		if v != nil {
			v.Close()
		}
		result <- err
	}()
	select {
	case <-requested:
	case <-time.After(time.Second):
		t.Fatal("stream request did not arrive")
	}
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("canceled stream acquired a view")
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation waited for the socket deadline")
	}
	select {
	case <-disconnected:
	case <-time.After(time.Second):
		t.Fatal("canceled stream left its socket open")
	}
}
