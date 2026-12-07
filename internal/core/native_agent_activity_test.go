package core

import (
	"slices"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/workspace"
)

func TestWorkspaceActivityUsesLiveCheckoutAndUnexpiredReports(t *testing.T) {
	now := time.Now()
	tree := workspace.Workspace{ID: "tree", IdentityKey: "checkout", State: "available"}
	input := activitySource{grant: "a", workspace: tree.ID, identity: tree.IdentityKey, source: "input"}
	running := activitySource{grant: "a", workspace: tree.ID, identity: tree.IdentityKey, source: "work"}
	replaced := activitySource{grant: "a", workspace: tree.ID, identity: "old-checkout", source: "old"}
	c := Core{activity: map[activitySource]activityReport{
		input:    {state: ActivityInput, until: now.Add(time.Minute)},
		running:  {state: ActivityRunning, until: now.Add(2 * time.Minute)},
		replaced: {state: ActivityInput, until: now.Add(time.Hour)},
	}}
	for _, check := range []struct {
		offset time.Duration
		want   []WorkspaceActivity
	}{
		{0, []WorkspaceActivity{{WorkspaceID: tree.ID, State: ActivityInput}}},
		{time.Minute, []WorkspaceActivity{{WorkspaceID: tree.ID, State: ActivityRunning}}},
		{2 * time.Minute, nil},
	} {
		if got := c.activityFor([]workspace.Workspace{tree}, now.Add(check.offset)); !slices.Equal(got, check.want) {
			t.Fatalf("after %s: got %v, want %v", check.offset, got, check.want)
		}
	}
}
