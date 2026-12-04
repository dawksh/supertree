package core

import (
	"context"
	"encoding/hex"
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
	"github.com/dawksh/supertree/internal/store"
	"github.com/dawksh/supertree/internal/workspace"
	"golang.org/x/sys/unix"
)

type AgentCreateArgs struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	RequestID   string `json:"request_id"`
	Repository  string `json:"repository"`
	Branch      string `json:"branch"`
	Base        string `json:"base"`
}
type AgentCreateStatusArgs struct {
	RequestID string `json:"request_id"`
}
type AgentTree struct {
	RequestID    string `json:"request_id"`
	Repository   string `json:"repository"`
	Branch       string `json:"branch"`
	Base         string `json:"base"`
	BaseCommit   string `json:"base_commit"`
	Path         string `json:"path"`
	WorkspaceID  string `json:"workspace_id,omitempty"`
	Availability string `json:"availability,omitempty"`
	Setup        string `json:"setup"`
	Next         string `json:"next"`
}
type agentTreeIntent struct {
	Args AgentCreateArgs
	Tree AgentTree
}

type AgentWorkspace struct {
	Workspace      workspace.Workspace `json:"workspace"`
	Trust          string              `json:"trust"`
	BufferRevision int64               `json:"buffer_revision"`
}

func (c *Core) inspectAgentWorkspace(ctx context.Context, args InspectArgs) (AgentWorkspace, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	_, w, err := c.agentScope(ctx, args.WorkspaceID)
	if err != nil {
		return AgentWorkspace{}, err
	}
	doc, _, err := c.store.Document(ctx, nativeBufferKind, w.ID)
	if err != nil {
		return AgentWorkspace{}, err
	}
	helper, err := c.agentCreateCommand(w.RepositoryPath, "--trust-status")
	if err != nil {
		return AgentWorkspace{}, err
	}
	trust, err := agentProbe(ctx, helper)
	if err != nil {
		return AgentWorkspace{}, agentError("inspect_failed", "could not read repository trust state through st")
	}
	return AgentWorkspace{Workspace: w, Trust: trust, BufferRevision: doc.Revision}, nil
}

func (c *Core) agentCreateCommand(repo string, args ...string) (*exec.Cmd, error) {
	entry := os.Getenv("ST_ENTRYPOINT")
	if !filepath.IsAbs(entry) {
		return nil, agentError("unsupported", "start the native daemon through st to enable worktree creation")
	}
	cmd := exec.Command(entry, append([]string{"_create", "--repo", repo}, args...)...)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "ST_WORKTREE_ROOT="+c.options.WorktreeRoot)
	return cmd, nil
}

// Probes have no side effects and publish only one bounded line. Stderr may
// contain local configuration details and is kept out of the tool result.
func agentProbe(ctx context.Context, cmd *exec.Cmd) (string, error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	timer, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stop := context.AfterFunc(timer, func() { _ = stdout.Close(); _ = cmd.Process.Kill() })
	defer stop()
	data, err := io.ReadAll(io.LimitReader(stdout, 8193))
	waitErr := cmd.Wait()
	result := strings.TrimSuffix(string(data), "\n")
	if err != nil || waitErr != nil || !validAgentRef(result, 8192) {
		return "", fmt.Errorf("native worktree probe failed")
	}
	return result, nil
}

func (c *Core) agentTreeReceipt(id string) string {
	return filepath.Join(c.options.StateDir, "next", "agent-create", id)
}

func lockAgentCreate(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (c *Core) reserveAgentCreateSlot() (*os.File, error) {
	for i := 0; i < 4; i++ {
		lock, err := lockAgentCreate(c.agentTreeReceipt(fmt.Sprintf("slot-%d", i)))
		if !errors.Is(err, unix.EWOULDBLOCK) {
			return lock, err
		}
	}
	return nil, agentError("resource_limit", "four worktree setups are in progress; let one finish before starting another")
}

func (c *Core) createAgentTree(ctx context.Context, args AgentCreateArgs) (AgentTree, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	grant, parent, err := c.agentScope(ctx, args.WorkspaceID)
	if err != nil {
		return AgentTree{}, err
	}
	if !validAgentRef(args.RequestID, 128) || !validAgentRef(args.Branch, 255) || strings.HasPrefix(args.Branch, "-") ||
		!validAgentRef(args.Base, 255) || strings.HasPrefix(args.Base, "-") ||
		!validAgentRef(args.Repository, 4096) || !filepath.IsAbs(args.Repository) {
		return AgentTree{}, agentError("invalid_arguments", "create requires request ID, branch, base and an absolute repository path")
	}
	if workspace.CanonicalPath(args.Repository) != parent.RepositoryPath {
		return AgentTree{}, agentError("capability_denied", "repository is outside this grant")
	}
	args.Repository, args.WorkspaceID = parent.RepositoryPath, parent.ID
	id := agentKey(grant.ID, args.RequestID)
	intent, rev, err := agentDocument[agentTreeIntent](ctx, c.store, agentTreeKind, id)
	if err != nil {
		return AgentTree{}, err
	}
	if rev != 0 {
		if args != intent.Args {
			return AgentTree{}, agentError("conflict", "create request ID was used with different arguments")
		}
		return c.reconcileAgentTree(ctx, grant, id, intent, rev)
	}
	if err := c.agentJournalSpace(ctx, agentTreeKind); err != nil {
		return AgentTree{}, err
	}
	if _, err := agentProbe(ctx, exec.Command("git", "-C", parent.RepositoryPath, "check-ref-format", "--normalize", "refs/heads/"+args.Branch)); err != nil {
		return AgentTree{}, agentError("invalid_arguments", "invalid worktree branch")
	}
	// show-ref distinguishes an absent branch from an unsuccessful lookup.
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ref := "refs/heads/" + args.Branch
	if err := exec.CommandContext(check, "git", "-C", parent.RepositoryPath, "show-ref", "--verify", "--quiet", ref).Run(); err == nil {
		return AgentTree{}, agentError("conflict", "branch already exists; choose a new branch")
	} else if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
		return AgentTree{}, agentError("inspect_failed", "could not verify that the branch is new")
	}
	trustCmd, err := c.agentCreateCommand(parent.RepositoryPath, "--trust-status")
	if err != nil {
		return AgentTree{}, err
	}
	trust, err := agentProbe(ctx, trustCmd)
	if err != nil {
		return AgentTree{}, agentError("inspect_failed", "could not read repository trust state through st")
	}
	if trust == "needs_review" {
		return AgentTree{}, agentError("trust_required", "review the repository with st trust --show and authorize it with st trust from the checkout")
	}
	plan, err := c.agentCreateCommand(parent.RepositoryPath, "--plan", args.Branch)
	if err != nil {
		return AgentTree{}, err
	}
	path, err := agentProbe(ctx, plan)
	if err != nil || !filepath.IsAbs(path) {
		return AgentTree{}, agentError("invalid_arguments", "st could not plan this branch's worktree path")
	}
	pathKey := workspace.CanonicalPath(path)
	root := workspace.CanonicalPath(c.options.WorktreeRoot)
	relative, err := filepath.Rel(root, pathKey)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, "../") {
		return AgentTree{}, agentError("invalid_arguments", "worktree path escaped the configured root")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return AgentTree{}, agentError("conflict", "planned worktree path is occupied or unavailable")
	}
	receipt := c.agentTreeReceipt(id)
	if err := os.MkdirAll(filepath.Dir(receipt), 0700); err != nil {
		return AgentTree{}, err
	}
	slot, err := c.reserveAgentCreateSlot()
	if err != nil {
		return AgentTree{}, err
	}
	defer slot.Close()
	branchLock, err := lockAgentCreate(c.agentTreeReceipt("branch-" + agentKey(parent.RepositoryKey, args.Branch)))
	if errors.Is(err, unix.EWOULDBLOCK) {
		return AgentTree{}, agentError("conflict", "another request is creating that branch")
	}
	if err != nil {
		return AgentTree{}, err
	}
	defer branchLock.Close()
	if err := os.Mkdir(receipt, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return AgentTree{}, err
	}
	lock, err := lockAgentCreate(filepath.Join(receipt, "lock"))
	if err != nil {
		return AgentTree{}, err
	}
	defer lock.Close()
	tree := AgentTree{RequestID: args.RequestID, Repository: parent.RepositoryPath, Branch: args.Branch, Base: args.Base, Path: pathKey, Setup: "creating", Next: "Poll agent_create_status with this request ID."}
	intent = agentTreeIntent{Args: args, Tree: tree}
	cmd, err := c.agentCreateCommand(parent.RepositoryPath, "--new-only", "--expected-path", path, "--receipt", receipt, "--from", args.Base, args.Branch)
	if err != nil {
		return AgentTree{}, err
	}
	if _, err := c.store.PutDocument(ctx, agentTreeKind, id, intent, 0); err != nil {
		return AgentTree{}, err
	}
	// The shared shell command owns setup. It can finish and publish its
	// receipt after loss of either the requesting MCP process or the daemon.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{nil, lock, slot, branchLock} // fd 3 belongs to _create's path channel.
	if err := cmd.Start(); err != nil {
		tree.Setup, tree.Next = "create_failed", "Supertree could not start creation. Inspect the repository before using a new request ID."
		if writeErr := os.WriteFile(filepath.Join(receipt, "exit"), []byte("127\n"), 0600); writeErr != nil {
			return AgentTree{}, writeErr
		}
		return tree, nil
	}
	go func() { _ = cmd.Wait() }()
	return tree, nil
}

func (c *Core) statusAgentTree(ctx context.Context, args AgentCreateStatusArgs) (AgentTree, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	grant, _, err := c.agentScope(ctx, "")
	if err != nil {
		return AgentTree{}, err
	}
	if !validAgentRef(args.RequestID, 128) {
		return AgentTree{}, agentError("invalid_arguments", "expected a bounded create request ID")
	}
	id := agentKey(grant.ID, args.RequestID)
	intent, revision, err := agentDocument[agentTreeIntent](ctx, c.store, agentTreeKind, id)
	if err != nil {
		return AgentTree{}, err
	}
	if revision == 0 {
		return AgentTree{}, agentError("not_found", "create request was not found")
	}
	return c.reconcileAgentTree(ctx, grant, id, intent, revision)
}

const agentChildKind = agentTreeKind + "-child"

func (c *Core) reconcileAgentTree(ctx context.Context, grant agentGrant, id string, intent agentTreeIntent, revision int64) (AgentTree, error) {
	tree := intent.Tree
	if tree.WorkspaceID != "" {
		return c.currentAgentTree(ctx, grant, tree)
	}
	receipt := c.agentTreeReceipt(id)
	exit, err := os.ReadFile(filepath.Join(receipt, "exit"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return AgentTree{}, err
	}
	if len(exit) == 0 {
		lock, err := os.Open(filepath.Join(receipt, "lock"))
		if err != nil {
			return AgentTree{}, err
		}
		lockErr := unix.Flock(int(lock.Fd()), unix.LOCK_SH|unix.LOCK_NB)
		lock.Close()
		if errors.Is(lockErr, unix.EWOULDBLOCK) {
			return tree, nil
		}
		if lockErr != nil {
			return AgentTree{}, lockErr
		}
		// The shell publishes the exit receipt before it relinquishes its lock.
		exit, err = os.ReadFile(filepath.Join(receipt, "exit"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return AgentTree{}, err
		}
	}
	// The receipt can complete after agentScope's Git scan. Read the
	// registration again after the shell finishes before judging the result.
	if err := c.refreshState(ctx, tree.Repository, command.Caller(ctx)); err != nil {
		return AgentTree{}, err
	}
	tree.Setup, tree.Next = "interrupted", "Creation could not be verified. Inspect the checkout and Git registration before starting another request."
	if len(exit) > 0 {
		tree.Setup, tree.Next = "create_failed", "Creation did not produce a verified checkout. Review the branch, repository trust, pre-create hook and base ref."
	}
	base, err := os.ReadFile(filepath.Join(receipt, "base"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return AgentTree{}, err
	}
	commit := strings.TrimSuffix(string(base), "\n")
	if decoded, err := hex.DecodeString(commit); err == nil && (len(decoded) == 20 || len(decoded) == 32) {
		tree.BaseCommit = commit
	}
	// DiscoverGit has already verified both sides of the Git registration.
	// The marker proves this request created it, even if HEAD later advances.
	c.mu.Lock()
	observed := slices.Clone(c.observed)
	c.mu.Unlock()
	for _, w := range observed {
		if w.RepositoryKey != grant.Repository || w.State != "available" || w.Kind != "worktree" ||
			(w.Path != tree.Path && w.Branch != tree.Branch) {
			continue
		}
		admin, err := agentProbe(ctx, exec.Command("git", "-C", w.Path, "rev-parse", "--absolute-git-dir"))
		if err != nil {
			return AgentTree{}, err
		}
		marker, _ := os.ReadFile(filepath.Join(admin, "st-native-create"))
		lockReason, _ := os.ReadFile(filepath.Join(admin, "locked"))
		ownLock := string(lockReason) == "st-native-create "+id+"\n"
		if tree.BaseCommit == "" || (string(marker) != id+"\n" && !ownLock) {
			continue
		}
		child, rev, err := agentDocument[agentChild](ctx, c.store, agentChildKind, w.ID)
		if err != nil {
			return AgentTree{}, err
		}
		if rev != 0 && (child.Owner != grant.ID || child.Identity != w.IdentityKey) {
			return AgentTree{}, agentError("conflict", "delegated checkout identity differs from its receipt")
		}
		tree.WorkspaceID, tree.Availability = w.ID, w.State
		tree.Path, tree.Branch, tree.Repository = w.Path, w.Branch, w.RepositoryPath
		switch string(exit) {
		case "":
			tree.Setup, tree.Next = "setup_unknown", "Checkout was kept. Inspect setup before starting programs."
		case "0\n":
			tree.Setup, tree.Next = "ready", "Use the workspace ID for launch and handoff, or give the checkout path to the harness."
		default:
			tree.Setup, tree.Next = "setup_failed", "Checkout was kept. Review the setup hook and ask the human how to proceed."
		}
		if ownLock {
			tree.Next += " A temporary Git lock remains; the human can unlock the verified checkout after reviewing setup."
		}
		intent.Tree = tree
		updates := []store.DocumentUpdate{{Kind: agentTreeKind, ID: id, Value: intent, ExpectedRevision: revision}}
		if rev == 0 {
			updates = append(updates, store.DocumentUpdate{Kind: agentChildKind, ID: w.ID, Value: agentChild{Owner: grant.ID, Identity: w.IdentityKey}})
		}
		if _, err := c.store.PutDocuments(ctx, updates); err != nil {
			return AgentTree{}, err
		}
		return tree, nil
	}
	if string(exit) == "0\n" {
		tree.Setup, tree.Next = "checkout_unverified", "Setup finished, but the registered checkout could not be verified. Inspect the checkout and retry status with this request ID."
	}
	return tree, nil
}

func (c *Core) currentAgentTree(ctx context.Context, grant agentGrant, tree AgentTree) (AgentTree, error) {
	child, rev, err := agentDocument[agentChild](ctx, c.store, agentChildKind, tree.WorkspaceID)
	if err != nil {
		return AgentTree{}, err
	}
	w, err := c.workspace(tree.WorkspaceID)
	if rev == 0 || child.Owner != grant.ID || err != nil || w.State != "available" ||
		w.IdentityKey != child.Identity || w.RepositoryKey != grant.Repository {
		tree.Availability, tree.Next = "unavailable", "The original checkout is unavailable. Inspect its Git registration before acting."
		return tree, nil
	}
	tree.Availability = w.State
	tree.Path, tree.Branch, tree.Repository = w.Path, w.Branch, w.RepositoryPath
	return tree, nil
}
