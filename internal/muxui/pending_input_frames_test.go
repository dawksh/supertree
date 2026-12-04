package muxui

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workspace"
)

func TestCurrentFrameArrivesWhileFocusAcknowledgmentIsPending(t *testing.T) {
	dir := filepath.Join(workspace.CanonicalPath(t.TempDir()), "host")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(dir))
	namespace := fmt.Sprintf("%x", hash[:16])
	socket := filepath.Join(os.Getenv("SUPERTREE_TEST_SANDBOX"), "native-sockets", namespace+".sock")
	if err := os.MkdirAll(filepath.Dir(socket), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	acknowledge := make(chan struct{})
	peerDone := make(chan struct{})
	go func() {
		defer close(peerDone)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
		read := func() (terminal.Request, error) {
			var header [4]byte
			var request terminal.Request
			if _, err := io.ReadFull(conn, header[:]); err != nil {
				return request, err
			}
			n := binary.BigEndian.Uint32(header[:])
			if n == 0 || n > terminal.MaxRequest {
				return request, fmt.Errorf("invalid fixture request length")
			}
			raw := make([]byte, n)
			if _, err := io.ReadFull(conn, raw); err != nil {
				return request, err
			}
			err := json.Unmarshal(raw, &request)
			return request, err
		}
		send := func(response terminal.Response) error {
			raw, err := json.Marshal(response)
			if err != nil {
				return err
			}
			var header [4]byte
			binary.BigEndian.PutUint32(header[:], uint32(len(raw)))
			if _, err = conn.Write(header[:]); err == nil {
				_, err = conn.Write(raw)
			}
			return err
		}
		request, err := read()
		if err != nil || request.Op != "hello" {
			return
		}
		status := terminal.Status{Version: terminal.ProtocolVersion, Namespace: namespace, Epoch: "fixture", Capabilities: []string{"screen-stream-v1", "single-writer-input-v1", "focus-events-v1"}}
		if send(terminal.Response{Status: &status}) != nil {
			return
		}
		request, err = read()
		if err != nil || request.Op != "attach" {
			return
		}
		info := terminal.Info{TerminalID: "term", Generation: 1, HostEpoch: status.Epoch, State: "running"}
		if send(terminal.Response{Event: "attached", Attached: &terminal.Attached{Info: info, Lease: "lease"}}) != nil {
			return
		}
		request, err = read()
		if err != nil || request.Input == nil || request.Input.Focus == nil {
			return
		}
		// Publish a complete current screen but withhold the input ACK. A
		// shared input/screen loop would wait for this ACK before showing it.
		frame := terminal.Screen{HostEpoch: info.HostEpoch, TerminalID: info.TerminalID, Generation: 1, Sequence: 1, Geometry: 1, Columns: 2, Height: 2, Rows: 2}
		if send(terminal.Response{Event: "snapshot_begin", Screen: &frame, Info: &info}) != nil {
			return
		}
		frame.Cells = []terminal.Cell{{Text: "A", Width: 1}, {Text: " ", Width: 1}, {Text: " ", Width: 1}, {Text: " ", Width: 1}}
		if send(terminal.Response{Event: "snapshot_chunk", Screen: &frame}) != nil {
			return
		}
		frame.Cells = nil
		if send(terminal.Response{Event: "snapshot_end", Screen: &frame}) != nil {
			return
		}
		select {
		case <-acknowledge:
		case <-ctx.Done():
			return
		}
		_ = send(terminal.Response{Event: "ack", Ack: &terminal.Ack{Number: request.Input.Number}})
		_, _ = read()
	}()
	paneCtx, paneCancel := context.WithCancel(ctx)
	p := &livePane{ctx: paneCtx, cancel: paneCancel, target: terminal.Target{TerminalID: "term", Generation: 1}, queue: make(chan paneInput, 2), done: make(chan struct{})}
	focused := true
	p.queue <- paneInput{focused: &focused}
	go p.run(dir, "", false, make(chan struct{}, 1), nil)
	defer func() { cancel(); paneCancel(); listener.Close(); <-p.done; <-peerDone }()
	deadline := time.Now().Add(time.Second)
	for {
		snapshot, _, err, ready := p.read()
		if err != nil {
			t.Fatal(err)
		}
		if ready && snapshot != nil && snapshot.Screen.Cells[0].Text == "A" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("screen delivery waited for a focus acknowledgment")
		}
		time.Sleep(time.Millisecond)
	}
	close(acknowledge)
}
