package terminal

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/buffer"
	"golang.org/x/sys/unix"
)

func managedFixture(t *testing.T) (string, Status, Info, Binding) {
	t.Helper()
	dir, status := testHost(t)
	l := testLaunch(dir, "managed-recovery", `stty -echo; printf 'READY\n'; while IFS= read -r line; do printf '%s\n' "$line" >> delivered; printf 'GOT:%s\n' "$line"; done`)
	info := *mustCall(t, dir, Request{Op: "ensure", Epoch: status.Epoch, Launch: &l}).Info
	b := Binding{TerminalID: info.TerminalID, Version: 1, Location: buffer.Location{WorkspaceID: "ws_test", TabID: "shell", PaneID: "shell"}}
	mustCall(t, dir, Request{Op: "placement", Epoch: status.Epoch, Placement: &Placement{OperationID: "initial", After: []Binding{b}}})
	return dir, status, info, b
}

func TestExplicitTakeoverPreservesProgramsAndReadOnlyViews(t *testing.T) {
	dir, status, info, b := managedFixture(t)
	ctx := context.Background()
	view, err := OpenView(ctx, dir, "ws_test")
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	target := Target{info.TerminalID, 1}
	writer, err := DialManagedAttachment(ctx, dir, target, false, view.Claim.Token, b.Version)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	initial := nextSnapshot(t, writer, func(s Snapshot) bool { return strings.Contains(screenText(s.Screen), "READY") })
	for i := 0; i < 3; i++ {
		reader, err := DialAttachment(ctx, dir, target, true)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		assertCode(t, reader.SendInput(ctx, nil, "forbidden", false), "read_only")
		_, err = reader.Resize(ctx, 120+i, 40)
		assertCode(t, err, "read_only")
	}
	if _, err = OpenView(ctx, dir, "ws_test"); err == nil {
		t.Fatal("implicit takeover")
	}
	if err = writer.SendInput(ctx, nil, "before\r", false); err != nil {
		t.Fatal(err)
	}
	newView, err := TakeoverView(ctx, dir, "ws_test")
	if err != nil {
		t.Fatal(err)
	}
	defer newView.Close()
	if newView.Claim.Token == view.Claim.Token {
		t.Fatal("reused revoked view token")
	}
	_, err = Call(ctx, dir, Request{Op: "view.check", Epoch: status.Epoch, Claim: &view.Claim})
	assertCode(t, err, "stale_view")
	if stale, err := DialManagedAttachment(ctx, dir, target, false, view.Claim.Token, b.Version); err == nil {
		stale.Close()
		t.Fatal("revoked view reclaimed input")
	}
	if err = writer.SendInput(ctx, nil, "late\r", false); err == nil {
		t.Fatal("old writer survived takeover")
	}
	current, err := DialManagedAttachment(ctx, dir, target, false, newView.Claim.Token, b.Version)
	if err != nil {
		t.Fatal(err)
	}
	defer current.Close()
	if err = current.SendInput(ctx, nil, "after\r", false); err != nil {
		t.Fatal(err)
	}
	now := nextSnapshot(t, current, func(s Snapshot) bool { return strings.Contains(screenText(s.Screen), "GOT:after") })
	if now.Info.PID != info.PID || now.Info.Generation != 1 || now.Screen.Geometry != initial.Screen.Geometry || now.Screen.Columns != initial.Screen.Columns || now.Screen.Height != initial.Screen.Height {
		t.Fatal("takeover/read-only viewers changed the program or PTY geometry")
	}
	await(t, func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "delivered"))
		return string(b) == "before\nafter\n"
	})
	d, err := Diagnose(ctx, dir)
	if err != nil || len(d.Views) != 1 || len(d.Writers) != 1 {
		t.Fatalf("diagnostics: %+v %v", d, err)
	}
	serialized, _ := json.Marshal(d)
	if strings.Contains(string(serialized), newView.Claim.Token) || strings.Contains(string(serialized), current.Attached.Lease) {
		t.Fatal("diagnostics disclosed authority tokens")
	}
}

func TestViewReleaseAndTakeoverWaitForInputReaderBarrier(t *testing.T) {
	for _, takeover := range []bool{false, true} {
		t.Run(map[bool]string{false: "disconnect", true: "takeover"}[takeover], func(t *testing.T) {
			h, err := loadHost(privateTestDir(t))
			if err != nil {
				t.Fatal(err)
			}
			defer h.close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			request := Request{Epoch: h.journal.Epoch, Claim: &ViewClaim{WorkspaceID: "owner"}}
			oldServer, oldPeer := net.Pipe()
			defer oldPeer.Close()
			oldDone := make(chan struct{})
			go func() { h.serveView(ctx, oldServer, request); oldServer.Close(); close(oldDone) }()
			var old Response
			if err = readFrame(oldPeer, &old, MaxMessage); err != nil {
				t.Fatal(err)
			}
			writerServer, writerPeer := net.Pipe()
			defer writerPeer.Close()
			readerDone := make(chan struct{})
			defer func() {
				select {
				case <-readerDone:
				default:
					close(readerDone)
				}
				oldPeer.Close()
				cancel()
				select {
				case <-oldDone:
				case <-time.After(2 * time.Second):
					t.Error("view cleanup did not finish")
				}
			}()
			h.mu.Lock()
			h.writers["terminal"] = "old-lease"
			h.writerHandles["terminal"] = &writerHandle{conn: writerServer, done: readerDone, view: old.View.Token}
			h.mu.Unlock()
			var newPeer net.Conn
			if takeover {
				newServer, peer := net.Pipe()
				newPeer = peer
				defer newPeer.Close()
				request.Force = true
				go func() { h.serveView(ctx, newServer, request); newServer.Close() }()
			} else {
				oldPeer.Close()
			}
			await(t, func() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.viewChanges["owner"] })
			h.mu.Lock()
			if len(h.viewClaims) != 0 || len(h.writers) != 0 {
				t.Error("old authority remained usable during input barrier")
			}
			h.mu.Unlock()
			blockedServer, blockedPeer := net.Pipe()
			go func() { h.serveView(ctx, blockedServer, request); blockedServer.Close() }()
			var blocked Response
			if err = readFrame(blockedPeer, &blocked, MaxMessage); err != nil {
				t.Fatal(err)
			}
			blockedPeer.Close()
			if blocked.Error == nil || blocked.Error.Code != "writer_busy" {
				t.Fatal("granted a writer before the old reader finished")
			}
			close(readerDone)
			if takeover {
				var next Response
				if err = readFrame(newPeer, &next, MaxMessage); err != nil || next.View == nil {
					t.Fatalf("takeover after barrier: %+v %v", next, err)
				}
			} else {
				await(t, func() bool { h.mu.Lock(); defer h.mu.Unlock(); return !h.viewChanges["owner"] })
			}
		})
	}
}

// The helper owns real view/attachment sockets; killing it models the outer
// terminal disappearing without running an orderly detach handler.
func TestRecoveryClientProcess(t *testing.T) {
	if os.Getenv("ST_RECOVERY_CLIENT") != "1" {
		return
	}
	dir := os.Getenv("ST_RECOVERY_HOST")
	v, err := OpenView(context.Background(), dir, "ws_test")
	if err != nil {
		t.Fatal(err)
	}
	a, err := DialManagedAttachment(context.Background(), dir, Target{"managed-recovery", 1}, false, v.Claim.Token, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	defer v.Close()
	_, _ = os.Stdout.WriteString("ATTACHED\n")
	select {}
}

func TestClientSIGKILLReleasesLeasesWithoutStoppingProgram(t *testing.T) {
	dir, status, info, _ := managedFixture(t)
	child := exec.Command(os.Args[0], "-test.run=^TestRecoveryClientProcess$")
	child.Env = append(os.Environ(), "ST_RECOVERY_CLIENT=1", "ST_RECOVERY_HOST="+dir)
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	child.Stderr = os.Stderr
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { child.Process.Kill(); child.Wait() }()
	ready := make(chan bool, 1)
	go func() { scanner := bufio.NewScanner(stdout); ready <- scanner.Scan() && scanner.Text() == "ATTACHED" }()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("client did not attach")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("client attach timed out")
	}
	if err = child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = child.Wait()
	var replacement *View
	await(t, func() bool { replacement, err = OpenView(context.Background(), dir, "ws_test"); return err == nil })
	defer replacement.Close()
	current := mustCall(t, dir, Request{Op: "inspect", Epoch: status.Epoch, Target: &Target{info.TerminalID, 1}}).Info
	if current.PID != info.PID || current.State != "running" {
		t.Fatal("client death affected owned program")
	}
}

func TestDrainStopsOnlyNewAdmissionAndPreservesReplay(t *testing.T) {
	dir, status := testHost(t)
	l := testLaunch(dir, "drain-existing", "exec sleep 30")
	info := mustCall(t, dir, Request{Op: "ensure", Epoch: status.Epoch, Launch: &l}).Info
	d := mustCall(t, dir, Request{Op: "drain", Epoch: status.Epoch}).Diagnostics
	if d == nil || !d.Draining {
		t.Fatal("host did not drain")
	}
	if retry := mustCall(t, dir, Request{Op: "ensure", Epoch: status.Epoch, Launch: &l}).Info; retry.PID != info.PID {
		t.Fatal("drain changed receipt reconciliation")
	}
	next := testLaunch(dir, "drain-new", "touch must-not-run")
	_, err := Call(context.Background(), dir, Request{Op: "ensure", Epoch: status.Epoch, Launch: &next})
	assertCode(t, err, "host_draining")
	writer := attachWriter(t, dir, Target{l.TerminalID, 1})
	if _, err = writer.Resize(context.Background(), 90, 25); err != nil {
		t.Fatal(err)
	}
	_, err = Call(context.Background(), dir, Request{Op: "shutdown", Epoch: status.Epoch})
	assertCode(t, err, "conflict")
	mustCall(t, dir, Request{Op: "stop", Epoch: status.Epoch, Target: &Target{l.TerminalID, 1}, Force: true})
	restart := l
	restart.Generation = 2
	restart.RequestID = "drained-restart"
	_, err = Call(context.Background(), dir, Request{Op: "restart", Epoch: status.Epoch, Launch: &restart})
	assertCode(t, err, "host_draining")
	mustCall(t, dir, Request{Op: "resume", Epoch: status.Epoch})
	if r := mustCall(t, dir, Request{Op: "restart", Epoch: status.Epoch, Launch: &restart}); r.Info.Generation != 2 {
		t.Fatal("explicit resume did not restore admission")
	}
}

func TestDiagnoseAndRepairPreserveReceiptBytesAndRefuseLiveHosts(t *testing.T) {
	dir, status := testHost(t)
	l := testLaunch(dir, "private-diagnostic", "exec sleep 30")
	l.Definition.Environment["PRIVATE_KEY"] = "secret-diagnostic-value"
	mustCall(t, dir, Request{Op: "ensure", Epoch: status.Epoch, Launch: &l})
	before, err := os.ReadFile(filepath.Join(dir, "receipts.json"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := Diagnose(context.Background(), dir)
	if err != nil || !d.Running || !d.Reachable || d.Journal != "valid" || d.Receipts != 1 {
		t.Fatalf("diagnostic: %+v %v", d, err)
	}
	b, _ := json.Marshal(d)
	if strings.Contains(string(b), "secret-diagnostic-value") || strings.Contains(string(b), "exec sleep") {
		t.Fatal("private launch leaked")
	}
	_, err = RepairEndpoint(context.Background(), dir)
	assertCode(t, err, "host_busy")
	after, _ := os.ReadFile(filepath.Join(dir, "receipts.json"))
	if !reflect.DeepEqual(before, after) {
		t.Fatal("inspection/repair rewrote live receipts")
	}
	for i, contents := range []string{`{"version":999}`, `{"private":"secret-diagnostic-value"`, ""} {
		t.Run(fmt.Sprintf("damaged-%d", i), func(t *testing.T) {
			root := privateTestDir(t)
			path := filepath.Join(root, "receipts.json")
			if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
			d, err := Diagnose(context.Background(), root)
			if err != nil || d.Journal != "invalid" || d.Running {
				t.Fatalf("corrupt diagnostic: %+v %v", d, err)
			}
			_, err = RepairEndpoint(context.Background(), root)
			assertCode(t, err, "invalid_state")
			if _, err = loadHost(root); err == nil {
				t.Fatal("loaded damaged state")
			}
			actual, _ := os.ReadFile(path)
			if string(actual) != contents {
				t.Fatal("changed damaged journal")
			}
			b, _ := json.Marshal(d)
			if strings.Contains(string(b), "secret-diagnostic-value") {
				t.Fatal("echoed corrupt journal")
			}
		})
	}
}

func TestRepairOnlyRemovesAbandonedSocketUnderLifecycleLocks(t *testing.T) {
	dir := privateTestDir(t)
	canonical, _ := privateDir(dir, false)
	if err := os.MkdirAll(filepath.Dir(socketPath(canonical)), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath(canonical), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	defer os.Remove(socketPath(canonical))
	_, err = RepairEndpoint(context.Background(), dir)
	assertCode(t, err, "host_busy")
	listener.Close()
	lock, err := openPrivate(filepath.Join(dir, "startup.lock"), unix.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	_, err = RepairEndpoint(context.Background(), dir)
	assertCode(t, err, "host_busy")
	lock.Close()
	d, err := RepairEndpoint(context.Background(), dir)
	if err != nil || !d.Repaired {
		t.Fatalf("repair: %+v %v", d, err)
	}
	if _, err = os.Lstat(socketPath(canonical)); !os.IsNotExist(err) {
		t.Fatal("abandoned socket was retained")
	}
	if err = os.WriteFile(socketPath(canonical), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = RepairEndpoint(context.Background(), dir)
	assertCode(t, err, "unsafe_state")
}
