// Package workspace discovers existing Supertree state. Discovery never adopts,
// registers, prunes, renames, or launches anything.
package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/tmux"
)

type Options struct {
	StateDir     string
	WorktreeRoot string
	Directory    string
	TmuxSocket   string
	// Repositories supplies paths remembered by the daemon, without modifying
	// the legacy repository registry. Discover itself remains read-only.
	Repositories  []string
	ControlSocket string
	NativeConfig  string // Explicit, trusted user config for the native daemon.
}

type Workspace struct {
	ID             string   `json:"id"`
	RepositoryID   string   `json:"repository_id"`
	RepositoryPath string   `json:"repository_path"`
	Path           string   `json:"path"`
	Label          string   `json:"label"`
	Branch         string   `json:"branch"`
	HEAD           string   `json:"head"`
	Kind           string   `json:"kind"`
	State          string   `json:"state"`
	Managed        bool     `json:"managed"`
	Detached       bool     `json:"detached"`
	Locked         bool     `json:"locked"`
	Prunable       bool     `json:"prunable"`
	SessionIDs     []string `json:"session_ids"`
	IdentityKey    string   `json:"-"`
	RepositoryKey  string   `json:"-"`
}

type Warning struct {
	Code    string `json:"code"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

type Snapshot struct {
	SchemaVersion int            `json:"schema_version"`
	CapturedAt    string         `json:"captured_at"`
	StateDir      string         `json:"state_dir"`
	WorktreeRoot  string         `json:"worktree_root"`
	Workspaces    []Workspace    `json:"workspaces"`
	Sessions      []tmux.Session `json:"sessions"`
	TmuxStatus    string         `json:"tmux_status"`
	Warnings      []Warning      `json:"warnings"`
	Epoch         string         `json:"epoch,omitempty"`
	Sequence      int64          `json:"sequence"`
	Processes     []Process      `json:"processes"`
	Views         []View         `json:"views"`
	Tasks         []Task         `json:"tasks"`
	Contexts      []ContextItem  `json:"contexts"`
	Questions     []Question     `json:"questions"`
	Agents        []Agent        `json:"agents"`
}

// DiscoverGit includes registered repositories and the current checkout without
// consulting a terminal runtime. It never invokes tmux or fzf. IDs are canonical
// path candidates; store.Reconcile supplies the existing durable identity.
func DiscoverGit(ctx context.Context, o Options) (Snapshot, error) {
	snapshot := Snapshot{SchemaVersion: command.SchemaVersion, CapturedAt: time.Now().UTC().Format(time.RFC3339Nano),
		StateDir: canonical(o.StateDir), WorktreeRoot: canonical(o.WorktreeRoot),
		TmuxStatus: "disabled",
		Workspaces: []Workspace{}, Sessions: []tmux.Session{}, Warnings: []Warning{}, Processes: []Process{}, Views: []View{}, Tasks: []Task{}, Contexts: []ContextItem{}, Questions: []Question{}, Agents: []Agent{}}
	if _, err := exec.LookPath("git"); err != nil {
		return snapshot, &command.Error{Code: "dependency_missing", Message: "workspace discovery requires git on PATH"}
	}
	data, err := os.ReadFile(filepath.Join(o.StateDir, "repos"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return snapshot, fmt.Errorf("read repository registry: %w", err)
	}
	seenRepos := make(map[string]bool)
	seenPaths := make(map[string]bool)
	paths := append(strings.Split(string(data), "\n"), o.Repositories...)
	// Current directory discovery is ephemeral: it never updates the registry.
	paths = append(paths, o.Directory)
	for i, path := range paths {
		current := i == len(paths)-1
		if path == "" {
			continue
		}
		path = canonical(path)
		if seenPaths[path] {
			continue
		}
		if _, err := os.Stat(path); err != nil {
			if !current {
				snapshot.Warnings = append(snapshot.Warnings, Warning{"repository_unavailable", path, err.Error()})
			}
			continue
		}
		var stderr bytes.Buffer
		out, repoDir, err := readRegistration(ctx, path, &stderr)
		if ctx.Err() != nil {
			return snapshot, ctx.Err()
		}
		if err != nil {
			if current && strings.Contains(stderr.String(), "not a git repository") {
				continue
			}
			snapshot.Warnings = append(snapshot.Warnings, Warning{"repository_scan_failed", path, strings.TrimSpace(stderr.String()) + " (" + err.Error() + ")"})
			continue
		}
		trees, err := parseWorktrees(out)
		if err != nil {
			snapshot.Warnings = append(snapshot.Warnings, Warning{"repository_scan_failed", path, err.Error()})
			continue
		}
		repoPath := canonical(trees[0].path)
		if seenRepos[repoPath] {
			continue
		}
		if repoDir == "" {
			snapshot.Warnings = append(snapshot.Warnings, Warning{"repository_scan_failed", path, "cannot verify Git administrative directory"})
			continue
		}
		seenRepos[repoPath] = true
		for j, tree := range trees {
			tree.path = canonical(tree.path)
			seenPaths[tree.path] = true
			kind := "worktree"
			if j == 0 {
				kind = "main"
			}
			if tree.bare {
				kind = "bare"
			}
			// Git retains registrations after a checkout is removed externally.
			// Directory existence alone must not authorize execution at a reused
			// pathname, or let another checkout's .git file inherit this identity.
			identity := registeredGitDirectory(tree.path, repoDir, j == 0, tree.bare)
			state := "available"
			if info, err := os.Stat(tree.path); errors.Is(err, os.ErrNotExist) {
				state = "missing"
			} else if err != nil || !info.IsDir() || identity == "" {
				state = "unavailable"
			}
			branchLabel := tree.branch
			if tree.detached {
				branchLabel = "(detached)"
			}
			if tree.bare {
				branchLabel = "(bare)"
			}
			snapshot.Workspaces = append(snapshot.Workspaces, Workspace{
				ID: pathID("ws_", tree.path), RepositoryID: pathID("repo_", repoPath),
				RepositoryPath: repoPath, Path: tree.path, Label: filepath.Base(repoPath) + "/" + branchLabel,
				Branch: tree.branch, HEAD: tree.head, Kind: kind, State: state,
				Managed:  kind == "main" || (kind == "worktree" && contains(snapshot.WorktreeRoot, tree.path)),
				Detached: tree.detached, Locked: tree.locked, Prunable: tree.prunable, SessionIDs: []string{},
				IdentityKey: fileIdentity(identity), RepositoryKey: fileIdentity(repoDir),
			})
		}
	}
	sort.Slice(snapshot.Workspaces, func(i, j int) bool { return snapshot.Workspaces[i].Path < snapshot.Workspaces[j].Path })
	return snapshot, nil
}

// readRegistration overlaps two read-only Git probes within a single timeout.
// Ask the same checkout for both, since the main checkout's .git entry can
// have been replaced. Each launch still performs a fresh pair of checks.
func readRegistration(ctx context.Context, path string, stderr io.Writer) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var out bytes.Buffer
	list := exec.CommandContext(ctx, "git", "-C", path, "worktree", "list", "--porcelain", "-z")
	list.Stdout, list.Stderr = &out, stderr
	if err := list.Start(); err != nil {
		return nil, "", err
	}
	common, err := exec.CommandContext(ctx, "git", "-C", path, "rev-parse", "--git-common-dir").Output()
	if listErr := list.Wait(); listErr != nil {
		return nil, "", listErr
	}
	dir := strings.TrimSuffix(string(common), "\n")
	if err != nil || dir == "" {
		return out.Bytes(), "", nil
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(path, dir)
	}
	return out.Bytes(), canonical(dir), nil
}

// RegistrationMatches verifies a previously reconciled checkout without
// publishing a partial discovery snapshot. Git must still list this path and
// both administrative identities must match, including the linked backlink.
func RegistrationMatches(ctx context.Context, w Workspace) bool {
	if w.State != "available" || w.IdentityKey == "" || w.RepositoryKey == "" || canonical(w.Path) != w.Path {
		return false
	}
	out, repo, err := readRegistration(ctx, w.Path, nil)
	if err != nil || ctx.Err() != nil || fileIdentity(repo) != w.RepositoryKey {
		return false
	}
	trees, err := parseWorktrees(out)
	if err != nil || canonical(trees[0].path) != w.RepositoryPath {
		return false
	}
	for i, tree := range trees {
		if filepath.Clean(tree.path) != w.Path {
			continue
		}
		dir := registeredGitDirectory(w.Path, repo, i == 0, tree.bare)
		return fileIdentity(dir) == w.IdentityKey
	}
	return false
}

// registeredGitDirectory verifies the checkout side and administrative side of
// a linked registration. A copied/replaced .git file can point at a valid Git
// directory belonging to a different worktree, so its inode alone is not proof.
// DiscoverGit supplies the already-canonical repository directory. Resolve the
// checkout's current directory and backlink again to reject replaced aliases.
func registeredGitDirectory(path, repository string, main, bare bool) string {
	directory := gitDirectory(path, bare)
	if directory == "" || fileIdentity(directory) == "" {
		return ""
	}
	directory = canonical(directory)
	if main {
		if directory == repository {
			return directory
		}
		return ""
	}
	marker := filepath.Join(path, ".git")
	if info, err := os.Lstat(marker); err != nil || !info.Mode().IsRegular() || filepath.Dir(directory) != filepath.Join(repository, "worktrees") {
		return ""
	}
	readPath := func(name string) string {
		data, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil || len(data) == 0 {
			return ""
		}
		value := strings.TrimSuffix(string(data), "\n")
		if !filepath.IsAbs(value) {
			value = filepath.Join(directory, value)
		}
		return filepath.Clean(value)
	}
	common, backlink := readPath("commondir"), readPath("gitdir")
	if common == "" || backlink == "" || (common != repository && canonical(common) != repository) {
		return ""
	}
	// Resolve directory aliases without following a replaced .git symlink.
	backlink = filepath.Join(canonical(filepath.Dir(backlink)), filepath.Base(backlink))
	if backlink != marker {
		return ""
	}
	return directory
}

// Discover preserves legacy Git plus tmux observation. Native assembly selects
// DiscoverGit explicitly instead of treating missing tmux as a runtime fallback.
func Discover(ctx context.Context, o Options) (Snapshot, error) {
	snapshot, err := DiscoverGit(ctx, o)
	if err != nil {
		return snapshot, err
	}
	tmuxCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	snapshot.Sessions, snapshot.TmuxStatus, err = tmux.Inspect(tmuxCtx, o.TmuxSocket)
	cancel()
	if ctx.Err() != nil {
		return snapshot, ctx.Err()
	}
	if err != nil {
		snapshot.Warnings = append(snapshot.Warnings, Warning{"tmux_inspection_failed", o.TmuxSocket, err.Error()})
	}
	for _, session := range snapshot.Sessions {
		// Match the session's initial working directory, preferring the deepest
		// checkout. Session names and labels are display text, not identity.
		best := -1
		path := canonical(session.Path)
		for i, w := range snapshot.Workspaces {
			if contains(w.Path, path) && (best == -1 || len(w.Path) > len(snapshot.Workspaces[best].Path)) {
				best = i
			}
		}
		if best >= 0 {
			snapshot.Workspaces[best].SessionIDs = append(snapshot.Workspaces[best].SessionIDs, session.ID)
		}
	}
	sort.Slice(snapshot.Workspaces, func(i, j int) bool { return snapshot.Workspaces[i].Path < snapshot.Workspaces[j].Path })
	sort.Slice(snapshot.Sessions, func(i, j int) bool { return snapshot.Sessions[i].ID < snapshot.Sessions[j].ID })
	return snapshot, nil
}

// Git's administrative directory survives branch switches and worktree moves.
// Its filesystem identity also survives a main checkout's rename on the same
// filesystem. Copies have a distinct identity; no marker is written into Git.
func gitDirectory(path string, bare bool) string {
	if bare {
		return path
	}
	dot := filepath.Join(path, ".git")
	if info, err := os.Stat(dot); err == nil && info.IsDir() {
		return dot
	}
	data, err := os.ReadFile(dot)
	if err != nil || !strings.HasPrefix(string(data), "gitdir: ") {
		return ""
	}
	dir := strings.TrimSuffix(strings.TrimPrefix(string(data), "gitdir: "), "\n")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(path, dir)
	}
	return dir
}

func fileIdentity(path string) string {
	if path == "" {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino)
}

func canonical(path string) string {
	return CanonicalPath(path)
}

// CanonicalPath resolves existing ancestors too, so a not-yet-created state
// directory has the same identity before and after its first daemon launch.
func CanonicalPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	probe := abs
	for {
		if resolved, err := filepath.EvalSymlinks(probe); err == nil {
			rel, _ := filepath.Rel(probe, abs)
			return filepath.Join(resolved, rel)
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}
	return abs
}

func pathID(prefix, path string) string {
	sum := sha256.Sum256([]byte(path))
	return fmt.Sprintf("%s%x", prefix, sum[:16])
}

func contains(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

type worktree struct {
	path, branch, head               string
	detached, bare, locked, prunable bool
}

// -z makes paths literal, including spaces, tabs, newlines and non-ASCII names.
func parseWorktrees(data []byte) ([]worktree, error) {
	trees := []worktree{}
	var tree worktree
	for _, field := range strings.Split(string(data), "\x00") {
		if field == "" {
			if tree.path != "" {
				trees = append(trees, tree)
				tree = worktree{}
			}
			continue
		}
		key, value, _ := strings.Cut(field, " ")
		switch key {
		case "worktree":
			tree.path = value
		case "branch":
			tree.branch = strings.TrimPrefix(value, "refs/heads/")
		case "HEAD":
			tree.head = value
		case "detached":
			tree.detached = true
		case "bare":
			tree.bare = true
		case "locked":
			tree.locked = true
		case "prunable":
			tree.prunable = true
		}
	}
	if tree.path != "" {
		trees = append(trees, tree)
	}
	if len(trees) == 0 {
		return nil, fmt.Errorf("git returned no worktree records")
	}
	return trees, nil
}

// IDForPath is the workspace ID discovery assigns to a worktree at path.
func IDForPath(path string) string { return pathID("ws_", CanonicalPath(path)) }

// IdentityForPath follows Git's administrative directory across worktree moves.
func IdentityForPath(path string) string { return fileIdentity(gitDirectory(path, false)) }
