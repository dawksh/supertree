package muxui

import (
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
	"syscall"
	"time"

	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/uitheme"
	"github.com/dawksh/supertree/internal/workflow"
	"github.com/dawksh/supertree/internal/workspace"
)

// ErrSetupFailed means the worktree exists but its setup or hooks failed.
var ErrSetupFailed = errors.New("setup failed")

// CreateWorktree runs the shell's creation and bootstrap so trust, hooks and
// guards stay in one implementation. The shell prints only the path on stdout;
// a path with a failed exit means the worktree was kept after setup failed.
func CreateWorktree(ctx context.Context, directory, branch, from, repository string, stderr io.Writer) (string, error) {
	return createWorktree(ctx, directory, branch, from, repository, stderr, false)
}

// CreateNewWorktree shares the ordinary trust/setup path but refuses adoption of
// an existing branch. A new macro run is never recovery of an earlier create.
func CreateNewWorktree(ctx context.Context, directory, branch, from, repository string, stderr io.Writer) (string, error) {
	return createWorktree(ctx, directory, branch, from, repository, stderr, true)
}
func createWorktree(ctx context.Context, directory, branch, from, repository string, stderr io.Writer, newOnly bool) (string, error) {
	entry, err := entrypoint()
	if err != nil {
		return "", err
	}
	args := []string{"_create", branch}
	if newOnly {
		args = append(args, "--new-only")
	}
	if from != "" {
		args = append(args, "--from", from)
	}
	if repository != "" {
		args = append(args, "--repo", repository)
	}
	// The path goes to a file rather than a pipe, so the shell can finish even
	// if this client exits first.
	stdout, err := os.CreateTemp("", "st-create-*.path")
	if err != nil {
		return "", err
	}
	defer os.Remove(stdout.Name())
	defer stdout.Close()
	cmd := shellCommand(ctx, entry, args, directory, stdout, stderr)
	runErr := cmd.Run()
	if errors.Is(runErr, exec.ErrWaitDelay) {
		runErr = nil
	}
	data, err := os.ReadFile(stdout.Name())
	if err != nil {
		return "", err
	}
	path := strings.TrimSuffix(string(data), "\n")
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
	cmd := shellCommand(ctx, entry, args, w.RepositoryPath, stderr, stderr)
	if err := cmd.Run(); !errors.Is(err, exec.ErrWaitDelay) {
		return err
	}
	return nil
}

// Hooks may leave background jobs (dev servers, watchers) holding our output
// pipes. Stop waiting for their output shortly after the shell itself exits.
const shellWaitDelay = 2 * time.Second

// shellCommand runs st in its own process group, so closing the outer terminal
// does not hang up a creation or removal that is already under way.
func shellCommand(ctx context.Context, entry string, args []string, dir string, stdout, stderr io.Writer) *exec.Cmd {
	cmd := exec.CommandContext(ctx, entry, args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = shellWaitDelay
	return cmd
}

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
	_, err := ensureBuffer(ctx, socket, meta, target, config, names, false)
	return err
}

// OpenConfiguredBuffer reports whether this visit is to a saved buffer.
// Only saved buffers need a restart check after acquiring the writable view.
func OpenConfiguredBuffer(ctx context.Context, socket string, meta rpc.Meta, target workspace.Workspace, config nativeconfig.Config, resume bool) (bool, error) {
	return ensureBuffer(ctx, socket, meta, target, config, config.TabOrder(), resume)
}

func ensureBuffer(ctx context.Context, socket string, meta rpc.Meta, target workspace.Workspace, config nativeconfig.Config, names []string, resume bool) (bool, error) {
	raw, _ := json.Marshal(core.InspectArgs{WorkspaceID: target.ID})
	out, err := rpc.Call(ctx, socket, "buffer.inspect", raw, meta)
	if err != nil {
		return false, err
	}
	var saved core.Buffers
	if err = json.Unmarshal(out, &saved); err != nil {
		return false, err
	}
	if slices.ContainsFunc(saved.Buffers, func(b core.SavedBuffer) bool { return b.Buffer.WorkspaceID == target.ID && b.Revision > 0 }) {
		return true, nil
	}
	var agent string
	if resume {
		agent = config.ResumeAgent()
		if agent == "" {
			return false, fmt.Errorf("no agent tab has resume_argv; configure one or open without --resume")
		}
	}
	// A program that is not installed must not block the others: open what can
	// start and report the rest, like a tab that fails to launch.
	open := core.BufferOpen{WorkspaceID: target.ID}
	skipped := []string{}
	for _, name := range names {
		resolve := config.Resolve
		if name == agent {
			resolve = config.ResolveResume
		}
		definition, err := resolve(name, target.ID, target.Path)
		if err != nil {
			skipped = append(skipped, name+": "+err.Error())
			continue
		}
		open.Tabs = append(open.Tabs, core.OpenTab{Name: name, Definition: definition})
	}
	if len(open.Tabs) == 0 {
		return false, fmt.Errorf("no configured program can start: %s", strings.Join(skipped, "; "))
	}
	raw, _ = json.Marshal(open)
	_, err = rpc.Call(ctx, socket, "buffer.open", raw, meta)
	if len(skipped) == 0 || (err != nil && !IsPartialOpen(err)) {
		return false, err
	}
	message := "not started: " + strings.Join(skipped, "; ")
	if err != nil {
		message = err.Error() + "; " + strings.Join(skipped, "; ")
	}
	return false, &command.Error{Code: core.PartialOpen, Message: message + "; start them with Option-v"}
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
func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if len(line) > 160 {
		line = line[:160]
	}
	return line
}

// shellLog holds setup or removal output in a file the shell writes directly:
// unlike a pipe, it stays writable if the client detaches mid-command.
type shellLog struct{ file *os.File }

func newShellLog() (*shellLog, error) {
	f, err := os.CreateTemp("", "st-native-*.log")
	if err != nil {
		return nil, err
	}
	return &shellLog{file: f}, nil
}
func (l *shellLog) last() string {
	data, _ := os.ReadFile(l.file.Name())
	return lastLine(string(data))
}

// fail describes a failure and keeps the full log for the user to read.
func (l *shellLog) fail(prefix string) string {
	l.file.Close()
	if line := l.last(); line != "" {
		return prefix + ": " + line + " (full output: " + l.file.Name() + ")"
	}
	return prefix + " (full output: " + l.file.Name() + ")"
}
func (l *shellLog) discard() {
	l.file.Close()
	os.Remove(l.file.Name())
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

// shellTask runs creation: the shell command is not killed if the
// client detaches or its terminal closes, and detach asks for confirmation.
func (u *workspaceUI) shellTask(message string, task func() (core.NativeSession, error), then func(error)) {
	u.background(message, task, then)
	if u.pending {
		u.longTask, u.detachAnyway = strings.TrimSuffix(message, "…"), false
	}
}

// A config change must never stop or replace a loaded host. Compare the
// desired reservation too, since a namespace can have a lower memory budget.
func (u *workspaceUI) hostLimitNotice() string {
	if u.hostDir == "" {
		return ""
	}
	limit := int(u.config.Host.MaxTerminals)
	if !slices.Contains(u.data.Host.Capabilities, "host-capacity-v1") {
		if limit != 0 {
			return "This terminal host predates max_terminals. Restart it to apply the limit"
		}
		return ""
	}
	ctx, cancel := context.WithTimeout(u.ctx, 250*time.Millisecond)
	defer cancel()
	response, err := terminal.Call(ctx, u.hostDir, terminal.Request{Op: "capacity", Epoch: u.data.Host.Epoch})
	if err != nil || response.Capacity == nil {
		return "Could not read the running terminal limit. max_terminals applies when the terminal host next starts"
	}
	desired, err := terminal.StartupCapacity(u.hostDir, limit)
	if err != nil {
		return "Cannot read saved host capacity. Live host unchanged"
	}
	live := response.Capacity
	if desired.Terminals != live.Terminals || desired.MemoryMiB != live.MemoryMiB {
		if desired.Terminals == live.Terminals {
			return "Host restart required to apply the terminal memory reservation"
		}
		source := "config asks for"
		if limit == 0 {
			source = "saved limit is"
		}
		return fmt.Sprintf("Terminal limit stays at %d until the terminal host restarts (%s %d)", live.Terminals, source, desired.Terminals)
	}
	return ""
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
			if notice := u.hostLimitNotice(); notice != "" {
				u.message = notice + " · config reloaded"
			}
			u.reconcile()
			return
		}
	}
	u.message = "Config not applied (last good kept): " + err.Error()
}

func initialPaneID(tabID string) string {
	if index, ok := strings.CutPrefix(tabID, "tab_open_"); ok {
		return "pane_open_" + index
	}
	return ""
}

// recipeFor maps a terminal to the config program that started it. Core records
// this for opens and fresh splits; older buffers fall back to their open tabs.
func (u *workspaceUI) recipeFor(terminalID string) string {
	if name := u.data.Recipes[terminalID]; name != "" {
		if _, ok := u.config.Programs[name]; ok {
			return name
		}
		return ""
	}
	b := u.saved()
	if b == nil {
		return ""
	}
	for _, tab := range b.Buffer.Tabs {
		pane := initialPaneID(tab.ID)
		if pane == "" {
			continue
		}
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

func (u *workspaceUI) isAgentTerminal(id string) bool {
	if recipe, ok := u.config.Programs[u.recipeFor(id)]; ok {
		return recipe.Role == "agent"
	}
	switch u.programLabel(id) {
	case "Codex", "Claude", "OpenCode":
		return true
	}
	return false
}

func (u *workspaceUI) restartMenu() {
	terminalID := ""
	for _, n := range u.currentTab().Nodes {
		if n.ID == u.focus && n.Kind == "pane" {
			terminalID = n.TerminalID
		}
	}
	// A borrowed pane is restarted in its owning worktree, not the one showing it.
	generation, state, owner := int64(0), "", ""
	for _, i := range u.data.Host.Terminals {
		if i.TerminalID == terminalID {
			generation, state, owner = i.Generation, i.State, i.WorkspaceID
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
	w, ok := u.workspaces[owner]
	restart := func(resume, recipe bool, name string) func() {
		return func() {
			args := core.TerminalActionArgs{WorkspaceID: owner, RequestID: requestID()}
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
				definition, err := resolve(name, owner, w.Path)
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
			items = append(items, menuItem{label: "Restart " + name + " using its resume command", run: restart(true, true, name)})
		}
		items = append(items, menuItem{label: "Restart " + name + " fresh (current recipe)", run: restart(false, true, name)})
	}
	items = append(items, menuItem{label: "Restart the previous command unchanged", run: restart(false, false, "")})
	u.menu = &picker{title: "Restart stopped program (" + state + ")", items: items}
}

type createAnswers struct {
	repo, repoLabel, branch, base string
	tabs                          []string
	tabsSet                       bool
}

func (u *workspaceUI) startCreate() {
	if u.creating != nil {
		u.message = "A worktree is already being created"
		return
	}
	if u.readOnly || u.view == nil {
		u.message = "Writable view required"
		return
	}
	if u.createRecovery != nil {
		u.menu, u.createRecovery, u.message = u.createRecovery, nil, ""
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
	labels := map[string]int{}
	for _, r := range repos {
		labels[r.label]++
	}
	for i, r := range repos {
		if r.path == current {
			selected = i
		}
		meta := ""
		if labels[r.label] > 1 {
			meta = filepath.Dir(r.path)
		}
		items = append(items, menuItem{label: r.label, meta: meta, detail: r.path, search: r.path, run: func() {
			u.create.repo, u.create.repoLabel = r.path, r.label
			u.createBranch()
		}})
	}
	u.menu = &picker{title: "Choose repository", step: "1/5", items: items, selected: selected}
}

func (u *workspaceUI) createBranch() {
	p := &picker{title: "Name the branch", step: "2/5", summary: []string{u.create.repoLabel}, query: u.create.branch, back: u.createRoot}
	p.free = func(text string) {
		text = strings.TrimSpace(text)
		u.create.branch = text
		if text == "" || strings.ContainsAny(text, " \t") || strings.HasPrefix(text, "-") {
			p.notice = "Enter a branch name without spaces or a leading dash"
			u.menu = p
			return
		}
		for _, w := range u.workspaces {
			if w.RepositoryPath == u.create.repo && w.Branch == text && w.State == "available" {
				p.notice = "Branch already open · use another"
				u.menu = p
				return
			}
		}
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
	p := &picker{title: "Choose a base", step: "3/5", summary: []string{u.create.branch}, items: items, back: u.createBranch}
	// Coming back keeps the earlier answer: select its row, or refill typed text.
	if index := slices.IndexFunc(items, func(i menuItem) bool { return i.label == u.create.base }); u.create.base != "" && index > 0 {
		p.selected = index
	} else if u.create.base != "" {
		p.query = u.create.base
	}
	p.free = func(text string) { u.create.base = strings.TrimSpace(text); u.createTabs() }
	u.menu = p
}

func (u *workspaceUI) createTabs() { u.createTabsAt(-1) }

// createTabsAt redraws the tab step with the cursor on row selected (-1 means
// "Continue"), so toggling a tab keeps the cursor where it was.
func (u *workspaceUI) createTabsAt(selected int) {
	items := []menuItem{}
	for row, name := range u.config.TabOrder() {
		row, name := row, name
		mark := "[ ]"
		if slices.Contains(u.create.tabs, name) {
			mark = "[x]"
		}
		items = append(items, menuItem{label: mark + " " + u.configuredProgramLabel(name), run: func() {
			if slices.Contains(u.create.tabs, name) {
				u.create.tabs = slices.DeleteFunc(u.create.tabs, func(t string) bool { return t == name })
			} else {
				u.create.tabs = append(u.create.tabs, name)
				order := u.config.TabOrder()
				slices.SortFunc(u.create.tabs, func(a, b string) int { return slices.Index(order, a) - slices.Index(order, b) })
			}
			u.createTabsAt(row)
		}})
	}
	items = append(items, menuItem{label: "Continue to review", run: func() {
		if len(u.create.tabs) == 0 {
			u.createTabs()
			u.menu.notice = "Choose at least one starting tab"
			return
		}
		u.createReview()
	}})
	if selected < 0 || selected >= len(items) {
		selected = len(items) - 1
	}
	u.menu = &picker{title: "Choose starting tabs", step: "4/5", items: items, selected: selected, back: u.createBase, choicesOnly: true}
}

func (u *workspaceUI) createReview() {
	base := u.create.base
	if base == "" {
		base = "repository default"
	}
	tabs := make([]string, 0, len(u.create.tabs))
	for _, name := range u.create.tabs {
		tabs = append(tabs, u.configuredProgramLabel(name))
	}
	u.menu = &picker{title: "Review new worktree", step: "5/5", back: u.createTabs, choicesOnly: true, summary: []string{
		"Branch      " + u.create.branch,
		"Repository  " + u.create.repo,
		"Base        " + base,
		"Tabs        " + strings.Join(tabs, ", "),
	}, items: []menuItem{
		{label: "Create and open", run: u.runCreate},
		{label: "Cancel", run: func() { u.create = nil }},
	}}
}

// The event loop owns the progress fields. The worker receives a frozen
// recipe and writes its result before queuing the final session refresh.
type creation struct {
	answers       createAnswers
	config        nativeconfig.Config
	started       time.Time
	opening, stay bool

	path, output, partial string
	created               workspace.Workspace
}

func (u *workspaceUI) settingUp(w workspace.Workspace) bool {
	return u.creating != nil && w.RepositoryPath == u.creating.answers.repo && w.Branch == u.creating.answers.branch
}

func (u *workspaceUI) runCreate() {
	u.launchCreation(&creation{answers: *u.create, config: u.config})
}

func (u *workspaceUI) launchCreation(job *creation) {
	if u.pending || u.creating != nil {
		u.message = "Wait for the pending operation"
		return
	}
	job.started, job.stay, job.opening = time.Now(), false, job.path != ""
	u.creating, u.message, u.detachAnyway = job, "", false
	// Keep a recorded create/open pair ordered with respect to other steps.
	recording := u.recording != nil
	u.pending = recording
	ctx, socket, requests, replies := u.ctx, u.socket, u.requests, u.replies
	go func() {
		err := job.prepare(ctx, socket, replies)
		// Only the final inventory read shares the ordered control queue.
		// Applying a snapshot from this worker could undo a newer pane edit.
		select {
		case requests <- func() workspaceReply {
			r := workspaceReply{err: err, mutation: recording, quiet: recording}
			if err == nil {
				r.data, r.err = readNativeSession(ctx, socket)
			}
			r.then = func(err error) { u.finishCreation(job, err) }
			return r
		}:
		case <-ctx.Done():
		}
	}()
}

func (job *creation) prepare(ctx context.Context, socket string, replies chan<- workspaceReply) error {
	a := job.answers
	// Once the shell has reported a path, retries can only open that tree.
	if job.path == "" {
		log, err := newShellLog()
		if err != nil {
			job.output = "Cannot record setup output: " + err.Error()
			return err
		}
		job.path, err = CreateNewWorktree(context.WithoutCancel(ctx), a.repo, a.branch, a.base, a.repo, log.file)
		if err != nil {
			label := "Not created"
			if errors.Is(err, ErrSetupFailed) {
				label = "Setup log"
			}
			job.output = log.fail(label)
			return err
		}
		log.discard()
		select {
		case replies <- workspaceReply{createOpening: true}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	w, err := inspectAt(ctx, socket, job.path)
	if err != nil {
		return err
	}
	job.created, job.partial = w, ""
	err = EnsureBuffer(ctx, socket, rpc.Meta{Directory: job.path}, w, job.config, a.tabs)
	if IsPartialOpen(err) {
		job.partial = err.Error()
		return nil
	}
	return err
}

func (u *workspaceUI) finishCreation(job *creation, err error) {
	u.creating, u.detachAnyway = nil, false
	if err != nil && u.recording != nil {
		u.stopRecording()
	}
	if job.path == "" {
		// Nothing was created. Keep the draft for another attempt.
		u.message = job.output
		return
	}
	u.create = nil
	stay := job.stay || u.pending || u.menu != nil || u.copy != nil || u.draft != nil
	if err != nil {
		u.offerOpen(job, err, stay)
		return
	}
	answers, w := job.answers, job.created
	u.workspaces[w.ID] = w
	if stay {
		u.showWorktreeNotice("Ready · " + w.Label + " · " + u.keyHint("buffer.pick") + " Switch")
	} else {
		u.recordInhibit = true
		u.switchBuffer(w.ID, false)
		u.recordInhibit = false
		u.showWorktreeNotice("Opened " + w.Label)
	}
	result := workflow.TreeResult{WorkspaceID: w.ID, Path: w.Path}
	u.recordAction("workspace.create", workflow.CreateArgs{Repository: answers.repo, Branch: answers.branch, Base: answers.base}, result)
	u.recordAction("workspace.open", workflow.OpenArgs{WorkspaceID: w.ID, Tabs: slices.Clone(answers.tabs)}, result)
	// Replay of workspace.open always focuses the new buffer. If a picker or
	// edit kept us here, subsequent steps must still target this workspace.
	if stay && u.recording != nil && u.workspace != "" && u.workspace != w.ID {
		u.recordAction("workspace.focus", workflow.WorkspaceArgs{WorkspaceID: u.workspace}, workflow.TreeResult{WorkspaceID: u.workspace})
	}
	if job.partial != "" {
		if stay {
			u.message += " · " + job.partial
		} else {
			u.message = job.partial
		}
	}
}

// Don't replace an active picker or intercept terminal input with a prompt
// after the user has moved on. Keep the same choices available through M-r.
func (u *workspaceUI) offerOpen(job *creation, err error, stay bool) {
	title, action, detail := "Could not open worktree", "Retry open", err.Error()
	if errors.Is(err, ErrSetupFailed) {
		title, action, detail = "Worktree setup failed", "Open worktree", job.output
	}
	menu := &picker{title: title, choicesOnly: true, summary: []string{job.path, detail}, items: []menuItem{
		{label: action, run: func() { u.launchCreation(job) }},
		{label: "Leave closed", run: func() {}},
	}}
	if stay {
		u.createRecovery = menu
		u.message = title + " · " + u.keyHint("buffer.new") + " review · " + job.answers.branch
	} else {
		u.menu, u.message = menu, ""
	}
}

func (u *workspaceUI) startRemove() {
	w, ok := u.workspaces[u.workspace]
	saved := u.saved()
	switch {
	case u.checkingRemoval || u.removingID != "":
		u.message = "A removal is already in progress"
		return
	case u.readOnly || u.view == nil:
		u.message = "Writable view required"
		return
	case saved == nil:
		u.message = "Buffer is not saved"
		return
	case ok && w.State == "missing":
		u.forgetLayout(w, saved.Revision)
		return
	case !ok || w.Branch == "" || w.Detached:
		u.message = "Only a branch worktree can be removed here"
		return
	case w.Path == w.RepositoryPath || w.Kind == "main":
		u.message = "The main checkout cannot be removed"
		return
	}
	if loanInvolves(u.data, w.ID) {
		u.message = "Return borrowed or lent terminals (M-u) before removing this worktree"
		return
	}
	var confirmed []terminal.Target
	var dirty bool
	ctx, socket := u.ctx, u.socket
	check, err := newShellLog()
	if err != nil {
		u.message = "Cannot record removal output: " + err.Error()
		return
	}
	// Checking is read-only. Allow input and navigation while it runs, and
	// discard the confirmation if the user has already moved on.
	epoch := u.viewEpoch
	inspect := func() (core.NativeSession, error) {
		checkErr := RemoveWorktree(ctx, w, false, true, check.file)
		var exit *exec.ExitError
		if checkErr != nil && (!errors.As(checkErr, &exit) || exit.ExitCode() != 3) {
			return core.NativeSession{}, checkErr
		}
		dirty = checkErr != nil
		var err error
		confirmed, err = activeTargets(ctx, socket, w.ID)
		if err != nil {
			return core.NativeSession{}, err
		}
		return readNativeSession(ctx, socket)
	}
	confirm := func(err error) {
		u.checkingRemoval = false
		u.removalStatus = ""
		if u.workspace != w.ID || u.viewEpoch != epoch || u.view == nil || u.pending || u.menu != nil || u.draft != nil || u.copy != nil || u.workflowRun != nil {
			check.discard()
			return
		}
		if err != nil {
			reason := "Cannot remove " + w.Branch
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				reason += ": " + err.Error()
			}
			u.message = check.fail(reason)
			return
		}
		reason := check.last()
		check.discard()
		programs := "No running programs"
		running := []string{}
		for _, target := range confirmed {
			label := u.programLabel(target.TerminalID)
			if label == "" {
				label = target.TerminalID
			}
			running = append(running, label)
		}
		if len(running) > 0 {
			programs = "Stops " + strings.Join(running, ", ")
		}
		title := "Remove " + w.Label + "?"
		summary := []string{programs, "Deletes the checkout. The branch is deleted only if merged."}
		var accept menuItem
		if !dirty {
			accept = menuItem{label: "Confirm removal", danger: true, run: func() { u.beginRemoval(w, false, confirmed) }}
		} else {
			summary = append([]string{"Uncommitted or unpushed work will be lost."}, summary...)
			accept = menuItem{label: "Force remove… (type the branch name)", detail: reason, danger: true, run: func() {
				p := &picker{title: "Type " + w.Branch + " to force-remove", summary: []string{"Unsaved work will be lost.", w.Branch}}
				p.free = func(text string) {
					if text != w.Branch {
						u.message = "Name did not match; nothing was removed"
						return
					}
					u.beginRemoval(w, true, confirmed)
				}
				u.menu = p
			}}
		}
		u.menu = confirmation(title, summary, nil, accept)
	}
	select {
	case u.requests <- func() workspaceReply {
		d, err := inspect()
		return workspaceReply{data: d, err: err, then: confirm}
	}:
		u.checkingRemoval = true
		u.removalStarted = time.Now()
		u.removalStatus = "Checking " + w.Branch + " for unsaved work…"
		u.message = ""
	default:
		check.discard()
		u.message = "Control request pending; try again"
	}
}

// beginRemoval reserves only the confirmed worktree. All UI state is owned by
// the event loop. The worker posts progress and queues a fresh session read
// behind any concurrent edits instead of applying an older session snapshot.
func (u *workspaceUI) beginRemoval(w workspace.Workspace, force bool, confirmed []terminal.Target) {
	if u.removingID != "" || u.workspace != w.ID || u.readOnly || u.view == nil || u.pending {
		u.message = "Removal did not start: another operation is running or the view changed. Try again"
		return
	}
	log, err := newShellLog()
	if err != nil {
		u.message = "Cannot record removal output: " + err.Error()
		return
	}
	u.removalStarted = time.Now()
	u.removingID, u.removalStatus = w.ID, "Rechecking "+w.Branch+"…"
	u.message, u.detachAnyway = "", false
	for _, e := range u.recentEntries() {
		if !e.Unopened && e.State == "available" {
			u.switchBuffer(e.ID, false)
			break
		}
	}
	if u.workspace == w.ID {
		u.reconcile()
	}
	ctx, socket, replies, requests := u.ctx, u.socket, u.replies, u.requests
	go func() {
		progress := func(status string) {
			select {
			case replies <- workspaceReply{removalProgress: status}:
			case <-ctx.Done():
			}
		}
		removed, err := removeNative(ctx, socket, w, force, log.file, confirmed, progress)
		success := err == nil
		message := "Removed " + w.Label
		switch {
		case err == nil:
			log.discard()
		case removed:
			message = log.fail(message + " · layout cleanup failed")
		default:
			message = log.fail("Could not remove " + w.Branch + ": " + err.Error())
		}
		select {
		case requests <- func() workspaceReply {
			data, refreshErr := readNativeSession(ctx, socket)
			return workspaceReply{data: data, err: refreshErr, then: func(err error) {
				u.removingID, u.removalStatus, u.detachAnyway = "", "", false
				if old, ok := u.workspaces[w.ID]; ok && removed {
					old.State = "missing"
					u.workspaces[w.ID] = old
				}
				if err != nil {
					message += " · refresh failed: " + err.Error()
				}
				if u.workspace == w.ID {
					u.reconcile()
				}
				if success && err == nil {
					u.showWorktreeNotice(message)
				} else {
					u.message = message
				}
			}}
		}:
		case <-ctx.Done():
		}
	}()
}

func loanInvolves(data core.NativeSession, workspaceID string) bool {
	for _, b := range data.Buffers.Buffers {
		for _, loan := range b.Buffer.Loans {
			if loan.Source.WorkspaceID == workspaceID || loan.Destination.WorkspaceID == workspaceID {
				return true
			}
		}
	}
	return false
}

// forgetLayout clears the saved layout of a worktree that no longer exists,
// for example after a removal outside native mode or an interrupted one.
func (u *workspaceUI) forgetLayout(w workspace.Workspace, revision int64) {
	ctx, socket := u.ctx, u.socket
	summary := []string{w.Label, "Releases stopped programs."}
	u.menu = confirmation("Worktree no longer exists", summary, nil, menuItem{label: "Forget saved layout", danger: true, run: func() {
		u.background("Forgetting "+w.Label+"…", func() (core.NativeSession, error) {
			raw, _ := json.Marshal(core.BufferClose{WorkspaceID: w.ID, ExpectedRevision: revision})
			if _, err := rpc.Call(ctx, socket, "buffer.close", raw, rpc.Meta{Directory: w.RepositoryPath}); err != nil {
				return core.NativeSession{}, err
			}
			return readNativeSession(ctx, socket)
		}, func(err error) {
			if err == nil {
				u.message = "Forgot " + w.Label
				if entries := u.bufferEntries(); len(entries) > 0 {
					u.selectBuffer(entries[0].ID)
				}
			}
		})
	}})
}

// removeNative settles programs before Git work. It re-runs the guards and
// re-reads programs immediately before stopping anything, so work written while
// the confirmation was open cannot cost a conversation; then it stops, waits,
// runs the guarded shell removal, and forgets the buffer at its current revision.
// The bool reports whether Git removal succeeded even if layout cleanup failed.
func removeNative(ctx context.Context, socket string, w workspace.Workspace, force bool, output *os.File, confirmed []terminal.Target, progress func(string)) (bool, error) {
	if err := RemoveWorktree(ctx, w, force, true, output); err != nil {
		fmt.Fprintln(output, "removal guards refused before any program was stopped")
		return false, err
	}
	session, err := readNativeSession(ctx, socket)
	if err != nil {
		return false, err
	}
	if loanInvolves(session, w.ID) {
		fmt.Fprintln(output, "a terminal was borrowed or lent meanwhile; return it first")
		return false, errors.New("loan active")
	}
	current, err := activeTargets(ctx, socket, w.ID)
	if err != nil {
		return false, err
	}
	if !slices.Equal(current, confirmed) {
		fmt.Fprintln(output, "running programs changed; reopen removal to confirm the current programs")
		return false, errors.New("running programs changed; nothing was stopped")
	}
	for i, target := range confirmed {
		progress(fmt.Sprintf("Stopping programs for %s (%d/%d)…", w.Branch, i+1, len(confirmed)))
		raw, _ := json.Marshal(core.TerminalActionArgs{WorkspaceID: w.ID, RequestID: requestID(), Target: target})
		if _, err := rpc.Call(ctx, socket, "terminal.stop", raw, rpc.Meta{}); err != nil {
			fmt.Fprintf(output, "could not stop a program: %v\n", err)
			return false, err
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		session, err = readNativeSession(ctx, socket)
		if err != nil {
			return false, err
		}
		remaining, err := activeTargets(ctx, socket, w.ID)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(remaining, func(t terminal.Target) bool { return !slices.Contains(confirmed, t) }) {
			return false, errors.New("a new program started; nothing was removed, confirm removal again")
		}
		if len(remaining) == 0 {
			break
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(output, "a program did not exit; force stop it (M-o) and try again")
			return false, errors.New("program still running")
		}
		time.Sleep(100 * time.Millisecond)
	}
	progress("Removing " + w.Branch + "…")
	if err := RemoveWorktree(context.WithoutCancel(ctx), w, force, false, output); err != nil {
		return false, err
	}
	progress("Cleaning up " + w.Branch + "…")
	revision := int64(0)
	for _, b := range session.Buffers.Buffers {
		if b.Buffer.WorkspaceID == w.ID {
			revision = b.Revision
		}
	}
	raw, _ := json.Marshal(core.BufferClose{WorkspaceID: w.ID, ExpectedRevision: revision})
	if _, err := rpc.Call(ctx, socket, "buffer.close", raw, rpc.Meta{Directory: w.RepositoryPath}); err != nil {
		fmt.Fprintf(output, "worktree removed; its layout was kept (remove it again to forget it): %v\n", err)
		return true, err
	}
	return true, nil
}

func activeTargets(ctx context.Context, socket, workspaceID string) ([]terminal.Target, error) {
	raw, err := rpc.Call(ctx, socket, "terminal.active", json.RawMessage(`{}`), rpc.Meta{})
	if err != nil {
		return nil, err
	}
	var active core.ActiveTerminals
	if err := json.Unmarshal(raw, &active); err != nil {
		return nil, err
	}
	targets := []terminal.Target{}
	for _, info := range active.Terminals {
		if info.WorkspaceID == workspaceID {
			targets = append(targets, terminal.Target{TerminalID: info.TerminalID, Generation: info.Generation})
		}
	}
	slices.SortFunc(targets, func(a, b terminal.Target) int { return strings.Compare(a.TerminalID, b.TerminalID) })
	return targets, nil
}
