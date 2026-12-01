package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workspace"
)

func TestNativeLoadedHostSurvivesExecutableReplacement(t *testing.T) {
	base := t.TempDir()
	binary := nativeWorkspaceBinary(t, base)
	// An external test binary may be shared across fixtures. Replace only our
	// private installed copy, never the caller's supplied binary.
	data, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	binary = filepath.Join(base, "installed-client")
	if err = os.WriteFile(binary, data, 0700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "host")
	ctx := context.Background()
	status, err := terminal.StartHost(ctx, dir, binary)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = terminal.Call(ctx, dir, terminal.Request{Op: "shutdown", Epoch: status.Epoch, Force: true})
	})
	l := terminal.Launch{RequestID: "before-upgrade", TerminalID: "upgrade-shell", Generation: 1, Definition: terminal.Definition{WorkspaceID: "owner", Executable: "/bin/sh", Args: []string{"-c", `stty -echo; printf 'READY\n'; while IFS= read -r line; do printf '%s\n' "$line" >> delivered; done`}, Directory: base, Environment: map[string]string{"PATH": "/bin:/usr/bin"}, Columns: 80, Rows: 24}}
	r, err := terminal.Call(ctx, dir, terminal.Request{Op: "ensure", Epoch: status.Epoch, Launch: &l})
	if err != nil {
		t.Fatal(err)
	}
	pid := r.Info.PID
	a, err := terminal.DialAttachment(ctx, dir, terminal.Target{TerminalID: l.TerminalID, Generation: 1}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	nativeAwait(t, func() bool {
		r, err := terminal.Call(ctx, dir, terminal.Request{Op: "screen", Epoch: status.Epoch, Target: &terminal.Target{TerminalID: l.TerminalID, Generation: 1}, Rows: 16})
		if err != nil {
			return false
		}
		var b strings.Builder
		for _, c := range r.Screen.Cells {
			b.WriteString(c.Text)
		}
		return strings.Contains(b.String(), "READY")
	})
	if err = a.SendInput(ctx, nil, "before\r", false); err != nil {
		t.Fatal(err)
	}
	// Install by atomic rename, leaving the loaded executable's inode alive.
	bytes, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	oldStat, err := os.Stat(binary)
	if err != nil {
		t.Fatal(err)
	}
	replacement := binary + ".replacement"
	if err = os.WriteFile(replacement, bytes, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(replacement, binary); err != nil {
		t.Fatal(err)
	}
	newStat, err := os.Stat(binary)
	if err != nil || os.SameFile(oldStat, newStat) {
		t.Fatal("fixture did not replace executable inode")
	}
	if now, err := terminal.StartHost(ctx, dir, binary); err != nil || now.PID != status.PID || now.Epoch != status.Epoch {
		t.Fatalf("replacement restarted host: %+v %v", now, err)
	}
	for _, action := range []string{"diagnose", "drain", "resume"} {
		out, err := exec.Command(binary, "terminal", "host", action, "--state", dir).CombinedOutput()
		if err != nil {
			t.Fatalf("replacement client %s: %v %s", action, err, out)
		}
		var d terminal.Diagnostics
		if err = json.Unmarshal(out, &d); err != nil || d.Host == nil || d.Host.PID != status.PID {
			t.Fatalf("invalid host diagnostic: %v %s", err, out)
		}
	}
	if err = a.SendInput(ctx, nil, "after\r", false); err != nil {
		t.Fatal(err)
	}
	nativeAwait(t, func() bool {
		b, _ := os.ReadFile(filepath.Join(base, "delivered"))
		return string(b) == "before\nafter\n"
	})
	a.Close()
	var reconnect *terminal.Attachment
	nativeAwait(t, func() bool {
		reconnect, err = terminal.DialAttachment(ctx, dir, terminal.Target{TerminalID: l.TerminalID, Generation: 1}, false)
		return err == nil
	})
	defer reconnect.Close()
	if reconnect.Attached.Info.PID != pid || reconnect.Attached.Info.HostEpoch != status.Epoch {
		t.Fatal("reconnect replaced program")
	}
}

func TestNativeControlSIGKILLPreservesActiveStreamAndLaunchReceipt(t *testing.T) {
	base := workspace.CanonicalPath(t.TempDir())
	binary := nativeWorkspaceBinary(t, base)
	repo := filepath.Join(base, "repo")
	if out, err := exec.Command("git", "init", "-q", "-b", "main", repo).CombinedOutput(); err != nil {
		t.Fatalf("git: %v %s", err, out)
	}
	root := filepath.Join(base, "native")
	if err := rpc.CheckAssembly(root, true, true); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "native-host")
	ctx := context.Background()
	status, err := terminal.StartHost(ctx, dir, binary)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = terminal.Call(ctx, dir, terminal.Request{Op: "shutdown", Epoch: status.Epoch, Force: true})
	}()
	socket := rpc.SocketPath(root)
	start := func() *exec.Cmd {
		t.Helper()
		child := exec.Command(binary, "native", "daemon", "serve", "--native-state", root, "--directory", repo, "--worktree-root", filepath.Join(base, "trees"))
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { child.Process.Kill(); child.Wait() })
		nativeAwait(t, func() bool {
			_, err := rpc.Call(ctx, socket, "daemon.status", json.RawMessage(`{}`), rpc.Meta{})
			return err == nil
		})
		return child
	}
	control := start()
	raw, err := rpc.Call(ctx, socket, "workspace.inspect", json.RawMessage(`{}`), rpc.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	var snapshot workspace.Snapshot
	if err = json.Unmarshal(raw, &snapshot); err != nil || len(snapshot.Workspaces) != 1 {
		t.Fatal("workspace unavailable", err)
	}
	args := core.TerminalLaunchArgs{RequestID: "interrupted-control", Definition: terminal.Definition{WorkspaceID: snapshot.Workspaces[0].ID, Executable: "/bin/sh", Args: []string{"-c", `printf x >> launches; stty -echo; printf 'READY\n'; while IFS= read -r line; do printf '%s\n' "$line" >> delivered; done`}, Directory: repo, Environment: map[string]string{"PATH": "/bin:/usr/bin"}, Columns: 80, Rows: 24}}
	params, _ := json.Marshal(args)
	raw, err = rpc.Call(ctx, socket, "terminal.launch", params, rpc.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	var info terminal.Info
	if err = json.Unmarshal(raw, &info); err != nil {
		t.Fatal(err)
	}
	a, err := terminal.DialAttachment(ctx, dir, terminal.Target{TerminalID: info.TerminalID, Generation: 1}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ready := false
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for !ready {
		select {
		case s := <-a.Snapshots():
			var b strings.Builder
			for _, c := range s.Screen.Cells {
				b.WriteString(c.Text)
			}
			ready = strings.Contains(b.String(), "READY")
		case <-deadline.C:
			t.Fatal("no ready screen")
		}
	}
	if err = control.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = control.Wait()
	if err = a.SendInput(ctx, nil, "while-offline\r", false); err != nil {
		t.Fatal(err)
	}
	start()
	raw, err = rpc.Call(ctx, socket, "terminal.launch", params, rpc.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	var again terminal.Info
	if err = json.Unmarshal(raw, &again); err != nil || again.PID != info.PID || again.HostEpoch != info.HostEpoch || again.Generation != info.Generation {
		t.Fatal("control crash duplicated terminal", err)
	}
	if err = a.SendInput(ctx, nil, "after-restart\r", false); err != nil {
		t.Fatal(err)
	}
	nativeAwait(t, func() bool {
		b, _ := os.ReadFile(filepath.Join(repo, "delivered"))
		return string(b) == "while-offline\nafter-restart\n"
	})
	if b, _ := os.ReadFile(filepath.Join(repo, "launches")); string(b) != "x" {
		t.Fatal("launch count changed", string(b))
	}
}

func TestNativeHostSIGKILLReportsLostWithoutRelaunchingReceipts(t *testing.T) {
	base := t.TempDir()
	binary := nativeWorkspaceBinary(t, base)
	dir := filepath.Join(base, "host")
	child := exec.Command(binary, "terminal", "host", "serve", "--state", dir)
	child.Stderr = os.Stderr
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { child.Process.Kill(); child.Wait() }()
	ctx := context.Background()
	var old terminal.Status
	nativeAwait(t, func() bool {
		r, err := terminal.Call(ctx, dir, terminal.Request{Op: "hello"})
		if err != nil {
			return false
		}
		old = *r.Status
		return true
	})
	if old.PID != child.Process.Pid {
		t.Fatal("fixture did not own the host process")
	}
	l := terminal.Launch{RequestID: "crash-launch", TerminalID: "crash-terminal", Generation: 1, Definition: terminal.Definition{WorkspaceID: "owner", Executable: "/bin/sh", Args: []string{"-c", `printf x >> launches; exec sleep 30`}, Directory: base, Environment: map[string]string{"PATH": "/bin:/usr/bin"}, Columns: 80, Rows: 24}}
	r, err := terminal.Call(ctx, dir, terminal.Request{Op: "ensure", Epoch: old.Epoch, Launch: &l})
	if err != nil {
		t.Fatal(err)
	}
	a, err := terminal.DialAttachment(ctx, dir, terminal.Target{TerminalID: l.TerminalID, Generation: 1}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	nativeAwait(t, func() bool { b, _ := os.ReadFile(filepath.Join(base, "launches")); return string(b) == "x" })
	if err = child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = child.Wait()
	select {
	case <-a.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("dead host kept the attachment open")
	}
	current, err := terminal.StartHost(ctx, dir, binary)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = terminal.Call(ctx, dir, terminal.Request{Op: "shutdown", Epoch: current.Epoch, Force: true})
	}()
	if current.Epoch == old.Epoch || len(current.Terminals) != 1 || current.Terminals[0].State != "lost" || current.Terminals[0].PID != 0 {
		t.Fatal("host crash adopted an old PTY or PID")
	}
	for i := 0; i < 2; i++ {
		r, err = terminal.Call(ctx, dir, terminal.Request{Op: "ensure", Epoch: current.Epoch, Launch: &l})
		if err != nil || r.Info.State != "lost" || r.Info.PID != 0 {
			t.Fatal("receipt replay launched a program", err)
		}
	}
	_, err = terminal.Call(ctx, dir, terminal.Request{Op: "stop", Epoch: old.Epoch, Target: &terminal.Target{TerminalID: l.TerminalID, Generation: 1}, Force: true})
	if err == nil {
		t.Fatal("dead host epoch authorized a stop")
	}
	if b, _ := os.ReadFile(filepath.Join(base, "launches")); string(b) != "x" {
		t.Fatal("recovery replayed a launch")
	}
}
