package terminal

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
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

func TestChildExitSharedSafetyFallback(t *testing.T) {
	if os.Getenv("ST_CHILD_EXIT_FALLBACK_HELPER") == "1" {
		// A separate process has no children or other tests producing SIGCHLD.
		// Prove the safety tick alone wakes every subscriber on one channel.
		started := time.Now()
		wake := childExitEvents()
		for range 61 {
			if childExitEvents() != wake {
				t.Fatal("quiet terminals did not share the same wake channel")
			}
		}
		select {
		case <-wake:
		case <-time.After(15 * time.Second):
			t.Fatal("shared safety fallback did not wake quiet watchers")
		}
		if time.Since(started) < 9*time.Second {
			t.Fatal("fallback fired before its ten-second safety interval")
		}
		select {
		case <-childExitEvents():
			t.Fatal("next watcher received a previously closed channel")
		default:
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestChildExitSharedSafetyFallback$")
	cmd.Env = append(os.Environ(), "ST_CHILD_EXIT_FALLBACK_HELPER=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("isolated safety fallback: %v\n%s", err, output)
	}
}
