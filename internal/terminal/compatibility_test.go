package terminal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
)

// Older hosts use the same frozen hello schema. Unknown operations must be
// rejected on the client before sending them to a host's strict decoder.
func TestLoadedHostCapabilityNegotiationNeverDispatchesUnsupportedEffects(t *testing.T) {
	for _, operation := range []string{"history", "drain", "resume", "diagnostics", "retire", "activity", "placement", "ensure", "takeover", "writer"} {
		t.Run(operation, func(t *testing.T) {
			dir := privateTestDir(t)
			canonical, _ := privateDir(dir, false)
			endpoint, err := listen(canonical)
			if err != nil {
				t.Fatal(err)
			}
			defer endpoint.Close()
			received := make(chan string, 1)
			go func() {
				conn, err := endpoint.Accept()
				if err != nil {
					received <- "accept failed"
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
				var req Request
				if readFrame(conn, &req, MaxRequest) != nil || req.Op != "hello" {
					received <- "bad hello"
					return
				}
				s := Status{Version: ProtocolVersion, Namespace: namespace(canonical), Epoch: "older-host", Capabilities: []string{"native-view-v1", "screen-stream-v1"}}
				if writeFrame(conn, Response{Status: &s}) != nil {
					received <- "hello failed"
					return
				}
				if readFrame(conn, &req, MaxRequest) == nil {
					received <- req.Op
					return
				}
				received <- "closed"
			}()
			ctx := context.Background()
			switch operation {
			case "takeover":
				_, err = TakeoverView(ctx, dir, "owner")
			case "writer":
				_, err = DialAttachment(ctx, dir, Target{"term", 1}, false)
			default:
				_, err = Call(ctx, dir, Request{Op: operation, Epoch: "older-host"})
			}
			assertCode(t, err, "protocol_mismatch")
			if !strings.Contains(err.Error(), "preserve") {
				t.Fatal("mismatch did not explain preserving loaded host")
			}
			if got := <-received; got != "closed" {
				t.Fatalf("sent unsupported operation: %s", got)
			}
		})
	}
}

func TestStartHostPreservesIncompatibleLoadedNamespace(t *testing.T) {
	dir := privateTestDir(t)
	canonical, _ := privateDir(dir, false)
	endpoint, err := listen(canonical)
	if err != nil {
		t.Fatal(err)
	}
	defer endpoint.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := endpoint.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var req Request
		_ = readFrame(conn, &req, MaxRequest)
		s := Status{Version: ProtocolVersion + 1, Namespace: namespace(canonical), Epoch: "future-host"}
		_ = writeFrame(conn, Response{Status: &s})
	}()
	marker := filepath.Join(dir, "must-not-start")
	launcher := filepath.Join(dir, "replacement")
	if err = os.WriteFile(launcher, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	_, err = StartHost(context.Background(), dir, launcher)
	assertCode(t, err, "protocol_mismatch")
	<-done
	if _, err = os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("replaced an incompatible host")
	}
	if running, err := Running(dir); err != nil || !running {
		t.Fatal("dropped the existing host lock")
	}
}

func TestOlderLoadedHostNeverReceivesOptionalFocusOrWheelInput(t *testing.T) {
	dir := privateTestDir(t)
	canonical, _ := privateDir(dir, false)
	endpoint, err := listen(canonical)
	if err != nil {
		t.Fatal(err)
	}
	defer endpoint.Close()
	observed := make(chan string, 1)
	go func() {
		conn, err := endpoint.Accept()
		if err != nil {
			observed <- "accept failed"
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		var req Request
		if readFrame(conn, &req, MaxRequest) != nil || req.Op != "hello" {
			observed <- "bad hello"
			return
		}
		status := Status{Version: ProtocolVersion, Namespace: namespace(canonical), Epoch: "old-focus-host", Capabilities: []string{"screen-stream-v1", "single-writer-input-v1"}}
		if writeFrame(conn, Response{Status: &status}) != nil || readFrame(conn, &req, MaxRequest) != nil || req.Op != "attach" || req.StyledCells {
			observed <- "bad attach"
			return
		}
		info := Info{HostEpoch: status.Epoch, TerminalID: "term", Generation: 1, State: "running"}
		if writeFrame(conn, Response{Event: "attached", Attached: &Attached{Info: info, Lease: "old-lease"}}) != nil {
			observed <- "bad welcome"
			return
		}
		if readFrame(conn, &req, MaxRequest) == nil {
			observed <- req.Op
			return
		}
		observed <- "closed"
	}()
	a, err := DialAttachment(context.Background(), dir, Target{"term", 1}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.SendFocus(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if err = a.SendFocus(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if err = a.SendWheel(context.Background(), uv.MouseWheelEvent{Button: uv.MouseWheelUp}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	if got := <-observed; got != "closed" {
		t.Fatal("sent an unsupported input field to old host", got)
	}
}

func TestLostDeliveredInputAcknowledgementIsNeverReplayedOnReconnect(t *testing.T) {
	dir, status, l, info := attachFixture(t, `stty -echo; printf 'READY\n'; while IFS= read -r line; do printf '%s\n' "$line" >> delivered; done`)
	// Wait until the child's line discipline is ready before dropping a reply.
	reader, err := DialAttachment(context.Background(), dir, Target{l.TerminalID, 1}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	nextSnapshot(t, reader, func(s Snapshot) bool { return strings.Contains(screenText(s.Screen), "READY") })
	conn, hello, err := dialHost(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err = writeFrame(conn, Request{Version: ProtocolVersion, Namespace: hello.Namespace, Epoch: status.Epoch, Op: "attach", Target: &Target{l.TerminalID, 1}}); err != nil {
		t.Fatal(err)
	}
	var welcome Response
	if err = readFrame(conn, &welcome, MaxMessage); err != nil || welcome.Attached == nil {
		t.Fatal("attachment failed", err)
	}
	if err = writeFrame(conn, Request{Version: ProtocolVersion, Namespace: hello.Namespace, Epoch: status.Epoch, Op: "input", Input: &Input{Lease: welcome.Attached.Lease, Number: 1, Text: "once\r"}}); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { b, _ := os.ReadFile(filepath.Join(dir, "delivered")); return string(b) == "once\n" })
	// Close without consuming either the initial screen or the input ack.
	conn.Close()
	current := attachWriter(t, dir, Target{l.TerminalID, 1})
	if err = current.SendInput(context.Background(), nil, "next\r", false); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { b, _ := os.ReadFile(filepath.Join(dir, "delivered")); return string(b) == "once\nnext\n" })
	if now := mustCall(t, dir, Request{Op: "inspect", Epoch: status.Epoch, Target: &Target{l.TerminalID, 1}}).Info; now.PID != info.PID {
		t.Fatal("reconnect relaunched program")
	}
}
