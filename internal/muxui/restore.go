package muxui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
)

// A writable view gets one restore check per visit, never on a periodic
// refresh. An exit while the user stays in a worktree keeps its final screen.
func (u *workspaceUI) checkStoppedTabs() {
	saved := u.saved()
	if saved == nil || !slices.ContainsFunc(saved.Buffer.Tabs, func(t buffer.Tab) bool { return initialPaneID(t.ID) != "" }) {
		return
	}
	if u.viewEpoch == 1 {
		// Initial attachment already has a fresh native.session snapshot.
		u.restoreStoppedTabs()
		return
	}
	// On a switch the cache may predate a recent exit. Refresh off the input
	// path without delaying attachment or another switch. A later view ignores
	// this result, and switching still works when control is offline.
	ctx, socket, epoch := u.ctx, u.socket, u.viewEpoch
	select {
	case u.requests <- func() workspaceReply {
		data, err := readNativeSession(ctx, socket)
		return workspaceReply{data: data, err: err, restoreEpoch: epoch}
	}:
	default:
		// A refresh is already queued. Use the last confirmed generations.
		u.restoreStoppedTabs()
	}
}

type stoppedTab struct {
	recipe string
	target terminal.Target
}

// Only the original programs of configured tabs are automatic. A missing
// receipt, closed pane, background job, loan or extra split is not a request
// to run a command again.
func (u *workspaceUI) stoppedTabs() []stoppedTab {
	saved := u.saved()
	if saved == nil || u.workspace == u.removingID || u.readOnly || u.view == nil || u.view.Claim.WorkspaceID != u.workspace || u.workspaces[u.workspace].State != "available" {
		return nil
	}
	var tabs []stoppedTab
	for _, tab := range saved.Buffer.Tabs {
		pane := initialPaneID(tab.ID)
		if pane == "" {
			continue
		}
		for _, node := range tab.Nodes {
			if node.ID != pane || node.Kind != "pane" || node.LoanID != "" {
				continue
			}
			info := u.terminalInfo(node.TerminalID)
			if info.WorkspaceID != u.workspace || info.Generation < 1 || (info.State != "exited" && info.State != "lost") {
				continue
			}
			name := u.recipeFor(node.TerminalID)
			program := u.config.Programs[name]
			switch program.Role {
			case "agent":
				if name != u.config.ResumeAgent() || slices.ContainsFunc(u.data.Host.Terminals, func(other terminal.Info) bool {
					return other.WorkspaceID == u.workspace && (other.State == "running" || other.State == "starting") && u.recipeFor(other.TerminalID) == name
				}) {
					continue
				}
			case "editor", "shell":
			default:
				continue
			}
			tabs = append(tabs, stoppedTab{name, terminal.Target{TerminalID: info.TerminalID, Generation: info.Generation}})
		}
	}
	return tabs
}

func (u *workspaceUI) restoreStoppedTabs() {
	tabs := u.stoppedTabs()
	if len(tabs) == 0 {
		return
	}
	ctx, socket, config, view := u.ctx, u.socket, u.config, u.view
	w := u.workspaces[u.workspace]
	var failures []string
	u.background("Restoring stopped tabs…", func() (core.NativeSession, error) {
		for _, tab := range tabs {
			select {
			case <-view.Done():
				return core.NativeSession{}, fmt.Errorf("workspace view disconnected during restore")
			default:
			}
			resolve := config.Resolve
			if config.Programs[tab.recipe].Role == "agent" {
				resolve = config.ResolveResume
			}
			def, err := resolve(tab.recipe, w.ID, w.Path)
			if err == nil {
				args := core.TerminalActionArgs{WorkspaceID: w.ID, RequestID: requestID(), Target: tab.target, Definition: &def}
				raw, _ := json.Marshal(args)
				_, err = rpc.Call(ctx, socket, "terminal.restart", raw, rpc.Meta{})
			}
			if err != nil {
				failures = append(failures, tab.recipe+": "+err.Error())
			}
		}
		return readNativeSession(ctx, socket)
	}, func(err error) {
		if err == nil && len(failures) > 0 {
			u.message = "Could not restore " + strings.Join(failures, "; ")
		}
	})
}
