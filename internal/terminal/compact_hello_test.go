package terminal

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func TestCompactHelloOmitsInventoryWithoutChangingFullHello(t *testing.T) {
	dir, status := testHost(t)
	launch := testLaunch(dir, "compact", "exec cat")
	mustCall(t, dir, Request{Op: "ensure", Epoch: status.Epoch, Launch: &launch})
	conn, metadata, err := dialHostMetadata(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if len(metadata.Terminals) != 0 || metadata.Epoch != status.Epoch || RequireCapabilities(*metadata, "compact-hello-v1", "screen-stream-v1") != nil {
		t.Fatal("compact handshake changed identity/features or included terminal inventory")
	}
	full := mustCall(t, dir, Request{Op: "hello"}).Status
	if full == nil || len(full.Terminals) != 1 || full.Terminals[0].TerminalID != launch.TerminalID {
		t.Fatal("ordinary hello no longer exposes inventory")
	}
}

func TestCompactHelloNegotiatesAndRenegotiatesBeforeEffects(t *testing.T) {
	dir := privateTestDir(t)
	canonical, _ := privateDir(dir, false)
	endpoint, err := listen(canonical)
	if err != nil {
		t.Fatal(err)
	}
	defer endpoint.Close()
	requests := make(chan string, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 4; i++ {
			conn, err := endpoint.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
			var req Request
			if readFrame(conn, &req, MaxRequest) != nil {
				conn.Close()
				return
			}
			requests <- req.Op
			if i == 1 {
				// A safely replaced older host rejects the previously negotiated
				// compact handshake before any effect, using its original schema.
				_ = writeFrame(conn, responseError(failure("protocol_mismatch", "older host requires hello")))
			} else {
				status := Status{Version: ProtocolVersion, Namespace: namespace(canonical), Epoch: "older-host", Capabilities: []string{"screen-stream-v1"}, Terminals: []Info{}}
				if i == 0 {
					status.Epoch = "newer-host"
					status.Capabilities = append(status.Capabilities, "compact-hello-v1")
				}
				_ = writeFrame(conn, Response{Status: &status})
			}
			conn.Close()
		}
	}()
	for i := 0; i < 3; i++ {
		conn, _, err := dialHostMetadata(context.Background(), dir)
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
	}
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("handshake negotiation did not complete")
	}
	close(requests)
	got := []string{}
	for op := range requests {
		got = append(got, op)
	}
	if !reflect.DeepEqual(got, []string{"hello", "hello.compact", "hello", "hello"}) {
		t.Fatal("unnegotiated operation sent or stale capability retained", got)
	}
}
