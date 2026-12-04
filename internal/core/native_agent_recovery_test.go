package core

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dawksh/supertree/internal/store"
	"github.com/dawksh/supertree/internal/workspace"
)

func TestNativeCreateReconcilesAfterReceiptAndPreservesIdentity(t *testing.T) {
	base := workspace.CanonicalPath(t.TempDir())
	repo, trees := filepath.Join(base, "repo"), filepath.Join(base, "trees")
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main", repo)
	git("-C", repo, "-c", "user.name=Test", "-c", "user.email=review@example.invalid", "commit", "-qm", "base", "--allow-empty")
	ctx := context.Background()
	c, err := OpenNative(ctx, workspace.Options{Directory: repo, StateDir: filepath.Join(base, "state"), WorktreeRoot: trees})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// OpenNative observed Git before the child was registered. Model
	// completion between that observation and receipt reconciliation.
	grant := agentGrant{ID: "fixture", Repository: c.observed[0].RepositoryKey}
	id, branch := agentKey(grant.ID, "create"), "delegated"
	path := filepath.Join(trees, branch)
	receipt := c.agentTreeReceipt(id)
	if err := os.MkdirAll(receipt, 0700); err != nil {
		t.Fatal(err)
	}
	baseCommit := git("-C", repo, "rev-parse", "HEAD")
	intent := agentTreeIntent{Tree: AgentTree{RequestID: "create", Repository: repo, Branch: branch, Path: path, Setup: "creating"}}
	rev, err := c.store.PutDocument(ctx, agentTreeKind, id, intent, 0)
	if err != nil {
		t.Fatal(err)
	}
	git("-C", repo, "worktree", "add", "-q", "--lock", "--reason", "st-native-create "+id, "-b", branch, path, baseCommit)
	for name, value := range map[string]string{"base": baseCommit + "\n", "exit": "0\n"} {
		if err := os.WriteFile(filepath.Join(receipt, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := c.reconcileAgentTree(ctx, grant, id, intent, rev)
	if err != nil || got.Setup != "ready" || got.WorkspaceID == "" || got.BaseCommit != baseCommit {
		t.Fatalf("stale inventory hid successful receipt: %+v %v", got, err)
	}
	current, _, err := agentDocument[agentTreeIntent](ctx, c.store, agentTreeKind, id)
	if err != nil || current.Tree.WorkspaceID != got.WorkspaceID {
		t.Fatalf("verified outcome was not durable: %+v %v", current, err)
	}
}

func TestNativeGrantCapacityDoesNotCountRevocations(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := &Core{store: s}
	for start := 0; start < agentJournalLimit; start += 64 {
		var batch []store.DocumentUpdate
		for i := start; i < min(start+64, agentJournalLimit); i++ {
			id := fmt.Sprintf("grant-%d", i)
			batch = append(batch, store.DocumentUpdate{
				Kind: agentGrantKind, ID: id, Value: agentGrant{ID: id, Revoked: i == 0},
			})
		}
		if _, err := s.PutDocuments(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.checkAgentGrantCapacity(ctx); err != nil {
		t.Fatalf("legacy revoked record counted toward capacity: %v", err)
	}
	revoke := struct {
		ID string `json:"id"`
	}{ID: "grant-1"}
	if _, err := c.revokeAgentGrant(ctx, revoke); err != nil {
		t.Fatal(err)
	}
	if _, err := c.revokeAgentGrant(ctx, revoke); err != nil {
		t.Fatal("revoke replay:", err)
	}
	for _, id := range []string{"grant-0", "grant-1"} {
		if _, exists, err := s.Document(ctx, agentGrantKind, id); err != nil || exists {
			t.Fatalf("revoked grant %q was retained: %v", id, err)
		}
	}
}
