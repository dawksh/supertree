package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workspace"
)

func TestNativeImportAndResume(t *testing.T) {
	base := workspace.CanonicalPath(t.TempDir())
	binary := nativeWorkspaceBinary(t, base)
	entry, err := filepath.Abs("../../bin/st")
	if err != nil {
		t.Fatal(err)
	}
	state, root := filepath.Join(base, "legacy"), filepath.Join(base, "native")
	trees := filepath.Join(base, "work trees")
	repo, other := filepath.Join(base, "alpha project"), filepath.Join(base, "beta")
	feature := filepath.Join(trees, "feature")
	for _, path := range []string{state, trees} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range map[string]string{
		"ST_STATE": state, "ST_NATIVE_STATE": root, "ST_WORKTREE_ROOT": trees,
		"ST_NATIVE_CONFIG": filepath.Join(base, "config.toml"), "ST_ENTRYPOINT": entry,
		"ST_CONFIG": filepath.Join(base, "config"),
	} {
		t.Setenv(k, v)
	}
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(os.Getenv("ST_CONFIG"), "tmux() { touch \"$ST_STATE/tmux-called\"; return 1; }\n")
	write(os.Getenv("ST_NATIVE_CONFIG"), `version=1
tabs=["worker","shell","editor"]
[programs.worker]
role="agent"
fresh_argv=["/bin/sh","-c","touch fresh; exec sleep 60"]
resume_argv=["/bin/sh","-c","echo resumed >> launches; echo RESUMED-${PWD##*/}; if [ ${PWD##*/} = feature ] && [ ! -e finish ]; then while [ ! -e finish ]; do sleep 0.05; done; exit 0; fi; exec sleep 60"]
cwd="."
[programs.shell]
role="shell"
fresh_argv=["/bin/sh","-c","if [ ! -f shell ]; then touch shell; exit 0; fi; echo RESTORED-SHELL; exec sleep 60"]
cwd="."
[programs.editor]
role="editor"
fresh_argv=["/bin/sh","-c","if [ ! -f editor ]; then touch editor; exit 0; fi; echo RESTORED-EDITOR; exec sleep 60"]
cwd="."
`)
	run := func(command string, args ...string) string {
		t.Helper()
		cmd := exec.Command(command, args...)
		cmd.Dir = base
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v %s", command, args, err, output)
		}
		return string(output)
	}
	for _, dir := range []string{repo, other} {
		run("git", "init", "-q", "-b", "main", dir)
		run("git", "-C", dir, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "init")
	}
	run("git", "-C", repo, "worktree", "add", "-qb", "topic/v1.2", feature)
	write(filepath.Join(state, "repos"), repo+"\n"+other+"\n")
	recent := "missing/tree\nalpha-project/topic/v1_2\nbeta/main\nalpha-project/main\nbeta/main\n"
	write(filepath.Join(state, "recent"), recent)
	host := filepath.Join(root, "native-host")
	t.Cleanup(func() {
		_ = exec.Command(binary, "native", "daemon", "stop").Run()
		ctx := context.Background()
		if h, err := terminal.Call(ctx, host, terminal.Request{Op: "hello"}); err == nil {
			_, _ = terminal.Call(ctx, host, terminal.Request{Op: "shutdown", Epoch: h.Status.Epoch, Force: true})
			nativeAwait(t, func() bool { running, err := terminal.Running(host); return err == nil && !running })
		}
	})
	for range 2 {
		if got := run(binary, "native", "import"); !strings.Contains(got, "Matched 3 recent") {
			t.Fatal(got)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(state, "recent")); string(data) != recent {
		t.Fatal("legacy history changed")
	}
	for _, path := range []string{host, filepath.Join(state, "tmux-called")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("import touched terminal runtime", path)
		}
	}
	t.Chdir(base)
	// Exercise the automatic migration too. No explicit import, last or
	// resume arguments are needed in a namespace without native visits.
	if err := os.Remove(filepath.Join(root, "recent-buffers")); err != nil {
		t.Fatal(err)
	}
	outer := startNativeClientPTY(t, binary, []string{"native"}, 110, 28)
	wait := func(path string) {
		t.Helper()
		nativeAwait(t, func() bool {
			if code, done := outer.clientCode(); done {
				t.Fatalf("client exited %d: %s", code, outer.text())
			}
			_, err := os.Stat(path)
			return err == nil
		})
	}
	wait(filepath.Join(feature, "launches"))
	wait(filepath.Join(feature, "shell"))
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "RESUMED-feature") })
	_ = outer.write([]byte("\x1bw"))
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "Enter resumes the agent") })
	_ = outer.write([]byte("\r"))
	wait(filepath.Join(other, "launches"))
	wait(filepath.Join(other, "shell"))
	// The worker starts before the UI switches worktrees. Wait for its own
	// frame so the split shortcut cannot target the previous checkout.
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "RESUMED-beta") })
	write(filepath.Join(feature, "finish"), "")
	_ = outer.write([]byte("\x1bvworker"))
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "Ctrl-R resume agent") })
	_ = outer.write([]byte{18})
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "Resume in a new pane?") })
	_ = outer.write([]byte("\x1b[B\r"))
	nativeAwait(t, func() bool {
		data, _ := os.ReadFile(filepath.Join(other, "launches"))
		return string(data) == "resumed\nresumed\n" && strings.Count(outer.text(), "RESUMED-beta") == 2
	})
	_ = outer.write([]byte("\x1bq"))
	nativeAwait(t, func() bool { _, done := outer.clientCode(); return done })
	outer.close()
	// The new native visit wins over legacy history. Its live agent split
	// stays intact and both stopped tabs return without a restart command.
	outer = startNativeClientPTY(t, binary, []string{"native"}, 110, 28)
	nativeAwait(t, func() bool { return strings.Count(outer.text(), "RESUMED-beta") == 2 })
	checkTabs := func() {
		t.Helper()
		_ = outer.write([]byte("\x1b2"))
		nativeAwait(t, func() bool { return strings.Contains(outer.text(), "RESTORED-SHELL") })
		_ = outer.write([]byte("\x1b3"))
		nativeAwait(t, func() bool { return strings.Contains(outer.text(), "RESTORED-EDITOR") })
	}
	checkTabs()
	_ = outer.write([]byte("\x1bw"))
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "Switch worktree") })
	_ = outer.write([]byte("\r"))
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "RESUMED-feature") })
	checkTabs()
	_ = outer.write([]byte("\x1bq"))
	nativeAwait(t, func() bool { _, done := outer.clientCode(); return done })
	outer.close()
	outer = startNativeClientPTY(t, binary, []string{"native"}, 110, 28)
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "RESTORED-EDITOR") })
	_ = outer.write([]byte("\x1bq"))
	nativeAwait(t, func() bool { _, done := outer.clientCode(); return done })
	outer.close()
	for _, dir := range []string{feature, other} {
		if got, err := os.ReadFile(filepath.Join(dir, "launches")); err != nil || string(got) != "resumed\nresumed\n" {
			t.Fatalf("unexpected agent launches: %s %q %v", dir, got, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "fresh")); !os.IsNotExist(err) {
			t.Fatal("fresh agent launched instead of resume")
		}
	}
	// Explicit open still targets the current checkout. An unavailable
	// resume executable must not block its other configured tabs.
	t.Chdir(repo)
	write(os.Getenv("ST_NATIVE_CONFIG"), `version=1
tabs=["worker","shell"]
[programs.worker]
role="agent"
fresh_argv=["/bin/sh","-c","touch fresh"]
resume_argv=["/missing/supertree-test-agent"]
cwd="."
[programs.shell]
role="shell"
fresh_argv=["/bin/sh","-c","echo CURRENT-${PWD##*/}; exec sleep 60"]
cwd="."
`)
	outer = startNativeClientPTY(t, binary, []string{"native", "open"}, 110, 28)
	nativeAwait(t, func() bool { return strings.Contains(outer.text(), "CURRENT-alpha project") })
	_ = outer.write([]byte("\x1bq"))
	nativeAwait(t, func() bool { _, done := outer.clientCode(); return done })
	if _, err := os.Stat(filepath.Join(repo, "fresh")); !os.IsNotExist(err) {
		t.Fatal("unavailable agent resume silently launched a fresh conversation")
	}
}

func TestNativeResumeRejectsIncompatibleOptions(t *testing.T) {
	for _, args := range [][]string{
		{"open", "--resume", "--read-only"},
		{"open", "--last", "--workspace", "ws_explicit"},
		{"new", "branch", "--resume"},
		{"config", "--last"},
	} {
		if err := nativeWorkspaceCommand(context.Background(), args, os.Stdout); err == nil || !strings.Contains(err.Error(), "requires") {
			t.Fatalf("expected usage error for %v, got %v", args, err)
		}
	}
}
