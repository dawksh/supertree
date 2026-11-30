package muxui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/uitheme"
	"github.com/dawksh/supertree/internal/workspace"
)

// ErrSetupFailed means the worktree exists but its setup or hooks failed.
var ErrSetupFailed = errors.New("setup failed")

// CreateWorktree runs the shell's creation and bootstrap so trust, hooks and
// guards stay in one implementation. The shell prints only the path on stdout;
// a path with a failed exit means the worktree was kept after setup failed.
func CreateWorktree(ctx context.Context, directory, branch, from, repository string, stderr io.Writer) (string, error) {
	entry, err := entrypoint()
	if err != nil {
		return "", err
	}
	args := []string{"_create", branch}
	if from != "" {
		args = append(args, "--from", from)
	}
	if repository != "" {
		args = append(args, "--repo", repository)
	}
	var stdout bytes.Buffer
	cmd := exec.CommandContext(ctx, entry, args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = directory, &stdout, stderr
	cmd.WaitDelay = shellWaitDelay
	runErr := cmd.Run()
	if errors.Is(runErr, exec.ErrWaitDelay) {
		runErr = nil
	}
	path := strings.TrimSuffix(stdout.String(), "\n")
	if path == "" {
		return "", &command.Error{Code: "create_failed", Message: "no worktree was created"}
	}
	if !filepath.IsAbs(path) || strings.Contains(path, "\n") {
		return "", &command.Error{Code: "create_failed", Message: "worktree creation returned an invalid path"}
	}
	if runErr != nil {
		return path, ErrSetupFailed
	}
	return path, nil
}

// RemoveWorktree runs the shell's `st rm --native`, which owns the dirty,
// unpushed, rebase, main-checkout and native-program guards, and refuses while
// the tree has an open tmux session instead of closing it. check only runs the
// guards.
func RemoveWorktree(ctx context.Context, w workspace.Workspace, force, check bool, stderr io.Writer) error {
	entry, err := entrypoint()
	if err != nil {
		return err
	}
	args := []string{"rm", w.Branch, "--repo", w.RepositoryPath, "--yes", "--native"}
	if force {
		args = append(args, "--force")
	}
	if check {
		args = append(args, "--check")
	}
	cmd := exec.CommandContext(ctx, entry, args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = w.RepositoryPath, stderr, stderr
	cmd.WaitDelay = shellWaitDelay
	if err := cmd.Run(); !errors.Is(err, exec.ErrWaitDelay) {
		return err
	}
	return nil
}

// Hooks may leave background jobs (dev servers, watchers) holding our output
// pipes. Stop waiting for their output shortly after the shell itself exits.
const shellWaitDelay = 2 * time.Second

func entrypoint() (string, error) {
	entry := os.Getenv("ST_ENTRYPOINT")
	if !filepath.IsAbs(entry) {
		return "", &command.Error{Code: "invalid_arguments", Message: "native worktree creation and removal must run through st"}
	}
	return entry, nil
}

// EnsureBuffer starts a worktree's tabs the first time it is opened. Recipes
// resolve only when no buffer is saved, so a missing program cannot block
// reattaching to running ones. buffer.inspect returns an unsaved workspace as
// an empty revision-0 placeholder.
func EnsureBuffer(ctx context.Context, socket string, meta rpc.Meta, target workspace.Workspace, config nativeconfig.Config, names []string) error {
	raw, _ := json.Marshal(core.InspectArgs{WorkspaceID: target.ID})
	out, err := rpc.Call(ctx, socket, "buffer.inspect", raw, meta)
	if err != nil {
		return err
	}
	var saved core.Buffers
	if err = json.Unmarshal(out, &saved); err != nil {
		return err
	}
	if slices.ContainsFunc(saved.Buffers, func(b core.SavedBuffer) bool { return b.Buffer.WorkspaceID == target.ID && b.Revision > 0 }) {
		return nil
	}
	open := core.BufferOpen{WorkspaceID: target.ID}
	for _, name := range names {
		definition, err := config.Resolve(name, target.ID, target.Path)
		if err != nil {
			return fmt.Errorf("native program %q: %w", name, err)
		}
		open.Tabs = append(open.Tabs, core.OpenTab{Name: name, Definition: definition})
	}
	raw, _ = json.Marshal(open)
	_, err = rpc.Call(ctx, socket, "buffer.open", raw, meta)
	return err
}

// IsPartialOpen reports a first open that saved only the tabs that started.
func IsPartialOpen(err error) bool {
	var coded *command.Error
	return errors.As(err, &coded) && coded.Code == core.PartialOpen
}

// inspectAt refreshes discovery from a directory and returns its worktree.
func inspectAt(ctx context.Context, socket, path string) (workspace.Workspace, error) {
	raw, err := rpc.Call(ctx, socket, "workspace.inspect", json.RawMessage(`{}`), rpc.Meta{Directory: path})
	if err != nil {
		return workspace.Workspace{}, err
	}
	var snapshot workspace.Snapshot
	if err = json.Unmarshal(raw, &snapshot); err != nil {
		return workspace.Workspace{}, err
	}
	path = workspace.CanonicalPath(path)
	for _, w := range snapshot.Workspaces {
		if w.Path == path && w.State != "missing" {
			return w, nil
		}
	}
	return workspace.Workspace{}, fmt.Errorf("new worktree was not discovered at %s", path)
}

// lastLine keeps hidden setup output out of the raw-mode screen while still
// explaining a failure.
func lastLine(b *bytes.Buffer) string {
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if len(line) > 160 {
		line = line[:160]
	}
	return line
}

// background runs a long control task off the input loop. then runs on the
// input loop after the reply, with the task's error.
func (u *workspaceUI) background(message string, task func() (core.NativeSession, error), then func(error)) {
	if u.pending {
		u.message = "Wait for the pending operation"
		return
	}
	select {
	case u.requests <- func() workspaceReply {
		d, err := task()
		return workspaceReply{data: d, err: err, mutation: true, then: then, quiet: true}
	}:
		u.pending = true
		u.message = message
	default:
		u.message = "Control request pending; try again"
	}
}

func (u *workspaceUI) reloadConfig() {
	config, err := nativeconfig.Load(u.configPath)
	if err == nil {
		var keys *keymap
		if keys, err = buildKeymap(config); err == nil {
			theme := uitheme.Named(config.ThemeName())
			u.config, u.keys, u.theme = config, keys, &theme
			if config.Sidebar.Visible != nil {
				u.sidebarVisible = *config.Sidebar.Visible
				u.sidebarFocused = u.sidebarFocused && u.sidebarVisible
			}
			u.message = "Config reloaded; recipe changes apply to future starts"
			u.reconcile()
			return
		}
	}
	u.message = "Config not applied (last good kept): " + err.Error()
}

// recipeFor maps a buffer.open pane back to its program recipe.
func (u *workspaceUI) recipeFor(terminalID string) string {
	b := u.saved()
	if b == nil {
		return ""
	}
	for _, tab := range b.Buffer.Tabs {
		if !strings.HasPrefix(tab.ID, "tab_open_") {
			continue
		}
		pane := "pane_open_" + strings.TrimPrefix(tab.ID, "tab_open_")
		for _, n := range tab.Nodes {
			if n.ID == pane && n.TerminalID == terminalID {
				if _, ok := u.config.Programs[tab.Name]; ok {
					return tab.Name
				}
			}
		}
	}
	return ""
}

func (u *workspaceUI) restartMenu() {
	terminalID := ""
	for _, n := range u.currentTab().Nodes {
		if n.ID == u.focus && n.Kind == "pane" {
			terminalID = n.TerminalID
		}
	}
	generation, state := int64(0), ""
	for _, i := range u.data.Host.Terminals {
		if i.TerminalID == terminalID {
			generation, state = i.Generation, i.State
		}
	}
	if terminalID == "" || generation < 1 {
		u.message = "Focus a pane whose program has stopped"
		return
	}
	if state == "running" || state == "starting" {
		u.message = "Program is still running; stop it before restarting"
		return
	}
	w, ok := u.workspaces[u.workspace]
	restart := func(resume, recipe bool, name string) func() {
		return func() {
			args := core.TerminalActionArgs{WorkspaceID: u.workspace, RequestID: requestID()}
			args.Target.TerminalID, args.Target.Generation = terminalID, generation
			if recipe {
				resolve := u.config.Resolve
				if resume {
					resolve = u.config.ResolveResume
				}
				if !ok {
					u.message = "Workspace directory unavailable"
					return
				}
				definition, err := resolve(name, u.workspace, w.Path)
				if err != nil {
					u.message = err.Error()
					return
				}
				args.Definition = &definition
			}
			raw, _ := json.Marshal(args)
			socket, ctx := u.socket, u.ctx
			u.background("Restarting…", func() (core.NativeSession, error) {
				if _, err := rpc.Call(ctx, socket, "terminal.restart", raw, rpc.Meta{}); err != nil {
					return core.NativeSession{}, err
				}
				return readNativeSession(ctx, socket)
			}, func(err error) {
				if err == nil {
					u.message = "Restarted as generation " + fmt.Sprint(generation+1)
				}
			})
		}
	}
	items := []menuItem{}
	if name := u.recipeFor(terminalID); name != "" {
		if len(u.config.Programs[name].ResumeArgv) > 0 {
			items = append(items, menuItem{label: "Restart " + name + " and resume its conversation", run: restart(true, true, name)})
		}
		items = append(items, menuItem{label: "Restart " + name + " fresh (current recipe)", run: restart(false, true, name)})
	}
	items = append(items, menuItem{label: "Restart the previous command unchanged", run: restart(false, false, "")})
	u.menu = &picker{title: "Restart stopped program (" + state + ") | Enter | Esc", items: items}
}

type createAnswers struct {
	repo, repoLabel, branch, base string
	tabs                          []string
	tabsSet                       bool
}

func (u *workspaceUI) startCreate() {
	if u.readOnly || u.view == nil {
		u.message = "Writable view required"
		return
	}
	if u.create == nil {
		u.create = &createAnswers{}
	}
	if !u.create.tabsSet {
		u.create.tabs, u.create.tabsSet = u.config.TabOrder(), true
	}
	u.createRoot()
}

func (u *workspaceUI) createRoot() {
	type repo struct{ path, label string }
	repos := []repo{}
	for _, w := range u.workspaces {
		if w.RepositoryPath != "" && w.State != "missing" && !slices.ContainsFunc(repos, func(r repo) bool { return r.path == w.RepositoryPath }) {
			repos = append(repos, repo{w.RepositoryPath, filepath.Base(w.RepositoryPath)})
		}
	}
	slices.SortFunc(repos, func(a, b repo) int { return strings.Compare(a.path, b.path) })
	current := u.workspaces[u.workspace].RepositoryPath
	if u.create.repo != "" {
		current = u.create.repo
	}
	items := []menuItem{}
	selected := 0
	for i, r := range repos {
		r := r
		if r.path == current {
			selected = i
		}
		items = append(items, menuItem{label: r.label + "  " + r.path, search: r.path, run: func() {
			u.create.repo, u.create.repoLabel = r.path, r.label
			u.createBranch()
		}})
	}
	u.menu = &picker{title: "New worktree 1/5: repository | Enter | Esc/Ctrl-G cancel", items: items, selected: selected}
}

func (u *workspaceUI) createBranch() {
	p := &picker{title: "New worktree 2/5: branch name in " + u.create.repoLabel + " | type, Enter | Esc back", query: u.create.branch, back: u.createRoot}
	p.free = func(text string) {
		text = strings.TrimSpace(text)
		if text == "" || strings.ContainsAny(text, " \t") || strings.HasPrefix(text, "-") {
			u.message = "Branch names cannot be empty, contain spaces or start with -"
			u.createBranch()
			return
		}
		u.create.branch = text
		u.createBase()
	}
	u.menu = p
}

func (u *workspaceUI) createBase() {
	items := []menuItem{{label: "Repository default base", run: func() { u.create.base = ""; u.createTabs() }}}
	seen := map[string]bool{}
	for _, w := range u.workspaces {
		if w.RepositoryPath == u.create.repo && w.Branch != "" && !seen[w.Branch] {
			seen[w.Branch] = true
			branch := w.Branch
			items = append(items, menuItem{label: branch, run: func() { u.create.base = branch; u.createTabs() }})
		}
	}
	slices.SortStableFunc(items[1:], func(a, b menuItem) int { return strings.Compare(a.label, b.label) })
	p := &picker{title: "New worktree 3/5: base for " + u.create.branch + " | type any ref, Enter | Esc back", items: items, back: u.createBranch}
	p.free = func(text string) { u.create.base = strings.TrimSpace(text); u.createTabs() }
	u.menu = p
}

func (u *workspaceUI) createTabs() {
	items := []menuItem{}
	for _, name := range u.config.TabOrder() {
		name := name
		mark := "[ ]"
		if slices.Contains(u.create.tabs, name) {
			mark = "[x]"
		}
		items = append(items, menuItem{label: mark + " " + name, run: func() {
			if slices.Contains(u.create.tabs, name) {
				u.create.tabs = slices.DeleteFunc(u.create.tabs, func(t string) bool { return t == name })
			} else {
				u.create.tabs = append(u.create.tabs, name)
				order := u.config.TabOrder()
				slices.SortFunc(u.create.tabs, func(a, b string) int { return slices.Index(order, a) - slices.Index(order, b) })
			}
			u.createTabs()
		}})
	}
	items = append(items, menuItem{label: "Continue to review", run: func() {
		if len(u.create.tabs) == 0 {
			u.message = "Choose at least one starting tab"
			u.createTabs()
			return
		}
		u.createReview()
	}})
	u.menu = &picker{title: "New worktree 4/5: starting tabs | Enter toggles | Esc back", items: items, selected: len(items) - 1, back: u.createBase}
}

func (u *workspaceUI) createReview() {
	base := u.create.base
	if base == "" {
		base = "repository default"
	}
	title := fmt.Sprintf("New worktree 5/5: %s / %s from %s with %s | Esc back", u.create.repoLabel, u.create.branch, base, strings.Join(u.create.tabs, ", "))
	u.menu = &picker{title: title, back: u.createTabs, items: []menuItem{
		{label: "Create worktree, run setup and open it", run: u.runCreate},
		{label: "Cancel (nothing is created)", run: func() { u.create = nil }},
	}}
}

func (u *workspaceUI) runCreate() {
	answers := *u.create
	ctx, socket, config := u.ctx, u.socket, u.config
	var output bytes.Buffer
	var created workspace.Workspace
	var path, partial string
	open := func() (core.NativeSession, error) {
		w, err := inspectAt(ctx, socket, path)
		if err != nil {
			return core.NativeSession{}, err
		}
		created = w
		if err = EnsureBuffer(ctx, socket, rpc.Meta{Directory: path}, w, config, answers.tabs); IsPartialOpen(err) {
			partial = err.Error()
		} else if err != nil {
			return core.NativeSession{}, err
		}
		return readNativeSession(ctx, socket)
	}
	switchTo := func(err error) {
		if err != nil {
			return
		}
		u.create = nil
		u.workspaces[created.ID] = created
		u.selectBuffer(created.ID)
		u.message = "Opened " + created.Label
		if partial != "" {
			u.message = partial
		}
	}
	u.background("Creating "+answers.branch+" and running setup…", func() (core.NativeSession, error) {
		var err error
		path, err = CreateWorktree(ctx, answers.repo, answers.branch, answers.base, answers.repo, &output)
		if err != nil {
			return core.NativeSession{}, err
		}
		return open()
	}, func(err error) {
		switch {
		case errors.Is(err, ErrSetupFailed):
			u.message = ""
			u.menu = &picker{title: "Setup failed: " + lastLine(&output) + " | worktree kept at " + path, items: []menuItem{
				{label: "Open it anyway", run: func() { u.background("Opening…", open, switchTo) }},
				{label: "Leave it closed (run st native there later)", run: func() { u.create = nil }},
			}}
		case err != nil:
			if line := lastLine(&output); line != "" {
				u.message = "Not created: " + line
			}
		default:
			switchTo(nil)
		}
	})
}

func (u *workspaceUI) startRemove() {
	w, ok := u.workspaces[u.workspace]
	switch {
	case u.readOnly || u.view == nil:
		u.message = "Writable view required"
		return
	case !ok || w.Branch == "" || w.Detached:
		u.message = "Only a branch worktree can be removed here"
		return
	case w.Path == w.RepositoryPath || w.Kind == "main":
		u.message = "The main checkout cannot be removed"
		return
	}
	saved := u.saved()
	if saved == nil {
		u.message = "Buffer is not saved"
		return
	}
	for _, b := range u.data.Buffers.Buffers {
		for _, loan := range b.Buffer.Loans {
			if loan.Source.WorkspaceID == w.ID || loan.Destination.WorkspaceID == w.ID {
				u.message = "Return borrowed or lent terminals (M-u) before removing this worktree"
				return
			}
		}
	}
	running := []string{}
	targets := []core.TerminalActionArgs{}
	for _, info := range u.data.Host.Terminals {
		if info.WorkspaceID == w.ID && (info.State == "running" || info.State == "starting") {
			label := u.programLabel(info.TerminalID)
			if label == "" {
				label = info.TerminalID
			}
			running = append(running, label)
			a := core.TerminalActionArgs{WorkspaceID: w.ID, RequestID: requestID()}
			a.Target.TerminalID, a.Target.Generation = info.TerminalID, info.Generation
			targets = append(targets, a)
		}
	}
	ctx, socket, revision, current := u.ctx, u.socket, saved.Revision, u.data
	var output bytes.Buffer
	u.background("Checking "+w.Branch+" for unsaved work…", func() (core.NativeSession, error) {
		return current, RemoveWorktree(ctx, w, false, true, &output)
	}, func(err error) {
		dirty := false
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 3 {
			dirty = true
		} else if err != nil {
			u.message = "Cannot remove: " + lastLine(&output)
			return
		}
		programs := "no running programs"
		if len(running) > 0 {
			programs = "stops " + strings.Join(running, ", ")
		}
		remove := func(force bool) func() {
			return func() {
				output.Reset()
				u.background("Removing "+w.Branch+"…", func() (core.NativeSession, error) {
					return removeNative(ctx, socket, w, targets, revision, force, &output)
				}, func(err error) {
					if err != nil {
						if line := lastLine(&output); line != "" {
							u.message = "Not removed: " + line
						}
						return
					}
					u.message = "Removed " + w.Label
					if entries := u.bufferEntries(); len(entries) > 0 {
						u.selectBuffer(entries[0].ID)
					}
				})
			}
		}
		title := "Remove " + w.Label + "? " + programs + "; deletes the checkout; merged branch is deleted"
		items := []menuItem{{label: "Cancel", run: func() {}}}
		if !dirty {
			items = append(items, menuItem{label: "Confirm removal", run: remove(false)})
		} else {
			title = w.Label + " has uncommitted or unpushed work (" + lastLine(&output) + ")"
			items = append(items, menuItem{label: "Force remove, losing that work... (type the branch name)", run: func() {
				p := &picker{title: "Type " + w.Branch + " to force-remove; unsaved work is lost | Esc cancels"}
				p.free = func(text string) {
					if text != w.Branch {
						u.message = "Name did not match; nothing was removed"
						return
					}
					remove(true)()
				}
				u.menu = p
			}})
		}
		u.menu = &picker{title: title, items: items}
	})
}

// removeNative settles programs before Git work: stop, wait, then run the
// guarded shell removal, then forget the buffer.
func removeNative(ctx context.Context, socket string, w workspace.Workspace, targets []core.TerminalActionArgs, revision int64, force bool, output io.Writer) (core.NativeSession, error) {
	for _, t := range targets {
		raw, _ := json.Marshal(t)
		if _, err := rpc.Call(ctx, socket, "terminal.stop", raw, rpc.Meta{}); err != nil {
			fmt.Fprintf(output, "could not stop a program: %v\n", err)
			return core.NativeSession{}, err
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		d, err := readNativeSession(ctx, socket)
		if err != nil {
			return d, err
		}
		alive := slices.ContainsFunc(d.Host.Terminals, func(i terminal.Info) bool {
			return i.WorkspaceID == w.ID && (i.State == "running" || i.State == "starting")
		})
		if !alive {
			break
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(output, "a program did not exit; force stop it (M-o) and try again")
			return d, errors.New("program still running")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := RemoveWorktree(ctx, w, force, false, output); err != nil {
		return core.NativeSession{}, err
	}
	raw, _ := json.Marshal(core.BufferClose{WorkspaceID: w.ID, ExpectedRevision: revision})
	if _, err := rpc.Call(ctx, socket, "buffer.close", raw, rpc.Meta{Directory: w.RepositoryPath}); err != nil {
		fmt.Fprintf(output, "worktree removed; its layout was kept: %v\n", err)
		return core.NativeSession{}, err
	}
	return readNativeSession(ctx, socket)
}
