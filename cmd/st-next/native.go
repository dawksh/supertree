package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/dawksh/supertree/internal/rpc"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/muxui"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/store"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workspace"
)

func nativeCommand(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] != "attach" {
		return nativeWorkspaceCommand(ctx, args, os.Stdout)
	}
	if len(args) == 0 || args[0] != "attach" {
		return &command.Error{Code: "invalid_arguments", Message: "usage: st native attach --state <host-dir> --terminal <id> --generation <n> [--read-only]; Option-q detaches"}
	}
	flags := flag.NewFlagSet("native attach", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dir := flags.String("state", "", "explicit native host namespace")
	id := flags.String("terminal", "", "existing native terminal ID")
	generation := flags.Int64("generation", 0, "explicit terminal generation")
	readOnly := flags.Bool("read-only", false, "view without owning input or geometry")
	if err := flags.Parse(args[1:]); err != nil {
		return &command.Error{Code: "invalid_arguments", Message: err.Error()}
	}
	if flags.NArg() != 0 || *dir == "" || *id == "" || *generation < 1 {
		return &command.Error{Code: "invalid_arguments", Message: "native attach requires --state, --terminal and --generation"}
	}
	return muxui.Attach(ctx, *dir, terminal.Target{TerminalID: *id, Generation: *generation}, *readOnly, os.Stdin, os.Stdout)
}

func nativeWorkspaceCommand(ctx context.Context, args []string, out io.Writer) error {
	bare := len(args) == 0
	if bare || strings.HasPrefix(args[0], "-") {
		args = append([]string{"open"}, args...)
	}
	action := args[0]
	if action == "agent" || action == "mcp" {
		return nativeAgentCommand(ctx, args, out)
	}
	offset := 1
	if action == "daemon" {
		if len(args) < 2 {
			return fmt.Errorf("native daemon requires start, serve, status or stop")
		}
		action = args[1]
		offset = 2
	}
	branch := ""
	if (action == "new" || action == "config") && len(args) > offset && !strings.HasPrefix(args[offset], "-") {
		branch = args[offset]
		offset++
	}
	flags := flag.NewFlagSet("native", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	root := flags.String("native-state", "", "separate private native control root")
	options, err := environment()
	if err != nil {
		return err
	}
	flags.StringVar(&options.WorktreeRoot, "worktree-root", options.WorktreeRoot, "Git worktree search root")
	flags.StringVar(&options.Directory, "directory", options.Directory, "repository checkout")
	flags.Bool("json", true, "structured output")
	wid := flags.String("workspace", "", "existing native buffer ID")
	tab := flags.String("tab", "", "existing tab ID")
	readOnly := flags.Bool("read-only", false, "view without claiming input")
	last := flags.Bool("last", false, "open the most recent available worktree")
	resume := flags.Bool("resume", false, "resume the configured agent on first open")
	takeover := flags.Bool("takeover", false, "explicitly disconnect this buffer's other writer without stopping programs")
	config := flags.String("native-config", "", "trusted user TOML recipes")
	method := flags.String("method", "", "typed native command; arguments are read from stdin")
	from := flags.String("from", "", "base for a new branch")
	repository := flags.String("repo", "", "repository for a new worktree")
	write := flags.Bool("write", false, "write the imported config if none exists")
	checkRemoval := flags.Bool("check-removal", false, "installation inventory: refuse live or uncertain native namespaces")
	if err = flags.Parse(args[offset:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("native takes no positional arguments")
	}
	if *resume && (action != "open" || *readOnly) {
		return fmt.Errorf("--resume requires a writable native open")
	}
	if *last && (action != "open" || *wid != "") {
		return fmt.Errorf("--last requires native open without --workspace")
	}
	if *checkRemoval && action != "installation" {
		return fmt.Errorf("--check-removal requires native installation")
	}
	if *takeover && (*readOnly || (action != "open" && action != "workspace")) {
		return fmt.Errorf("--takeover requires a writable native open or workspace attachment")
	}
	legacyState := options.StateDir
	if *root == "" {
		*root = nativeStateRoot(options.StateDir)
	}
	options.StateDir, err = filepath.Abs(*root)
	if err != nil {
		return err
	}
	if action == "open" || action == "new" || action == "import" || action == "start" || action == "serve" || action == "workspace" || action == "invoke" {
		if err := rememberNativeRoot(legacyState, options.StateDir); err != nil {
			return err
		}
	}
	options.Directory, err = filepath.Abs(options.Directory)
	if err != nil {
		return err
	}
	options.WorktreeRoot, err = filepath.Abs(options.WorktreeRoot)
	if err != nil {
		return err
	}
	options.TmuxSocket = ""
	if *config != "" {
		options.NativeConfig, err = filepath.Abs(*config)
		if err != nil {
			return err
		}
	}
	switch action {
	case "installation":
		return nativeInstallation(ctx, legacyState, options.StateDir, *checkRemoval, out)
	case "config":
		return nativeConfigCommand(ctx, branch, *config, *write, out)
	case "guard":
		registered, err := readNativeRoots(legacyState)
		if err != nil {
			return fmt.Errorf("native guard: cannot read registered hosts: %w", err)
		}
		roots := append([]string{options.StateDir}, registered...)
		for _, r := range roots {
			if err := nativeGuard(ctx, r, options.Directory, out); err != nil {
				return err
			}
		}
		return nil
	}
	socket := rpc.SocketPath(options.StateDir)
	if action == "serve" {
		if err = rpc.CheckAssembly(options.StateDir, true, true); err != nil {
			return err
		}
		var ready func()
		if os.Getenv("ST_NEXT_STARTUP_LOCK") == "1" {
			os.Unsetenv("ST_NEXT_STARTUP_LOCK")
			unix.CloseOnExec(3)
			lock := os.NewFile(3, "startup.lock")
			defer lock.Close()
			ready = func() { lock.Close() }
		}
		return rpc.ServeNativeReady(ctx, options, socket, os.Stderr, ready)
	}
	if action == "new" && branch == "" {
		return fmt.Errorf("usage: st native new <branch> [--from <base>] [--repo <path>]")
	}
	starts := action == "import" || action == "start" || action == "open" || action == "new"
	if err = rpc.CheckAssembly(options.StateDir, true, starts); err != nil {
		return err
	}
	if starts {
		status, err := startDaemonMode(ctx, options, socket, true)
		if err != nil {
			return err
		}
		if action == "start" {
			return json.NewEncoder(out).Encode(status)
		}
	}
	status, err := daemonStatus(ctx, options, socket)
	if err != nil {
		return err
	}
	if status.Running && !slices.Contains(status.Capabilities, "native-workspace-metadata") {
		return fmt.Errorf("state is served by a legacy daemon; select a separate native state root")
	}
	if action == "open" || action == "workspace" || action == "new" || action == "import" {
		if err = rpc.CheckNativeClient(status); err != nil {
			return err
		}
	}
	switch action {
	case "status":
		return json.NewEncoder(out).Encode(status)
	case "stop":
		if status.Running {
			if _, err = rpc.Call(ctx, socket, "daemon.stop", json.RawMessage(`{}`), clientMeta(options)); err != nil {
				return err
			}
			wait, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			for {
				running, err := rpc.Running(options.StateDir)
				if err != nil {
					return err
				}
				if !running {
					break
				}
				if err = pause(wait); err != nil {
					return err
				}
			}
		}
		return json.NewEncoder(out).Encode(map[string]bool{"stopped": true})
	case "import":
		return importNativeTrees(ctx, options, legacyState, socket, out)
	case "open":
		if bare {
			seedNativeHistory(ctx, options, legacyState, socket)
		}
		return nativeOpen(ctx, options, socket, nativeOpenOptions{
			workspace: *wid, tab: *tab, config: *config, readOnly: *readOnly, takeover: *takeover, last: *last, resume: *resume, bare: bare,
		})
	case "new":
		directory, err := muxui.CreateWorktree(ctx, options.Directory, branch, *from, *repository, os.Stderr)
		if errors.Is(err, muxui.ErrSetupFailed) {
			return &command.Error{Code: "setup_failed", Message: "setup failed; the worktree is kept at " + directory + "; run st native open from that directory"}
		}
		if err != nil {
			return err
		}
		options.Directory = directory
		return nativeOpen(ctx, options, socket, nativeOpenOptions{tab: *tab, config: *config})
	case "workspace":
		if *wid == "" {
			return fmt.Errorf("native workspace requires --workspace")
		}
		return muxui.Workspace(ctx, socket, filepath.Join(options.StateDir, "native-host"), *wid, muxui.WorkspaceOptions{
			Tab: *tab, ReadOnly: *readOnly, Takeover: *takeover, Restore: true, ConfigPath: *config,
		}, os.Stdin, os.Stdout)
	case "invoke":
		explicitRoot := false
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "worktree-root" {
				explicitRoot = true
			}
		})
		if !explicitRoot {
			options.WorktreeRoot = status.WorktreeRoot
		}
		if *method == "" {
			return fmt.Errorf("native invoke requires --method; pass JSON on stdin")
		}
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, rpc.MaxFrame+1))
		if err != nil {
			return err
		}
		if len(raw) > rpc.MaxFrame {
			return fmt.Errorf("native arguments exceed frame bound")
		}
		result, err := rpc.Call(ctx, socket, *method, raw, clientMeta(options))
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(result)
	default:
		return fmt.Errorf("unknown native action %q", action)
	}
}

// nativeStateRoot sits beside the legacy state directory rather than inside
// it: uninstall removes ST_STATE, which would orphan a running native host.
func nativeStateRoot(legacyState string) string {
	if root := os.Getenv("ST_NATIVE_STATE"); root != "" {
		return root
	}
	return filepath.Clean(legacyState) + "-native"
}

type nativeOpenOptions struct {
	workspace, tab, config                 string
	readOnly, takeover, last, resume, bare bool
}

// Native opens and launch-capable grants use the same trusted config path.
// The host receives only the limit, never the recipe file or its contents.
func startNativeHost(ctx context.Context, dir, configPath string) (terminal.Status, nativeconfig.Config, error) {
	config, err := nativeconfig.Load(configPath)
	if err != nil {
		return terminal.Status{}, config, err
	}
	executable, err := os.Executable()
	if err != nil {
		return terminal.Status{}, config, err
	}
	host, err := terminal.StartHostWithLimit(ctx, dir, executable, int(config.Host.MaxTerminals))
	return host, config, err
}

// nativeOpen starts the host, starts the configured tabs the first time a
// worktree is opened, and attaches. Reopening never launches a second set.
func nativeOpen(ctx context.Context, options workspace.Options, socket string, open nativeOpenOptions) error {
	hostDir := filepath.Join(options.StateDir, "native-host")
	host, config, err := startNativeHost(ctx, hostDir, open.config)
	if err != nil {
		return err
	}
	capabilities := []string{"native-placement-v1", "native-view-v1", "screen-stream-v1", "single-writer-input-v1"}
	if open.takeover {
		capabilities = append(capabilities, "native-view-takeover-v1")
	}
	if err = terminal.RequireCapabilities(host, capabilities...); err != nil {
		return err
	}
	raw, err := rpc.Call(ctx, socket, "workspace.inspect", json.RawMessage(`{}`), clientMeta(options))
	if err != nil {
		return err
	}
	var snapshot workspace.Snapshot
	if err = json.Unmarshal(raw, &snapshot); err != nil {
		return err
	}
	id := open.workspace
	if open.last || open.bare {
		id = muxui.LastWorktree(options.StateDir, snapshot.Workspaces)
		if id == "" && open.last {
			return fmt.Errorf("no available recent worktree; run st native import or open a checkout first")
		}
	}
	target, ok := openTarget(snapshot.Workspaces, id, options.Directory)
	if !ok {
		return &command.Error{Code: "not_found", Message: "no known worktree contains " + options.Directory + "; run st native open inside a checkout or pass --workspace"}
	}
	var saved bool
	if !open.readOnly {
		// A partial open saved the tabs that started; attach so they stay
		// reachable, and leave the reason in the scrollback after detaching.
		if saved, err = ensureNativeBuffer(ctx, options, socket, target, config, open.resume); muxui.IsPartialOpen(err) {
			fmt.Fprintf(os.Stderr, "st native: %v\n", err)
		} else if err != nil {
			return err
		}
	}
	return muxui.Workspace(ctx, socket, hostDir, target.ID, muxui.WorkspaceOptions{
		Tab: open.tab, ConfigPath: open.config, ReadOnly: open.readOnly, Takeover: open.takeover,
		Restore: saved, LastSelection: open.bare || open.last,
	}, os.Stdin, os.Stdout)
}

func openTarget(workspaces []workspace.Workspace, id, directory string) (workspace.Workspace, bool) {
	directory = workspace.CanonicalPath(directory)
	var best workspace.Workspace
	for _, w := range workspaces {
		if id != "" {
			if w.ID == id {
				return w, true
			}
			continue
		}
		if w.State == "missing" || len(w.Path) <= len(best.Path) {
			continue
		}
		if directory == w.Path || strings.HasPrefix(directory, w.Path+string(filepath.Separator)) {
			best = w
		}
	}
	return best, best.ID != ""
}

func ensureNativeBuffer(ctx context.Context, options workspace.Options, socket string, target workspace.Workspace, config nativeconfig.Config, resume bool) (bool, error) {
	if !resume && config.ResumeAgent() != "" {
		resume = muxui.WasRecent(options.StateDir, target.ID)
	}
	return muxui.OpenConfiguredBuffer(ctx, socket, clientMeta(options), target, config, resume)
}

// nativeConfigCommand shows, initializes, or imports configuration.
func nativeConfigCommand(ctx context.Context, sub, configPath string, write bool, out io.Writer) error {
	switch sub {
	case "path":
		_, err := fmt.Fprintln(out, nativeconfig.Path(configPath))
		return err
	case "init":
		path := nativeconfig.Path(configPath)
		if err := nativeconfig.Init(path); err != nil {
			return err
		}
		_, err := fmt.Fprintln(out, path)
		return err
	case "", "show":
		config, err := nativeconfig.Load(configPath)
		if err != nil {
			return err
		}
		text, err := config.Effective()
		if err != nil {
			return err
		}
		_, err = io.WriteString(out, text)
		return err
	case "import":
		entry := os.Getenv("ST_ENTRYPOINT")
		if !filepath.IsAbs(entry) {
			return &command.Error{Code: "invalid_arguments", Message: "st native config import must be run through st"}
		}
		var stdout bytes.Buffer
		cmd := exec.CommandContext(ctx, entry, "_native-settings")
		cmd.Stdout, cmd.Stderr = &stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("read legacy settings: %w", err)
		}
		settings := map[string]string{}
		for _, pair := range strings.Split(stdout.String(), "\x00") {
			if key, value, ok := strings.Cut(pair, "="); ok {
				settings[key] = value
			}
		}
		text, err := nativeconfig.FromLegacy(settings)
		if err != nil {
			return err
		}
		if !write {
			_, err = io.WriteString(out, text)
			return err
		}
		path := nativeconfig.Path(configPath)
		if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return fmt.Errorf("native config not written: %w", err)
		}
		if _, err = io.WriteString(f, text); err != nil {
			f.Close()
			return err
		}
		if err = f.Close(); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "wrote %s\n", path)
		return err
	}
	return fmt.Errorf("usage: st native config [show|path|init|import [--write]]")
}

// nativeGuard lets legacy removal refuse while native programs still run in a
// worktree. It never starts a host. Only a host that is not listening counts
// as nothing running; a slow or broken one refuses, since a host that died
// took its programs with it but a hung one may not have.
func nativeGuard(ctx context.Context, root, directory string, out io.Writer) error {
	hostDir := filepath.Join(root, "native-host")
	if _, err := os.Stat(hostDir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	wait, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	active, err := terminal.Active(wait, hostDir)
	var coded *command.Error
	if errors.As(err, &coded) && coded.Code == "host_unavailable" {
		running, lockErr := terminal.Running(hostDir)
		if lockErr == nil && !running {
			return nil
		}
		return fmt.Errorf("native guard: cannot check a host that still owns its namespace; inspect it without replacing its programs")
	}
	if err != nil {
		return &command.Error{Code: "programs_unknown", Message: fmt.Sprintf("native guard: cannot check native programs in %s (%v); inspect it with st native, then retry", root, err)}
	}
	ids, err := store.WorkspaceIDsAt(wait, root, directory)
	if err != nil {
		return fmt.Errorf("native guard: cannot resolve worktree ownership: %w", err)
	}
	ids = append(ids, workspace.IDForPath(directory))
	count := 0
	for _, info := range active {
		if slices.Contains(ids, info.WorkspaceID) {
			count++
		}
	}
	if count == 0 {
		return nil
	}
	return &command.Error{Code: "programs_running", Message: fmt.Sprintf("native guard: %d native program(s) still run in this worktree; remove it from st native, or stop them there first", count)}
}

// Native roots chosen with --native-state or ST_NATIVE_STATE are remembered in
// the legacy state, so legacy removal can check every host in use.
func nativeRootsFile(legacyState string) string {
	return filepath.Join(legacyState, "native-roots")
}

func nativeRoots(legacyState string) []string {
	roots, _ := readNativeRoots(legacyState)
	return roots
}

func readNativeRoots(legacyState string) ([]string, error) {
	if err := nativeRegistryScope(legacyState); err != nil {
		return nil, err
	}
	f, err := os.Open(nativeRootsFile(legacyState))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 1<<20 {
		return nil, fmt.Errorf("native host registry exceeds 1 MiB; preserve it and inspect registered hosts")
	}
	roots := []string{}
	for _, line := range strings.Split(string(data), "\n") {
		if line != "" && !filepath.IsAbs(line) {
			return nil, fmt.Errorf("native host registry contains an invalid root")
		}
		if filepath.IsAbs(line) && !slices.Contains(roots, line) {
			roots = append(roots, line)
		}
	}
	return roots, nil
}

func rememberNativeRoot(legacyState, root string) error {
	if err := nativeRegistryScope(legacyState); err != nil {
		return err
	}
	if !filepath.IsAbs(root) || strings.ContainsAny(root, "\n\r") {
		return fmt.Errorf("native state root must be absolute and contain no line breaks")
	}
	if root == nativeStateRoot(legacyState) && os.Getenv("ST_NATIVE_STATE") == "" {
		return nil
	}
	path := nativeRootsFile(legacyState)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	fd, err := unix.Open(path+".lock", unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := unix.Flock(fd, unix.LOCK_EX); err != nil {
		return err
	}
	roots, err := readNativeRoots(legacyState)
	if err != nil {
		return err
	}
	if slices.Contains(roots, root) {
		return nil
	}
	roots = append(roots, root)
	data := []byte(strings.Join(roots, "\n") + "\n")
	if len(data) > 1<<20 {
		return fmt.Errorf("native host registry is full; inspect registered hosts before opening another root")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".native-roots-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func nativeRegistryScope(state string) error {
	if sandbox := os.Getenv("SUPERTREE_TEST_SANDBOX"); sandbox != "" {
		root := workspace.CanonicalPath(sandbox)
		rel, err := filepath.Rel(root, workspace.CanonicalPath(state))
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("native test registry must stay inside its isolated runner")
		}
	}
	return nil
}
