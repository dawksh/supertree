package terminal

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/charmbracelet/x/vt"
)

func TestFocusCleanupReleasesHostLockAndPreservesReplacementWriter(t *testing.T) {
	p := &process{vt: vt.NewEmulator(80, 24), focused: true}
	_, _ = p.vt.Write([]byte("\x1b[?1004h"))
	oldConn, nextConn := net.Pipe()
	defer oldConn.Close()
	defer nextConn.Close()
	h := &host{writers: map[string]string{"term": "old"}, writerHandles: map[string]*writerHandle{"term": {conn: oldConn}}}
	retired := make(chan struct{})
	go func() {
		h.releaseAttachment("term", p, "old", oldConn)
		close(retired)
	}()
	newDone := make(chan struct{})
	newStarted := false
	var newError error
	t.Cleanup(func() {
		_ = p.vt.InputPipe().(io.Closer).Close()
		select {
		case <-retired:
		case <-time.After(2 * time.Second):
			t.Error("focus cleanup did not finish")
		}
		if newStarted {
			select {
			case <-newDone:
			case <-time.After(2 * time.Second):
				t.Error("replacement input did not finish")
			}
		}
	})
	deadline := time.Now().Add(2 * time.Second)
	for p.writeBudget.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("old focus delivery did not start")
		}
		time.Sleep(time.Millisecond)
	}
	// With no emulator-input reader, blur is blocked. Other terminals must
	// still be able to acquire host authority instead of waiting for that IO.
	if !h.mu.TryLock() {
		t.Fatal("old focus delivery held the global host mutex")
	}
	h.writers["term"] = "replacement"
	h.writerHandles["term"] = &writerHandle{conn: nextConn}
	h.mu.Unlock()
	newStarted = true
	go func() {
		focused := true
		newError = p.input(&Input{Lease: "replacement", Number: 1, Focus: &focused})
		close(newDone)
	}()
	reports := make(chan string, 2)
	go func() {
		buf := make([]byte, 16)
		for {
			n, err := p.vt.Read(buf)
			if n > 0 {
				reports <- string(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	for _, want := range []string{"\x1b[O", "\x1b[I"} {
		select {
		case got := <-reports:
			if got != want {
				t.Fatal("replacement focus overtook old blur", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("ordered focus report did not arrive")
		}
	}
	select {
	case <-newDone:
		if newError != nil {
			t.Fatal(newError)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("replacement focus was not acknowledged")
	}
	<-retired
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.writers["term"] != "replacement" || h.writerHandles["term"].conn != nextConn {
		t.Fatal("old cleanup removed the replacement writer")
	}
}
