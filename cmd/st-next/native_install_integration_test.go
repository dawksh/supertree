package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/dawksh/supertree/internal/terminal"
)

// Exercise the actual installed entrypoint and loaded executable. Downloads are
// local fixtures; no release is published and no user installation is touched.
func TestNativeInstalledClientPreservesPrograms(t *testing.T) {
	if os.Getenv("SUPERTREE_TEST_SANDBOX") == "" {
		t.Skip("requires the isolated test runner")
	}
	base := t.TempDir()
	t.Setenv("COPYFILE_DISABLE", "1")
	checkout, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	assets := filepath.Join(base, "assets")
	prefix := filepath.Join(base, "bin with #'quote")
	home := filepath.Join(base, "home")
	repo := filepath.Join(base, "repo")
	legacy := filepath.Join(base, "legacy")
	root := filepath.Join(legacy, "nested native")
	tools := filepath.Join(home, ".local", "bin")
	for _, path := range []string{assets, prefix, tools, repo} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", args[0], err, out)
		}
		return string(out)
	}
	asset := filepath.Join(assets, "st-next-"+runtime.GOOS+"-"+runtime.GOARCH)
	installVersion := "v0.0.0-packaging"
	if prebuilt := os.Getenv("ST_TEST_NATIVE_BINARY"); prebuilt != "" {
		version := strings.Fields(run(prebuilt, "--version"))
		if len(version) < 2 || !strings.HasPrefix(version[1], "v") {
			t.Fatal("installed lifecycle test needs a release-stamped prebuilt binary")
		}
		installVersion = version[1]
		run("cp", prebuilt, asset)
	} else {
		run("go", "build", "-o", asset, "-ldflags", "-X main.version="+installVersion, ".")
	}
	run("tar", "-czf", filepath.Join(assets, "st.tar.gz"), "-C", filepath.Join(checkout, "bin"), "st", "st-lib")
	run("cp", filepath.Join(checkout, "tmux", "supertree.conf"), filepath.Join(assets, "supertree.conf"))
	run("cp", filepath.Join(checkout, "install.sh"), filepath.Join(assets, "install.sh"))
	checksums := exec.Command("shasum", "-a", "256", "st.tar.gz", "supertree.conf", "install.sh", filepath.Base(asset))
	checksums.Dir = assets
	sums, err := checksums.Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "SHA256SUMS"), sums, 0600); err != nil {
		t.Fatal(err)
	}
	write := func(path, text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(tools, "curl"), `#!/bin/sh
output='' url=''
while [ "$#" -gt 0 ]; do
  case $1 in -o) output=$2; shift 2;; -w) shift 2;; -*) shift;; *) url=$1; shift;; esac
done
cp "$ST_INSTALL_TEST_ASSETS/${url##*/}" "$output"
`, 0700)
	for _, tool := range []string{"tmux", "fzf"} {
		write(filepath.Join(tools, tool), "#!/bin/sh\nprintf 'legacy tool invoked' >> \"$HOME/legacy-call\"\nexit 42\n", 0700)
	}
	for key, value := range map[string]string{
		"HOME": home, "ST_PREFIX": prefix, "ST_CONFDIR": filepath.Join(base, "config"),
		"ST_STATE": legacy, "ST_INSTALL_TEST_ASSETS": assets, "ST_INSTALL_MODE": "native",
		"ST_VERSION": installVersion, "ST_RELEASE_ROOT": "https://example.invalid/supertree",
		"ST_YES": "1", "ST_WINDOWS": "shell", "ST_HARNESS": "codex", "ST_NATIVE_STATE": root,
		"ST_NATIVE_CONFIG": filepath.Join(base, "native.toml"), "ST_WORKTREE_ROOT": filepath.Join(base, "trees"),
	} {
		t.Setenv(key, value)
	}
	write(os.Getenv("ST_NATIVE_CONFIG"), "version=1\ntabs=['shell']\n[programs.shell]\nrole='shell'\nfresh_argv=['/bin/sh','-i']\ncwd='.'\n", 0600)
	write(filepath.Join(home, ".tmux.conf"), "# untouched\n", 0600)
	run("git", "init", "-q", "-b", "main", repo)
	installer := filepath.Join(checkout, "install.sh")
	run("bash", installer)
	st := filepath.Join(prefix, "st")
	ctx := context.Background()
	hostDir := filepath.Join(root, "native-host")
	var status *terminal.Status
	t.Cleanup(func() {
		if status != nil {
			_, _ = terminal.Call(ctx, hostDir, terminal.Request{Op: "shutdown", Epoch: status.Epoch, Force: true})
			nativeAwait(t, func() bool { live, err := terminal.Running(hostDir); return err == nil && !live })
		}
		if _, err := os.Stat(st); err == nil {
			_, _ = exec.Command(st, "native", "daemon", "stop", "--native-state", root).CombinedOutput()
		}
	})
	sequence := 0
	attach := func(client string) {
		t.Helper()
		outer := startNativeClientPTY(t, client, []string{"native", "open", "--directory", repo, "--native-state", root}, 100, 30)
		nativeAwait(t, func() bool {
			d, err := terminal.Diagnose(ctx, hostDir)
			if err != nil || d.Host == nil || len(d.Writers) != 1 {
				return false
			}
			if status == nil {
				status = d.Host
			}
			return true
		})
		sequence++
		marker := fmt.Sprintf("INSTALLED_CLIENT_%d", sequence)
		if err := outer.write([]byte("printf '" + marker + "\\n'\r")); err != nil {
			t.Fatal(err)
		}
		nativeAwait(t, func() bool { return strings.Contains(outer.text(), marker) })
		if err := outer.write([]byte("\x1bq")); err != nil {
			t.Fatal(err)
		}
		nativeAwait(t, func() bool { code, done := outer.clientCode(); return done && code == 0 })
		nativeAwait(t, func() bool { d, err := terminal.Diagnose(ctx, hostDir); return err == nil && len(d.Writers) == 0 })
	}
	attach(st)
	if _, err := os.Stat(filepath.Join(home, "legacy-call")); !os.IsNotExist(err) {
		t.Fatal("native install/open invoked tmux or fzf")
	}
	if len(status.Terminals) != 1 || status.Terminals[0].PID < 1 {
		t.Fatal("configured shell was not launched")
	}
	before := *status
	refuse := func(args ...string) {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Stdin = strings.NewReader("y\n")
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("live native removal accepted: %s", out)
		}
		if _, err := os.Stat(st); err != nil {
			t.Fatal("refused removal changed the installed command")
		}
	}
	t.Setenv("ST_INSTALL_MODE", "legacy")
	t.Setenv("ST_WITH_NEXT", "0")
	refuse("bash", installer)
	refuse(st, "uninstall")
	// Opting back into legacy mode may inspect its dependencies before refusing.
	_ = os.Remove(filepath.Join(home, "legacy-call"))
	t.Setenv("ST_INSTALL_MODE", "native")
	t.Setenv("ST_WITH_NEXT", "1")
	// Same-version replacement/repair must retain a client and preserve the host.
	run("bash", installer)
	clients, err := filepath.Glob(filepath.Join(prefix, "st-native-clients", "*", "st"))
	if err != nil || len(clients) == 0 {
		t.Fatal("no retained client", err)
	}
	attach(st)
	attach(clients[0])
	hello, err := terminal.Call(ctx, hostDir, terminal.Request{Op: "hello"})
	if err != nil || hello.Status.Epoch != before.Epoch || hello.Status.PID != before.PID || len(hello.Status.Terminals) != 1 || hello.Status.Terminals[0].PID != before.Terminals[0].PID || hello.Status.Terminals[0].Generation != before.Terminals[0].Generation {
		t.Fatalf("install changed host/program identity: %v %+v", err, hello.Status)
	}
	if data, err := os.ReadFile(filepath.Join(home, ".tmux.conf")); err != nil || string(data) != "# untouched\n" {
		t.Fatal("native installer changed terminal dotfiles")
	}
	if _, err := os.Stat(filepath.Join(home, "legacy-call")); !os.IsNotExist(err) {
		t.Fatal("native install/open invoked tmux or fzf")
	}
	// Stopped-state uninstall removes the command but preserves replay guards,
	// custom nested roots, the registry and a usable matching inspection client.
	target := terminal.Target{TerminalID: before.Terminals[0].TerminalID, Generation: before.Terminals[0].Generation}
	if _, err := terminal.Call(ctx, hostDir, terminal.Request{Op: "stop", Epoch: before.Epoch, Target: &target}); err != nil {
		t.Fatal(err)
	}
	nativeAwait(t, func() bool {
		r, err := terminal.Call(ctx, hostDir, terminal.Request{Op: "hello"})
		return err == nil && len(r.Status.Terminals) == 1 && r.Status.Terminals[0].State == "exited"
	})
	if _, err := terminal.Call(ctx, hostDir, terminal.Request{Op: "shutdown", Epoch: before.Epoch}); err != nil {
		t.Fatal(err)
	}
	nativeAwait(t, func() bool { live, err := terminal.Running(hostDir); return err == nil && !live })
	status = nil
	run(st, "native", "daemon", "stop", "--native-state", root)
	uninstall := exec.Command(st, "uninstall")
	uninstall.Stdin = strings.NewReader("y\n")
	if out, err := uninstall.CombinedOutput(); err != nil {
		t.Fatalf("stopped uninstall: %v %s", err, out)
	}
	if _, err := os.Stat(st); !os.IsNotExist(err) {
		t.Fatal("uninstall left the main command")
	}
	for _, path := range []string{hostDir, nativeRootsFile(legacy), os.Getenv("ST_NATIVE_CONFIG"), clients[0]} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("uninstall deleted native recovery state/client:", path, err)
		}
	}
	run(clients[0], "native", "installation", "--check-removal")
}
