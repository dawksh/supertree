package muxui

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workspace"
)

func TestCreateWorktreeReportsEachOutcome(t *testing.T) {
	base := t.TempDir()
	entry := filepath.Join(base, "st")
	kept := filepath.Join(base, "kept tree")
	script := `#!/bin/sh
[ "$1" = _create ] && [ "$2" = feat ] && [ "$3" = --from ] && [ "$4" = main ] || { echo "bad args: $*" >&2; exit 2; }
case $MODE in
  ok) printf '%s\n' "$KEPT";;
  setup) printf '%s\n' "$KEPT"; echo 'hook failed' >&2; exit 7;;
  none) echo 'untrusted' >&2; exit 1;;
esac
`
	if err := os.WriteFile(entry, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KEPT", kept)
	t.Setenv("ST_ENTRYPOINT", "")
	if _, err := CreateWorktree(context.Background(), base, "feat", "main", "", &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "run through st") {
		t.Fatalf("missing entrypoint: %v", err)
	}
	t.Setenv("ST_ENTRYPOINT", entry)
	for mode, want := range map[string]string{"ok": "", "setup": "hook failed", "none": "untrusted"} {
		t.Setenv("MODE", mode)
		var stderr bytes.Buffer
		path, err := CreateWorktree(context.Background(), base, "feat", "main", "", &stderr)
		switch mode {
		case "ok":
			if err != nil || path != kept {
				t.Fatalf("ok: path %q err %v", path, err)
			}
		case "setup":
			if !errors.Is(err, ErrSetupFailed) || path != kept {
				t.Fatalf("setup: path %q err %v", path, err)
			}
		case "none":
			if err == nil || path != "" || !strings.Contains(err.Error(), "no worktree was created") {
				t.Fatalf("none: path %q err %v", path, err)
			}
		}
		if !strings.Contains(stderr.String(), want) || lastLine(&stderr) != strings.TrimSpace(want) && want != "" {
			t.Fatalf("%s: stderr %q", mode, stderr.String())
		}
	}
}

func lifecycleFixture(t *testing.T) *workspaceUI {
	u := navigationFixture()
	u.view = &terminal.View{Claim: terminal.ViewClaim{Token: "view"}}
	u.config = nativeconfig.Config{Programs: map[string]nativeconfig.Program{
		"agent": {Role: "agent", FreshArgv: []string{"/bin/sh"}, ResumeArgv: []string{"/bin/sh", "-c", "resume"}, Cwd: "."},
		"shell": {Role: "shell", FreshArgv: []string{"/bin/sh"}, Cwd: "."},
	}}
	return u
}

func press(u *workspaceUI, code rune, mod uv.KeyMod) { u.key(uv.Key{Code: code, Mod: mod}) }

func TestCreateWizardGoesBackWithAnswersAndCancelsBeforeCreating(t *testing.T) {
	u := lifecycleFixture(t)
	u.key(uv.Key{Code: 'r', Mod: uv.ModAlt})
	if u.menu == nil || !strings.Contains(u.menu.title, "1/5") {
		t.Fatal("Option-r did not open the repository step")
	}
	press(u, uv.KeyEnter, 0)
	u.pickerQuery("feat")
	press(u, uv.KeyEnter, 0)
	if !strings.Contains(u.menu.title, "3/5") || u.create.branch != "feat" {
		t.Fatalf("branch step: %q %+v", u.menu.title, u.create)
	}
	press(u, uv.KeyEscape, 0)
	if !strings.Contains(u.menu.title, "2/5") || u.menu.query != "feat" {
		t.Fatal("Escape did not return to the branch with its answer kept")
	}
	press(u, uv.KeyEnter, 0)
	u.pickerQuery("origin/x")
	press(u, uv.KeyEnter, 0)
	if u.create.base != "origin/x" || !strings.Contains(u.menu.title, "4/5") {
		t.Fatalf("typed base not accepted: %+v", u.create)
	}
	press(u, uv.KeyUp, 0)
	press(u, uv.KeyEnter, 0) // toggles the shell tab off
	if strings.Join(u.create.tabs, ",") != "agent" {
		t.Fatalf("tabs = %v", u.create.tabs)
	}
	press(u, uv.KeyEnter, 0)
	if !strings.Contains(u.menu.title, "5/5") || !strings.Contains(u.menu.title, "feat from origin/x with agent") {
		t.Fatalf("review: %q", u.menu.title)
	}
	press(u, 'g', uv.ModCtrl)
	if u.menu != nil || u.pending || len(u.requests) != 0 {
		t.Fatal("Ctrl-G did not cancel without a request")
	}
	u.dispatch("buffer.new")
	if !strings.Contains(u.menu.title, "1/5") || u.create.branch != "feat" {
		t.Fatal("reopening the wizard lost answers before creation")
	}
	u.create.repo, u.create.repoLabel = "/repo", "repo"
	u.createReview()
	press(u, uv.KeyEnter, 0)
	if !u.pending || len(u.requests) != 1 {
		t.Fatal("Create did not queue exactly one background request")
	}
}

func TestReloadAppliesTogetherOrKeepsLastGoodConfig(t *testing.T) {
	u := lifecycleFixture(t)
	path := filepath.Join(t.TempDir(), "config.toml")
	u.configPath = path
	if err := os.WriteFile(path, []byte("version=1\n[bindings]\n'buffer.pick'='ctrl+b'\n[theme]\nname='plain'\n[sidebar]\nvisible=false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	u.dispatch("config.reload")
	if u.keys.keys["ctrl+b"] != "buffer.pick" || u.sidebarVisible || !u.theme.Plain || !strings.Contains(u.message, "reloaded") {
		t.Fatalf("reload did not apply: %q", u.message)
	}
	if err := os.WriteFile(path, []byte("version=1\n[bindings]\n'buffer.pick'='alt+q'\n[theme]\nname='light'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	u.dispatch("config.reload")
	if u.keys.keys["ctrl+b"] != "buffer.pick" || !u.theme.Plain || !strings.Contains(u.message, "last good kept") || !strings.Contains(u.message, "assigned to both") {
		t.Fatalf("invalid reload changed state: %q", u.message)
	}
	if err := os.WriteFile(path, []byte("version=1\n[sidebar]\nwidth=2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	u.dispatch("config.reload")
	if !strings.Contains(u.message, "sidebar.width") || !strings.Contains(u.message, path) {
		t.Fatalf("error lacks its location: %q", u.message)
	}
}

func TestRestartMenuOffersResumeOnlyForStoppedRecipeTabs(t *testing.T) {
	u := lifecycleFixture(t)
	doc := buffer.Document{Version: 1, WorkspaceID: "a", Terminals: []buffer.Terminal{{ID: "t0"}}, Tabs: []buffer.Tab{{ID: "tab_open_0", Name: "agent", Root: "pane_open_0", Nodes: []buffer.Node{{ID: "pane_open_0", Kind: "pane", TerminalID: "t0"}}}}}
	u.data = core.NativeSession{Buffers: core.Buffers{Buffers: []core.SavedBuffer{{Revision: 1, Buffer: doc}}}, Host: terminal.Status{Terminals: []terminal.Info{{TerminalID: "t0", Generation: 3, WorkspaceID: "a", State: "running"}}}}
	u.workspace, u.tab, u.focus = "a", "tab_open_0", "pane_open_0"
	u.dispatch("pane.restart")
	if u.menu != nil || !strings.Contains(u.message, "still running") {
		t.Fatal("offered restart for a running program")
	}
	u.data.Host.Terminals[0].State = "lost"
	u.dispatch("pane.actions")
	if !strings.Contains(u.menu.items[0].label, "Restart this lost program") {
		t.Fatalf("pane menu lacks restart: %q", u.menu.items[0].label)
	}
	u.menu = nil
	u.dispatch("pane.restart")
	labels := []string{}
	for _, item := range u.menu.items {
		labels = append(labels, item.label)
	}
	if got := strings.Join(labels, "|"); !strings.Contains(got, "agent and resume") || !strings.Contains(got, "agent fresh") || !strings.Contains(got, "previous command") {
		t.Fatalf("restart choices = %s", got)
	}
	u.workspaces["a"] = workspace.Workspace{ID: "a", Path: t.TempDir(), State: "available"}
	press(u, uv.KeyEnter, 0)
	if !u.pending || len(u.requests) != 1 {
		t.Fatal("resume restart did not queue one request")
	}
}

func TestRemoveRefusesMainCheckoutAndActiveLoans(t *testing.T) {
	u := lifecycleFixture(t)
	u.workspaces["a"] = workspace.Workspace{ID: "a", RepositoryPath: "/repo", Path: "/repo", Branch: "main", State: "available"}
	u.dispatch("buffer.remove")
	if !strings.Contains(u.message, "main checkout") {
		t.Fatalf("main checkout: %q", u.message)
	}
	u.workspaces["a"] = workspace.Workspace{ID: "a", RepositoryPath: "/repo", Path: "/repo/a", Branch: "a", State: "available"}
	u.data.Buffers.Buffers[0].Buffer.Loans = []buffer.Loan{{ID: "loan", TerminalID: "x", Source: buffer.Location{WorkspaceID: "a"}, Destination: buffer.Location{WorkspaceID: "b"}}}
	u.dispatch("buffer.remove")
	if !strings.Contains(u.message, "Return borrowed") || u.pending {
		t.Fatalf("loan: %q", u.message)
	}
}

func TestShellCommandsDoNotWaitForLeftoverBackgroundJobs(t *testing.T) {
	base := t.TempDir()
	entry := filepath.Join(base, "st")
	// The background job inherits stdout and stderr, as a hook's dev server would.
	script := "#!/bin/sh\nsleep 20 &\nif [ \"$1\" = _create ]; then printf '%s\\n' \"$KEPT\"; fi\nexit 0\n"
	if err := os.WriteFile(entry, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ST_ENTRYPOINT", entry)
	t.Setenv("KEPT", filepath.Join(base, "tree"))
	started := time.Now()
	path, err := CreateWorktree(context.Background(), base, "feat", "", "", &bytes.Buffer{})
	if err != nil || path != filepath.Join(base, "tree") {
		t.Fatalf("create: %q %v", path, err)
	}
	if err = RemoveWorktree(context.Background(), workspace.Workspace{Branch: "feat", RepositoryPath: base}, false, true, &bytes.Buffer{}); err != nil {
		t.Fatalf("remove check: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("waited %v for a background job", elapsed)
	}
}
