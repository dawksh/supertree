package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/dawksh/supertree/internal/workspace"
)

func TestReconcileWritesOnlyChangedObservations(t *testing.T) {
	base := t.TempDir()
	s, err := Open(base)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	w := workspace.Workspace{ID: "ws_original", RepositoryID: "repo_original",
		Path: filepath.Join(base, "original"), RepositoryPath: filepath.Join(base, "original"),
		IdentityKey: "workspace-anchor", RepositoryKey: "repository-anchor", Branch: "main", State: "available", SessionIDs: []string{}}
	apply := func() workspace.Workspace {
		t.Helper()
		snapshot := workspace.Snapshot{Workspaces: []workspace.Workspace{w}}
		if err := s.Reconcile(ctx, &snapshot); err != nil {
			t.Fatal(err)
		}
		if len(snapshot.Workspaces) != 1 {
			t.Fatalf("workspace identity changed: %#v", snapshot.Workspaces)
		}
		return snapshot.Workspaces[0]
	}
	apply()
	// Private triggers observe actual updates, including SQL updates that assign
	// identical values. They never modify the user's database or Git metadata.
	if _, err := s.db.Exec(`
CREATE TABLE reconcile_updates (kind TEXT NOT NULL);
CREATE TRIGGER observe_identity_update AFTER UPDATE ON identities
BEGIN INSERT INTO reconcile_updates VALUES('identity'); END;
CREATE TRIGGER observe_workspace_update AFTER UPDATE ON workspaces
BEGIN INSERT INTO reconcile_updates VALUES('workspace'); END;`); err != nil {
		t.Fatal(err)
	}
	checkUpdates := func(identities, workspaces int) {
		t.Helper()
		for kind, want := range map[string]int{"identity": identities, "workspace": workspaces} {
			var got int
			if err := s.db.QueryRow("SELECT count(*) FROM reconcile_updates WHERE kind=?", kind).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("%s updates: got %d, want %d", kind, got, want)
			}
		}
		if _, err := s.db.Exec("DELETE FROM reconcile_updates"); err != nil {
			t.Fatal(err)
		}
	}
	apply()
	checkUpdates(0, 0)
	w.Branch = "feature"
	if got := apply(); got.Branch != "feature" {
		t.Fatal("branch change was not observed")
	}
	checkUpdates(0, 1)
	w.ID, w.RepositoryID = "ws_moved_candidate", "repo_moved_candidate"
	w.Path, w.RepositoryPath = filepath.Join(base, "moved"), filepath.Join(base, "moved")
	if got := apply(); got.ID != "ws_original" || got.RepositoryID != "repo_original" || got.Path != w.Path {
		t.Fatalf("move lost durable identity or path: %#v", got)
	}
	checkUpdates(2, 1)
	paths, err := s.Repositories(ctx)
	if err != nil || len(paths) != 1 || paths[0] != w.RepositoryPath {
		t.Fatalf("moved repository path was not retained: %v %v", paths, err)
	}
	apply()
	checkUpdates(0, 0)
	// A temporarily unavailable administrative anchor must not erase the known
	// anchor or rewrite otherwise unchanged observations.
	w.IdentityKey, w.RepositoryKey = "", ""
	apply()
	checkUpdates(0, 0)
	var anchor string
	if err := s.db.QueryRow("SELECT anchor FROM identities WHERE kind='ws' AND id='ws_original'").Scan(&anchor); err != nil || anchor != "workspace-anchor" {
		t.Fatalf("known workspace anchor was lost: %q %v", anchor, err)
	}
}

func TestIdentityAdoptsLegacyAnchorWithoutReusingReplacedIdentity(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	lookup := func(candidate, anchor, path string) string {
		t.Helper()
		id, err := s.identity(ctx, tx, "ws", candidate, anchor, path)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	if got := lookup("original", "", "/original"); got != "original" {
		t.Fatal("legacy identity was not created", got)
	}
	if got := lookup("new-candidate", "git-anchor", "/original"); got != "original" {
		t.Fatal("first administrative anchor replaced legacy identity", got)
	}
	if got := lookup("moved-candidate", "git-anchor", "/moved"); got != "original" {
		t.Fatal("administrative anchor did not follow move", got)
	}
	if got := lookup("unavailable-candidate", "", "/moved"); got != "original" {
		t.Fatal("unavailable administrative anchor changed identity", got)
	}
	var path, anchor string
	if err := tx.QueryRow("SELECT path,anchor FROM identities WHERE kind='ws' AND id='original'").Scan(&path, &anchor); err != nil || path != "/moved" || anchor != "git-anchor" {
		t.Fatal("move or known administrative anchor was lost", path, anchor, err)
	}
	replacement := lookup("original", "replacement-anchor", "/moved")
	if replacement == "original" || replacement == "" {
		t.Fatal("replaced administrative directory inherited the previous identity")
	}
	if got := lookup("replacement-candidate", "", "/moved"); got != replacement {
		t.Fatal("anchorless lookup no longer selects latest path identity", got)
	}
}

func TestReconcileRepositoryCacheRespectsAnchorsAndObservedPathOrder(t *testing.T) {
	for _, tc := range []struct {
		name             string
		paths, anchors   []string
		wantRepositories int
	}{
		{"shared repository", []string{"/repo", "/repo", "/repo"}, []string{"same", "same", "same"}, 1},
		{"replaced repository path", []string{"/repo", "/repo", "/repo"}, []string{"original", "replacement", "original"}, 2},
		{"interleaved repository moves", []string{"/repo", "/moved", "/repo"}, []string{"same", "same", "same"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			snapshot := workspace.Snapshot{}
			for i, path := range tc.paths {
				snapshot.Workspaces = append(snapshot.Workspaces, workspace.Workspace{
					ID: "ws_" + tc.anchors[i] + path, RepositoryID: "repo_candidate",
					Path: path + "/tree_" + tc.anchors[i], RepositoryPath: path,
					IdentityKey: tc.anchors[i] + path, RepositoryKey: tc.anchors[i], State: "available",
				})
			}
			if err := s.Reconcile(context.Background(), &snapshot); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := s.db.QueryRow("SELECT count(*) FROM identities WHERE kind='repo'").Scan(&count); err != nil || count != tc.wantRepositories {
				t.Fatal("repository observations were incorrectly combined", count, err)
			}
			var path string
			if err := s.db.QueryRow("SELECT path FROM identities WHERE kind='repo' AND anchor=?", tc.anchors[0]).Scan(&path); err != nil || path != tc.paths[2] {
				t.Fatal("repository cache hid a later path observation", path, err)
			}
		})
	}
}
