package terminal

import (
	"os/exec"
	"strings"
	"testing"
)

func TestExitObserverPreservesIndependentChildWaitAndOwnedStatus(t *testing.T) {
	d := testLaunch(privateTestDir(t), "exit-observer", `printf OWNER_READY; read -r finish; exit 17`).Definition
	p, err := startProcess(d)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.stop(true); p.dispose() }()
	await(t, func() bool { return strings.Contains(processText(p), "OWNER_READY") })
	// Its SIGCHLD wakes the shared observer, but only exec.Cmd may reap this
	// unrelated child. It must not mark the still-running owned leader exited.
	err = exec.Command("/bin/sh", "-c", "exit 23").Run()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 23 {
		t.Fatal("observer interfered with independent child Wait", err)
	}
	if info := p.info(Info{}); info.ExitCode != nil {
		t.Fatal("unrelated child exit changed owned status")
	}
	if err = p.writeBytes([]byte("finish\n")); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool {
		select {
		case <-p.exited:
			return true
		default:
			return false
		}
	})
	if info := p.info(Info{}); info.ExitCode == nil || *info.ExitCode != 17 {
		t.Fatal("owned exit status was lost", info)
	}
}
