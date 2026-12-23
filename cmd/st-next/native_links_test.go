package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/dawksh/supertree/internal/terminal"
)

// Exercise the real PTY, renderer and editor without launching a browser or
// connecting to a model. All three programs print the same fixture.
func TestNativeWorkspaceLinksAndTitleRedraws(t *testing.T) {
	nvim, err := exec.LookPath("nvim")
	if err != nil {
		t.Skip("Neovim unavailable")
	}
	base := t.TempDir()
	repo, root := filepath.Join(base, "repo"), filepath.Join(base, "native")
	config := filepath.Join(base, "native.toml")
	t.Setenv("ST_NATIVE_STATE", root)
	t.Setenv("ST_NATIVE_CONFIG", config)
	t.Setenv("ST_WORKTREE_ROOT", filepath.Join(base, "trees"))
	t.Setenv("ST_AGENT_TOOLS", "0")
	for _, key := range []string{"SSH_TTY", "SSH_CONNECTION", "SSH_CLIENT", "NO_COLOR"} {
		t.Setenv(key, "")
	}
	if out, err := exec.Command("git", "init", "-q", "-b", "main", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if err := os.Mkdir(filepath.Join(repo, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(repo, "src/main.go"), "link fixture source\nsecond\nthird\nfourth line\n")
	program := filepath.Join(base, "program.sh")
	write(program, `printf 'https://example.test/plain?a=b&c=d\n'
printf '\033]8;id=fixture;https://example.test/path;value\033\\Read docs\033]8;;\033\\\n'
printf 'src/main.go:4:2  \033]8;;file://%s/src/main.go#L2\007See source\033]8;;\007\n' "$PWD"
printf 'draft\033]0;✳ secret session name\007X\b \b\033]2;✳ secret session name\033\\ done\n'
PS1="$1-ready> "
export PS1
exec /bin/sh -i
`)
	capture := filepath.Join(base, "browser")
	t.Setenv("BROWSER_CAPTURE", capture)
	for _, name := range []string{"open", "xdg-open"} {
		write(filepath.Join(base, name), "#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$BROWSER_CAPTURE\"\n")
	}
	t.Setenv("PATH", base+":"+os.Getenv("PATH"))
	conf := fmt.Sprintf(`version=1
tabs=["claude", "codex", "shell"]
[programs.editor]
role="editor"
fresh_argv=[%q, "--clean"]
cwd="."
`, nvim)
	programs := []string{"claude", "codex", "shell"}
	for _, name := range programs {
		role := "agent"
		if name == "shell" {
			role = "shell"
		}
		conf += fmt.Sprintf("[programs.%s]\nrole=%q\nfresh_argv=[\"/bin/sh\", %q, %q]\ncwd=\".\"\n", name, role, program, name)
	}
	write(config, conf)
	binary := nativeWorkspaceBinary(t, base)
	dir := filepath.Join(root, "native-host")
	t.Cleanup(func() {
		_, _ = exec.Command(binary, "native", "daemon", "stop").CombinedOutput()
		ctx := context.Background()
		if hello, err := terminal.Call(ctx, dir, terminal.Request{Op: "hello"}); err == nil {
			_, _ = terminal.Call(ctx, dir, terminal.Request{Op: "shutdown", Epoch: hello.Status.Epoch, Force: true})
			nativeAwait(t, func() bool { running, err := terminal.Running(dir); return err == nil && !running })
		}
	})
	outer := startNativeClientPTY(t, binary, []string{"native", "open", "--directory", repo}, 120, 34)
	send := func(keys string) {
		t.Helper()
		if err := outer.write([]byte(keys)); err != nil {
			t.Fatal(err)
		}
	}
	await := func(marker string) {
		t.Helper()
		nativeAwait(t, func() bool {
			if _, done := outer.clientCode(); done {
				t.Fatalf("client exited looking for %q\n%s", marker, outer.text())
			}
			return strings.Contains(outer.text(), marker)
		})
	}
	click := func(label, target string) {
		t.Helper()
		before, _, found := strings.Cut(outer.text(), label)
		if !found {
			t.Fatalf("missing %q\n%s", label, outer.text())
		}
		x, y := ansi.StringWidth(before[strings.LastIndexByte(before, '\n')+1:]), strings.Count(before, "\n")
		outer.mu.Lock()
		link := outer.vt.CellAt(x, y).Link.URL
		outer.mu.Unlock()
		if link != target {
			t.Fatalf("outer link on %q = %q, want %q\n%s", label, link, target, outer.text())
		}
		send(fmt.Sprintf("\x1b[<0;%d;%dM\x1b[<0;%d;%dm", x+1, y+1, x+1, y+1))
	}
	var expected string
	for i, name := range programs {
		if i != 0 {
			send(fmt.Sprintf("\x1b%d", i+1))
		}
		prompt := name + "-ready>"
		await(prompt)
		if text := outer.text(); strings.Contains(text, "secret session") || !strings.Contains(text, "draft done") {
			t.Fatalf("title update changed input in %s\n%s", name, text)
		}
		for _, link := range []struct{ label, target string }{
			{"https://example.test/plain", "https://example.test/plain?a=b&c=d"},
			{"Read docs", "https://example.test/path;value"},
		} {
			click(link.label, link.target)
			expected += link.target + "\n"
			nativeAwait(t, func() bool { out, _ := os.ReadFile(capture); return string(out) == expected })
		}
		send("marker=kept\r")
		if name == "codex" {
			send("\x1bc")
			await("Scroll / copy")
			await("See source")
		}
		for _, file := range []struct{ label, position string }{{"src/main.go:4:2", "4:2"}, {"See source", "2:1"}} {
			click(file.label, "")
			await("link fixture source")
			send(":echo 'CURSOR'.line('.').':'.col('.')\r")
			await("CURSOR" + file.position)
			send(":q!\r")
			await(prompt)
		}
		if name == "codex" {
			await("Scroll / copy")
			send("q")
			nativeAwait(t, func() bool { return !strings.Contains(outer.text(), "Scroll / copy") })
		}
		send("printf 'original_%s\\n' \"$marker\"\r")
		await("original_kept")
	}
	send("\x1bq")
	nativeAwait(t, func() bool { _, done := outer.clientCode(); return done })
}
