package muxui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/rpc"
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
		if !strings.Contains(stderr.String(), want) || lastLine(stderr.String()) != strings.TrimSpace(want) && want != "" {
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
	agent := u.config.Programs["agent"]
	agent.FreshArgv = []string{"/fixture/codex"}
	u.config.Programs["agent"] = agent
	u.key(uv.Key{Code: 'r', Mod: uv.ModAlt})
	if u.menu == nil || u.menu.step != "1/5" {
		t.Fatal("Option-r did not open the repository step")
	}
	press(u, uv.KeyEnter, 0)
	u.pickerQuery("feat")
	press(u, uv.KeyEnter, 0)
	if u.menu.step != "3/5" || u.create.branch != "feat" {
		t.Fatalf("branch step: %q %+v", u.menu.title, u.create)
	}
	press(u, uv.KeyEscape, 0)
	if u.menu.step != "2/5" || u.menu.query != "feat" {
		t.Fatal("Escape did not return to the branch with its answer kept")
	}
	press(u, uv.KeyEnter, 0)
	// "feat" loosely matches the listed "feature" branch; typed text still wins.
	u.pickerQuery("feat")
	press(u, uv.KeyEnter, 0)
	if u.create.base != "feat" {
		t.Fatalf("typed base replaced by a loose match: %q", u.create.base)
	}
	press(u, uv.KeyEscape, 0)
	if u.menu.query != "feat" {
		t.Fatalf("typed base not kept on back: %q", u.menu.query)
	}
	u.menu.query = ""
	u.pickerQuery("feat")
	press(u, uv.KeyDown, 0)
	press(u, uv.KeyUp, 0)
	press(u, uv.KeyEnter, 0)
	if u.create.base != "feature" {
		t.Fatalf("arrowing to a branch did not pick it: %q", u.create.base)
	}
	press(u, uv.KeyEscape, 0)
	if visible := u.menu.visible(); u.menu.items[visible[u.menu.selected]].label != "feature" {
		t.Fatal("chosen base row not reselected on back")
	}
	u.menu.query = ""
	u.pickerQuery("origin/x")
	press(u, uv.KeyEnter, 0)
	if u.create.base != "origin/x" || u.menu.step != "4/5" {
		t.Fatalf("typed base not accepted: %+v", u.create)
	}
	if u.menu.items[0].label != "[x] Codex" || u.menu.items[1].label != "[x] Shell" {
		t.Fatalf("starting tab labels: %q, %q", u.menu.items[0].label, u.menu.items[1].label)
	}
	press(u, uv.KeyUp, 0)
	press(u, uv.KeyEnter, 0) // toggles the shell tab off
	if strings.Join(u.create.tabs, ",") != "agent" || u.menu.selected != 1 {
		t.Fatalf("tabs = %v, cursor %d", u.create.tabs, u.menu.selected)
	}
	press(u, uv.KeyDown, 0)
	press(u, uv.KeyEnter, 0)
	if u.menu.step != "5/5" || u.menu.summary[2] != "Base        origin/x" || u.menu.summary[3] != "Tabs        Codex" {
		t.Fatalf("review: %q %q", u.menu.title, u.menu.summary)
	}
	press(u, 'g', uv.ModCtrl)
	if u.menu != nil || u.pending || len(u.requests) != 0 {
		t.Fatal("Ctrl-G did not cancel without a request")
	}
	u.dispatch("buffer.new")
	if u.menu.step != "1/5" || u.create.branch != "feat" {
		t.Fatal("reopening the wizard lost answers before creation")
	}
	t.Setenv("ST_ENTRYPOINT", "")
	u.create.repo, u.create.repoLabel = t.TempDir(), "repo"
	u.createReview()
	press(u, uv.KeyEnter, 0)
	if u.pending || u.creating == nil {
		t.Fatal("Create did not start independently of pending layout changes")
	}
	u.startCreate()
	if u.menu != nil || !strings.Contains(u.message, "already being created") {
		t.Fatal("a second create was allowed")
	}
	runQueued(t, u)
	if u.creating != nil || u.create == nil || !strings.Contains(u.message, "Not created") {
		t.Fatal("failed creation lost the draft or left the client busy")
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
	if got := strings.Join(labels, "|"); !strings.Contains(got, "agent using its resume command") || !strings.Contains(got, "agent fresh") || !strings.Contains(got, "previous command") {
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

func runQueued(t *testing.T, u *workspaceUI) {
	t.Helper()
	select {
	case task := <-u.requests:
		r := task()
		u.pending, u.longTask, u.detachAnyway = false, "", false
		if r.err == nil {
			u.data = r.data
		}
		if r.then != nil {
			r.then(r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no queued request")
	}
}

func TestDetachDuringCreationAsksFirstAndCreationSurvivesIt(t *testing.T) {
	u := lifecycleFixture(t)
	u.shellTask("Creating feat…", func() (core.NativeSession, error) { return core.NativeSession{}, nil }, nil)
	u.dispatch("detach")
	if u.wantDetach || !strings.Contains(u.message, "Creating feat is still running") {
		t.Fatalf("first detach left immediately: %q", u.message)
	}
	u.dispatch("detach")
	if !u.wantDetach {
		t.Fatal("second detach was refused")
	}
	// The shell runs in its own process group and is not tied to the client's
	// context, so it finishes after a detach.
	base := t.TempDir()
	entry := filepath.Join(base, "st")
	if err := os.WriteFile(entry, []byte("#!/bin/sh\nsleep 1\nprintf '%s\\n' \"$KEPT\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ST_ENTRYPOINT", entry)
	t.Setenv("KEPT", filepath.Join(base, "tree"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	path, err := CreateWorktree(context.WithoutCancel(ctx), base, "feat", "", "", io.Discard)
	if err != nil || path != filepath.Join(base, "tree") {
		t.Fatalf("detached creation: %q %v", path, err)
	}
}

func TestFailureAfterCreationOffersOpeningNotRecreating(t *testing.T) {
	u := lifecycleFixture(t)
	base := t.TempDir()
	entry := filepath.Join(base, "st")
	if err := os.WriteFile(entry, []byte("#!/bin/sh\nprintf '%s\\n' \"$KEPT\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ST_ENTRYPOINT", entry)
	t.Setenv("KEPT", filepath.Join(base, "tree"))
	u.socket = filepath.Join(base, "no-daemon.sock")
	u.create = &createAnswers{repo: base, repoLabel: "repo", branch: "feat", tabs: []string{"agent"}, tabsSet: true}
	u.runCreate()
	runQueued(t, u) // creation succeeds but opening requires the absent daemon
	if u.create != nil {
		t.Fatal("answers kept after the worktree was created; a retry would create again")
	}
	if u.menu == nil || u.menu.title != "Could not open worktree" || !u.menu.choicesOnly || u.menu.summary[0] != filepath.Join(base, "tree") || u.menu.items[0].label != "Retry open" {
		t.Fatalf("after-create failure: %+v %q", u.menu, u.message)
	}
}

func TestWorktreePickerOffersCreationAboveRecentTrees(t *testing.T) {
	u := lifecycleFixture(t)
	u.bufferPicker()
	if u.menu.items[0].action != "buffer.new" || u.menu.selected != 1 {
		t.Fatal("creation should be one row above the default selection")
	}
	press(u, uv.KeyUp, 0)
	press(u, uv.KeyEnter, 0)
	if u.menu == nil || u.menu.step != "1/5" {
		t.Fatal("Up and Enter did not start the wizard")
	}
	u.readOnly = true
	u.bufferPicker()
	press(u, uv.KeyUp, 0)
	press(u, uv.KeyEnter, 0)
	if u.menu == nil || u.menu.items[0].disabled == "" {
		t.Fatal("read-only picker allowed worktree creation")
	}
}

func TestWorktreePickerShortcutAndDuplicateWizardBranch(t *testing.T) {
	u := lifecycleFixture(t)
	keys, err := buildKeymap(nativeconfig.Config{Bindings: map[string]string{"buffer.new": "alt+y"}})
	if err != nil {
		t.Fatal(err)
	}
	u.keys = keys
	u.bufferPicker()
	press(u, 'y', uv.ModAlt)
	if u.menu == nil || u.menu.step != "1/5" {
		t.Fatal("configured new-worktree shortcut did not open the wizard from the picker")
	}
	press(u, uv.KeyEnter, 0)
	u.pickerQuery("main")
	press(u, uv.KeyEnter, 0)
	if u.menu.step != "2/5" || u.menu.query != "main" || !strings.Contains(u.menu.notice, "Branch already open") {
		t.Fatalf("duplicate branch changed the prompt or lost its validation: step %q, query %q, notice %q", u.menu.step, u.menu.query, u.menu.notice)
	}
}

func TestRemovalRechecksGuardsBeforeStoppingAnything(t *testing.T) {
	base := t.TempDir()
	entry := filepath.Join(base, "st")
	log := filepath.Join(base, "calls")
	if err := os.WriteFile(entry, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> '"+log+"'\necho 'feat has uncommitted work' >&2\nexit 3\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ST_ENTRYPOINT", entry)
	out, err := os.CreateTemp(base, "out")
	if err != nil {
		t.Fatal(err)
	}
	// No daemon socket: had it tried to stop programs first, the error would differ.
	_, err = removeNative(context.Background(), filepath.Join(base, "none.sock"), workspace.Workspace{ID: "w", Branch: "feat", RepositoryPath: base}, false, out, nil, func(string) {})
	data, _ := os.ReadFile(out.Name())
	calls, _ := os.ReadFile(log)
	if err == nil || !strings.Contains(string(data), "refused before any program was stopped") || strings.TrimSpace(string(calls)) != "rm feat --repo "+base+" --yes --native --check" {
		t.Fatalf("err %v\noutput %s\ncalls %s", err, data, calls)
	}
}

func TestRemovedWorktreeOffersToForgetItsLayout(t *testing.T) {
	u := lifecycleFixture(t)
	u.workspace = "b" // the fixture's "b" worktree is missing
	u.chooseTab("")
	u.dispatch("buffer.remove")
	if u.menu == nil || !strings.Contains(u.menu.title, "no longer exists") {
		t.Fatalf("missing worktree: %+v %q", u.menu, u.message)
	}
}

func TestRestartUsesRecordedRecipeAndOwningWorktree(t *testing.T) {
	u := lifecycleFixture(t)
	owner := t.TempDir()
	doc := buffer.Document{Version: 1, WorkspaceID: "a", Terminals: []buffer.Terminal{}, Tabs: []buffer.Tab{{ID: "t", Name: "Moved", Root: "p", Nodes: []buffer.Node{{ID: "p", Kind: "pane", TerminalID: "borrowed"}}}}}
	u.data = core.NativeSession{Recipes: map[string]string{"borrowed": "agent"}, Buffers: core.Buffers{Buffers: []core.SavedBuffer{{Revision: 1, Buffer: doc}}}, Host: terminal.Status{Terminals: []terminal.Info{{TerminalID: "borrowed", Generation: 1, WorkspaceID: "b", State: "exited"}}}}
	u.workspaces = map[string]workspace.Workspace{"b": {ID: "b", Path: owner, State: "available"}}
	u.workspace, u.tab, u.focus = "a", "t", "p"
	u.dispatch("pane.restart")
	if u.menu == nil || !strings.Contains(u.menu.items[0].label, "agent using its resume command") {
		t.Fatalf("recorded recipe not offered for a moved pane: %+v", u.menu)
	}
	press(u, uv.KeyEnter, 0)
	if !u.pending || len(u.requests) != 1 {
		t.Fatalf("restart in the owning worktree was not queued: %q", u.message)
	}
}

func TestRemovalConfirmationRejectsNewPrograms(t *testing.T) {
	base := workspace.CanonicalPath(t.TempDir())
	repo := filepath.Join(base, "repo")
	tree := filepath.Join(base, "feature")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git: %s: %v", out, err)
		}
	}
	git("init", "-q", "-b", "main")
	git("-c", "user.name=Review", "-c", "user.email=review@example.invalid", "commit", "--allow-empty", "-qm", "initial")
	git("worktree", "add", "-qb", "feature", tree)
	state := filepath.Join(base, "native")
	options := workspace.Options{StateDir: state, WorktreeRoot: base, Directory: repo}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	hostReady := make(chan struct{})
	hostDone := make(chan error, 1)
	go func() {
		hostDone <- terminal.ServeReady(ctx, filepath.Join(state, "native-host"), func() { close(hostReady) })
	}()
	select {
	case <-hostReady:
	case err := <-hostDone:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer func() { cancel(); <-hostDone }()
	socket := rpc.SocketPath(state)
	coreReady := make(chan struct{})
	coreDone := make(chan error, 1)
	go func() {
		coreDone <- rpc.ServeNativeReady(ctx, options, socket, io.Discard, func() { close(coreReady) })
	}()
	select {
	case <-coreReady:
	case err := <-coreDone:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer func() { cancel(); <-coreDone }()
	call := func(method string, args any) json.RawMessage {
		t.Helper()
		raw, _ := json.Marshal(args)
		out, err := rpc.Call(ctx, socket, method, raw, rpc.Meta{})
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		return out
	}
	var snap workspace.Snapshot
	if err := json.Unmarshal(call("workspace.inspect", struct{}{}), &snap); err != nil {
		t.Fatal(err)
	}
	var w workspace.Workspace
	for _, candidate := range snap.Workspaces {
		if candidate.Path == tree {
			w = candidate
		}
	}
	if w.ID == "" {
		t.Fatal("feature not discovered")
	}
	def := terminal.Definition{WorkspaceID: w.ID, Executable: "/bin/sh", Args: []string{"-c", "exec /bin/sleep 120"}, Directory: tree, Environment: map[string]string{"PATH": "/usr/bin:/bin"}, Columns: 80, Rows: 24}
	call("buffer.open", core.BufferOpen{WorkspaceID: w.ID, Tabs: []core.OpenTab{{Name: "original", Definition: def}}})
	data, err := readNativeSession(ctx, socket)
	if err != nil {
		t.Fatal(err)
	}
	u := lifecycleFixture(t)
	u.ctx, u.socket, u.data = ctx, socket, data
	u.workspace = w.ID
	u.workspaces = map[string]workspace.Workspace{w.ID: w}
	u.chooseTab("")
	// A successful guard is enough: checkout deletion is irrelevant to proving
	// which terminals were stopped, and buffer.close may subsequently refuse.
	entry := filepath.Join(base, "st-guard")
	if err = os.WriteFile(entry, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ST_ENTRYPOINT", entry)
	u.startRemove()
	if len(u.requests) != 1 {
		t.Fatal("no guard queued")
	}
	checked := (<-u.requests)()
	if checked.err != nil {
		t.Fatal(checked.err)
	}
	u.pending = false
	u.data = checked.data
	checked.then(nil)
	if u.menu == nil || !strings.Contains(strings.Join(u.menu.summary, " "), "Stops Shell") || !u.menu.choicesOnly {
		t.Fatalf("confirmation: %+v", u.menu)
	}
	u.pickerQuery("confirm removal")
	press(u, uv.KeyEnter, 0)
	if u.menu != nil || u.removingID != "" {
		t.Fatal("typed-ahead text bypassed the default cancel choice")
	}
	if err = os.WriteFile(entry, []byte("#!/bin/sh\nexit 3\n"), 0700); err != nil {
		t.Fatal(err)
	}
	u.startRemove()
	runQueued(t, u)
	if u.menu == nil || !strings.Contains(strings.Join(u.menu.summary, " "), "Stops Shell") || !strings.Contains(u.menu.summary[0], "will be lost") {
		t.Fatalf("dirty confirmation omitted risk or programs: %+v", u.menu)
	}
	press(u, uv.KeyDown, 0)
	press(u, uv.KeyEnter, 0)
	u.pickerQuery("wrong-name")
	press(u, uv.KeyEnter, 0)
	if u.removingID != "" || !strings.Contains(u.message, "nothing was removed") {
		t.Fatal("dirty removal did not require an exact name")
	}
	if err = os.WriteFile(entry, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	u.startRemove()
	runQueued(t, u)
	confirmed := u.menu.title
	// Launch a real additional process through the existing RPC while the
	// human's confirmation remains open. It was not in the displayed inventory.
	def.Executable, def.Args = "/bin/sleep", []string{"120"}
	var added terminal.Info
	if err = json.Unmarshal(call("terminal.launch", core.TerminalLaunchArgs{RequestID: "after-confirmation", Definition: def}), &added); err != nil {
		t.Fatal(err)
	}
	u.menu.items[1].run()
	if u.pending || u.removingID != w.ID {
		t.Fatal("removal did not reserve just the confirmed worktree")
	}
	var result workspaceReply
	select {
	case refresh := <-u.requests:
		result = refresh()
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	result.then(result.err)
	if u.removingID != "" || !strings.Contains(u.message, "running programs changed") {
		t.Fatalf("removal did not report the conflict: %s", u.message)
	}
	host, err := terminal.Call(ctx, filepath.Join(state, "native-host"), terminal.Request{Op: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range host.Status.Terminals {
		if info.TerminalID == added.TerminalID {
			if info.State != "running" {
				t.Fatalf("program launched after confirmation was stopped: confirmation=%q added=%s state=%s removal_result=%v", confirmed, added.TerminalID, info.State, result.err)
			}
			return
		}
	}
	t.Fatal("added terminal disappeared")
}

func TestSplitPickerStartsInstalledAgentWithoutConfigChanges(t *testing.T) {
	u := lifecycleFixture(t)
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	bin := filepath.Join(dir, "claude")
	install := func() {
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	pick := func() {
		press(u, 'v', uv.ModAlt)
		u.pickerQuery("claude")
		rows := u.menu.visible()
		if len(rows) != 1 || u.menu.items[rows[0]].label != "Start Claude" || u.menu.items[rows[0]].resume != nil {
			t.Fatal("expected a fresh Claude choice")
		}
	}
	install()
	pick()
	press(u, uv.KeyEscape, 0)
	if len(u.requests) != 0 {
		t.Fatal("cancelled split submitted a launch")
	}
	pick()
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	press(u, uv.KeyEnter, 0)
	if len(u.requests) != 0 || !strings.Contains(u.message, "unavailable") {
		t.Fatalf("missing executable did not prevent launch: %s", u.message)
	}
	install()
	pick()
	press(u, uv.KeyEnter, 0)
	if !u.pending || len(u.requests) != 1 || len(u.config.Programs) != 2 {
		t.Fatalf("expected one split and unchanged config: %s", u.message)
	}
}

func TestSplitResumeRequiresConfirmationAndWritableView(t *testing.T) {
	u := lifecycleFixture(t)
	u.splitMenu(splitPrograms)
	press(u, 'r', uv.ModCtrl)
	if u.menu == nil || u.menu.items[0].label != "Cancel" {
		t.Fatal("resume did not offer cancel first")
	}
	press(u, uv.KeyEnter, 0)
	if u.menu != nil || len(u.requests) != 0 {
		t.Fatal("default choice submitted a resume")
	}
	u.readOnly = true
	u.splitMenu(splitPrograms)
	press(u, 'r', uv.ModCtrl)
	if u.menu == nil || u.menu.title != "Split pane" || len(u.requests) != 0 {
		t.Fatal("read-only client could start a resume")
	}
}

func TestReloadReportsPendingHostLimit(t *testing.T) {
	u := lifecycleFixture(t)
	u.hostDir = filepath.Join(t.TempDir(), "host")
	u.configPath = filepath.Join(t.TempDir(), "settings.toml")
	ctx, cancel := context.WithCancel(context.Background())
	u.ctx = ctx
	done := make(chan error, 1)
	ready := make(chan struct{})
	go func() { done <- terminal.ServeReadyWithLimit(ctx, u.hostDir, 40, func() { close(ready) }) }()
	select {
	case err := <-done:
		cancel()
		t.Fatal(err)
	case <-ready:
	}
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	hello, err := terminal.Call(ctx, u.hostDir, terminal.Request{Op: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	u.data.Host = *hello.Status
	for _, tc := range []struct{ toml, notice string }{
		{"[host]\nmax_terminals=40", "Config reloaded"},
		{"[host]\nmax_terminals=64", "Terminal limit stays at 40 until the terminal host restarts (config asks for 64)"},
		{"", "Terminal limit stays at 40 until the terminal host restarts (saved limit is 24)"},
	} {
		if err := os.WriteFile(u.configPath, []byte("version=1\n"+tc.toml), 0600); err != nil {
			t.Fatal(err)
		}
		u.dispatch("config.reload")
		if !strings.Contains(u.message, tc.notice) {
			t.Fatalf("%q: %q", tc.toml, u.message)
		}
	}
}

func TestBackgroundRemovalKeepsNavigationAndOtherEditsIndependent(t *testing.T) {
	u := lifecycleFixture(t)
	// Fail the second guard before any RPC can stop a program. Defer
	// applying its reply until the user has navigated and started an edit.
	base := t.TempDir()
	entry := filepath.Join(base, "st")
	if err := os.WriteFile(entry, []byte("#!/bin/sh\nexit 3\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ST_ENTRYPOINT", entry)
	t.Setenv("TMPDIR", base)
	w := workspace.Workspace{ID: "a", Branch: "topic", Label: "repo/topic", RepositoryPath: base, Path: filepath.Join(base, "topic"), State: "available", Managed: true}
	u.workspaces["a"] = w
	for _, id := range []string{"b", "c"} {
		u.workspaces[id] = workspace.Workspace{ID: id, Path: filepath.Join(base, id), State: "available", Managed: true}
	}
	u.data.Buffers.Buffers = append(u.data.Buffers.Buffers, core.SavedBuffer{Revision: 1, Buffer: buffer.Document{WorkspaceID: "c"}})
	u.history = []string{"b", "c"}
	u.beginRemoval(w, false, nil)
	if u.pending || u.workspace != "c" || len(u.worktreeEntries()) != 2 || u.removalStatus == "" {
		t.Fatalf("unexpected fallback or pending state: %q %t %q", u.workspace, u.pending, u.removalStatus)
	}
	u.selectBuffer("a")
	if u.workspace != "c" {
		t.Fatal("switched back to a worktree being removed")
	}
	u.lastBuffer()
	if u.workspace != "b" {
		t.Fatal("last buffer did not skip the worktree being removed")
	}
	u.dispatch("detach")
	if u.wantDetach || !strings.Contains(u.message, "Press detach again") {
		t.Fatal("removal lost detach warning")
	}
	u.dispatch("detach")
	if !u.wantDetach {
		t.Fatal("explicit second detach was refused")
	}
	u.pending = true
	select {
	case refresh := <-u.requests:
		r := refresh()
		r.then(r.err)
	case <-time.After(5 * time.Second):
		t.Fatal("no completion received")
	}
	if !u.pending || u.workspace != "b" || u.removingID != "" || len(u.worktreeEntries()) != 3 || !strings.Contains(u.message, "Could not remove topic") {
		t.Fatalf("failed removal disrupted another buffer or edit: %q %t %q", u.workspace, u.pending, u.message)
	}
}

func TestSetupFailureKeepsCurrentPickerAndRetriesOnlyOpen(t *testing.T) {
	u := lifecycleFixture(t)
	base := t.TempDir()
	entry := filepath.Join(base, "st")
	t.Setenv("ST_ENTRYPOINT", entry)
	t.Setenv("TMPDIR", base)
	u.socket = filepath.Join(base, "absent.sock")
	if err := os.WriteFile(entry, []byte(`#!/bin/sh
echo called >> calls
echo 'hook failed' >&2
printf '%s/tree\n' "$PWD"
exit 2
`), 0700); err != nil {
		t.Fatal(err)
	}
	u.create = &createAnswers{repo: base, branch: "feat", tabs: []string{"shell"}}
	u.runCreate()
	u.workspaces["new"] = workspace.Workspace{ID: "new", RepositoryPath: base, Branch: "feat", Managed: true, State: "available"}
	u.workspaces["other"] = workspace.Workspace{ID: "other", RepositoryPath: "/other", Branch: "feat", Managed: true, State: "available"}
	u.bufferPicker()
	active := u.menu
	if len(active.items) != 4 || active.items[0].disabled == "" {
		t.Fatalf("expected two saved buffers and only the other repo's unopened feat: %+v", active.items)
	}
	runQueued(t, u)
	if u.menu != active || u.create != nil || u.creating != nil || u.createRecovery == nil || !strings.Contains(u.message, "M-r") {
		t.Fatalf("setup failure interrupted picker or lost recovery: %+v %q", u.menu, u.message)
	}
	press(u, uv.KeyEscape, 0)
	press(u, 'r', uv.ModAlt)
	if u.menu == nil || u.menu.title != "Worktree setup failed" || !strings.Contains(u.menu.summary[1], "hook failed") {
		t.Fatalf("missing setup error: %+v", u.menu)
	}
	press(u, uv.KeyEnter, 0)
	runQueued(t, u)
	if u.menu == nil || u.menu.title != "Could not open worktree" || u.menu.items[0].label != "Retry open" {
		t.Fatalf("failed to offer open retry: %+v", u.menu)
	}
	press(u, uv.KeyEnter, 0)
	runQueued(t, u)
	if calls, err := os.ReadFile(filepath.Join(base, "calls")); err != nil || string(calls) != "called\n" {
		t.Fatalf("retried creation instead of opening: %q %v", calls, err)
	}
}

func TestRecordedCreationKeepsSubsequentStepsOnTheSelectedWorktree(t *testing.T) {
	u := lifecycleFixture(t)
	u.startRecording()
	u.creating = &creation{
		answers: createAnswers{repo: "/repo", branch: "feat", base: "main", tabs: []string{"shell"}},
		path:    "/repo/feat", created: workspace.Workspace{ID: "new", Label: "repo/feat", Path: "/repo/feat"},
	}
	u.bufferPicker()
	menu := u.menu
	u.finishCreation(u.creating, nil)
	if u.menu != menu || u.workspace != "a" {
		t.Fatal("creation interrupted the active picker")
	}
	if u.recording == nil || len(u.recording.Steps) != 3 {
		t.Fatalf("expected create, open and focus: %+v (%s)", u.recording, u.message)
	}
	steps := u.recording.Steps
	if steps[0].Action != "workspace.create" || steps[1].Action != "workspace.open" ||
		steps[2].Action != "workspace.focus" || steps[2].Args["workspace_id"] != "a" {
		t.Fatalf("replay would target a different worktree: %+v", steps)
	}
}

func TestCreationCompletionPreservesIndependentEdit(t *testing.T) {
	u := lifecycleFixture(t)
	u.pending = true
	u.creating = &creation{answers: createAnswers{branch: "feat"}, path: "/repo/feat", created: workspace.Workspace{ID: "new", Label: "repo/feat"}}
	u.finishCreation(u.creating, nil)
	if !u.pending || u.creating != nil || u.workspace != "a" || !strings.Contains(u.message, "Ready") || u.workspaces["new"].ID != "new" {
		t.Fatalf("background completion disturbed another edit: %+v", u)
	}
}

func TestWorktreeProgressAndDetachWarning(t *testing.T) {
	u, screen := visualFixture(t, 72, 20, "ansi")
	u.creating = &creation{answers: createAnswers{branch: "feat"}, started: time.Now().Add(-3 * time.Second)}
	footer := func() string {
		t.Helper()
		if err := u.paint(); err != nil {
			t.Fatal(err)
		}
		return screenLine(screen, u.height-1)
	}
	if row := footer(); !strings.Contains(row, "Creating feat") || !strings.HasSuffix(strings.TrimSpace(row), "3s") {
		t.Fatalf("no elapsed time in %q", row)
	}
	u.creating.opening = true
	if row := footer(); !strings.Contains(row, "Opening feat") {
		t.Fatalf("missing opening phase: %q", row)
	}
	u.dispatch("detach")
	if row := footer(); u.wantDetach || !strings.Contains(row, "Press detach again") || !u.progressStart().IsZero() {
		t.Fatalf("missing detach warning: %q", row)
	}
	u.dispatch("detach")
	if !u.wantDetach {
		t.Fatal("explicit second detach was refused")
	}
}
