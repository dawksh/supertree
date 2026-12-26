package muxui

import (
	"fmt"
	"testing"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/workspace"
)

func TestWorktreeEntriesKeepOrderAndLiveActivity(t *testing.T) {
	u := navigationFixture()
	u.workspaces["c"] = workspace.Workspace{ID: "c", RepositoryPath: "/repo", Path: "/repo/alpha", Label: "new", Managed: true, State: "available"}
	u.data.Activity = []core.WorkspaceActivity{
		{WorkspaceID: "b", State: core.ActivityRunning},
		{WorkspaceID: "c", State: core.ActivityInput},
		{WorkspaceID: "a", State: core.ActivityDone},
	}
	rows := u.worktreeEntries()
	if len(rows) != 3 || rows[0].ID != "c" || !rows[0].Unopened || rows[0].Activity != core.ActivityInput ||
		rows[1].ID != "a" || rows[1].Activity != core.ActivityDone || rows[2].ID != "b" || rows[2].Activity != "" {
		t.Fatalf("wrong order or stale activity for unavailable tree: %+v", rows)
	}
	u.data.Activity = nil
	if rows := u.worktreeEntries(); rows[0].Activity != "" || rows[1].Activity != "" {
		t.Fatalf("old activity visible after refresh: %+v", rows)
	}
}

func BenchmarkWorktreeEntries(b *testing.B) {
	for _, n := range []int{8, 128} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			u := navigationFixture()
			for i := range n {
				id := fmt.Sprintf("tree-%03d", n-i)
				u.workspaces[id] = workspace.Workspace{ID: id, RepositoryPath: "/repo", Path: "/repo/" + id, Label: id, Managed: true, State: "available"}
				u.data.Buffers.Buffers = append(u.data.Buffers.Buffers, core.SavedBuffer{Buffer: buffer.Document{WorkspaceID: id}})
				u.data.Activity = append(u.data.Activity, core.WorkspaceActivity{WorkspaceID: id, State: core.ActivityRunning})
			}
			b.ReportAllocs()
			for b.Loop() {
				u.worktreeEntries()
			}
		})
	}
}
