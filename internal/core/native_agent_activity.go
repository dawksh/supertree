package core

import (
	"context"
	"path/filepath"
	"time"

	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/workspace"
)

const (
	ActivityUnknown = "unknown"
	ActivityRunning = "running"
	ActivityInput   = "needs_input"
	ActivityDone    = "finished"
	activityLimit   = 1024
	activityTTL     = 30 * time.Minute
)

type WorkspaceActivity struct {
	WorkspaceID string `json:"workspace_id"`
	State       string `json:"state"`
}

type AgentActivityArgs struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	Directory   string `json:"directory,omitempty"`
	Source      string `json:"source"`
	State       string `json:"state"`
}

type activitySource struct {
	grant, workspace, identity, source string
}

type activityReport struct {
	state string
	until time.Time
}

func (c *Core) registerAgentActivity(r *command.Registry) error {
	if err := command.Register(r, command.Definition{Name: "agent.activity.report", Version: 1, Description: "Report running, needs_input, finished or unknown for your stable session source. Finished means the turn ended.", Effects: []string{"activity.report"}, Repeatable: true}, c.reportAgentActivity); err != nil {
		return err
	}
	return command.Register(r, command.Definition{Name: "agent.activity.inspect", Version: 1, Description: "Read the latest aggregate activity state for a granted worktree.", Effects: []string{"read"}, Repeatable: true}, c.inspectAgentActivity)
}

func (c *Core) inspectAgentActivity(ctx context.Context, args InspectArgs) (WorkspaceActivity, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	_, w, err := c.resolveAgentScope(ctx, args.WorkspaceID, false)
	if err != nil {
		return WorkspaceActivity{}, err
	}
	if reports := c.activityFor([]workspace.Workspace{w}, time.Now()); len(reports) != 0 {
		return reports[0], nil
	}
	return WorkspaceActivity{WorkspaceID: w.ID, State: ActivityUnknown}, nil
}

func (c *Core) reportAgentActivity(ctx context.Context, args AgentActivityArgs) (WorkspaceActivity, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	if !validAgentRef(args.Source, 128) || activityRank(args.State) == 0 {
		return WorkspaceActivity{}, agentError("invalid_arguments", "activity needs a source ID and a known state")
	}
	grant, w, err := c.resolveAgentScope(ctx, args.WorkspaceID, false)
	if err != nil {
		return WorkspaceActivity{}, err
	}
	if args.Directory != "" && !c.activityDirectoryMatches(args.Directory, w.ID) {
		return WorkspaceActivity{}, agentError("capability_denied", "hook directory is outside the granted worktree")
	}
	now := time.Now()
	c.expireActivity(now)
	key := activitySource{grant.ID, w.ID, w.IdentityKey, args.Source}
	if c.activity == nil {
		c.activity = make(map[activitySource]activityReport)
	}
	if _, exists := c.activity[key]; !exists && len(c.activity) >= activityLimit {
		return WorkspaceActivity{}, agentError("resource_limit", "activity source limit reached")
	}
	c.activity[key] = activityReport{state: args.State, until: now.Add(activityTTL)}
	return WorkspaceActivity{WorkspaceID: w.ID, State: args.State}, nil
}

func (c *Core) activityDirectoryMatches(directory, id string) bool {
	if !filepath.IsAbs(directory) {
		return false
	}
	directory = workspace.CanonicalPath(directory)
	c.mu.Lock()
	defer c.mu.Unlock()
	nearest := workspace.Workspace{}
	for _, w := range c.observed {
		if w.State == "available" && len(w.Path) > len(nearest.Path) {
			if rel, err := filepath.Rel(w.Path, directory); err == nil && filepath.IsLocal(rel) {
				nearest = w
			}
		}
	}
	return nearest.ID == id
}

func (c *Core) expireActivity(now time.Time) {
	for key, report := range c.activity {
		if !now.Before(report.until) {
			delete(c.activity, key)
		}
	}
}

func (c *Core) nativeActivitySnapshot() []WorkspaceActivity {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.activityFor(c.observed, time.Now())
}

// The refresh lock protects reports and makes this snapshot stable across
// native.session polling, without creating a background refresh loop.
func (c *Core) activityFor(worktrees []workspace.Workspace, now time.Time) []WorkspaceActivity {
	c.expireActivity(now)
	if len(c.activity) == 0 {
		return nil
	}
	states := make(map[string]activityReport)
	identities := make(map[string]string)
	for _, w := range worktrees {
		if w.State == "available" {
			identities[w.ID] = w.IdentityKey
		}
	}
	for key, report := range c.activity {
		if identity, available := identities[key.workspace]; available && identity == key.identity && activityRank(report.state) > activityRank(states[key.workspace].state) {
			states[key.workspace] = report
		}
	}
	result := make([]WorkspaceActivity, 0, len(states))
	for _, w := range worktrees {
		if report, ok := states[w.ID]; ok {
			result = append(result, WorkspaceActivity{WorkspaceID: w.ID, State: report.state})
		}
	}
	return result
}

func activityRank(state string) int {
	switch state {
	case ActivityInput:
		return 4
	case ActivityRunning:
		return 3
	case ActivityDone:
		return 2
	case ActivityUnknown:
		return 1
	default:
		return 0
	}
}
