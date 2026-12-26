package muxui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workflow"
)

func (u *workspaceUI) focusTerminal(id string) bool {
	if saved := u.saved(); saved != nil {
		for _, tab := range saved.Buffer.Tabs {
			for _, node := range tab.Nodes {
				if node.Kind == "pane" && node.TerminalID == id {
					u.chooseTab(tab.ID)
					u.focus = node.ID
					u.reconcile()
					u.recordTerminalFocus(id)
					return true
				}
			}
		}
	}
	return false
}

func (u *workspaceUI) recordTerminalFocus(id string) {
	if u.recording == nil {
		return
	}
	result := workflow.TerminalResult{WorkspaceID: u.workspace, TerminalID: id}
	if u.recordRefs[id] != "" {
		u.recordAction("terminal.focus", workflow.TerminalArgs{TerminalID: id}, result)
	} else if recipe := u.recipeFor(id); recipe != "" {
		u.recordAction("program.focus", workflow.ProgramArgs{Program: recipe}, result)
	} else {
		u.stopRecording()
		u.message = "Recording stopped: this terminal has no named recipe or prior result"
	}
}

func (u *workspaceUI) retirePicker() {
	items := []menuItem{}
	if saved := u.saved(); saved != nil {
		for _, owned := range saved.Buffer.Terminals {
			id := owned.ID
			placed := false
			for _, other := range u.data.Buffers.Buffers {
				for _, tab := range other.Buffer.Tabs {
					for _, node := range tab.Nodes {
						placed = placed || node.TerminalID == id
					}
				}
			}
			info := u.terminalInfo(id)
			if placed || (info.State != "exited" && info.State != "failed-to-start" && info.State != "lost") {
				continue
			}
			a := core.TerminalRetireArgs{WorkspaceID: u.workspace, ExpectedRevision: saved.Revision, Target: terminal.Target{TerminalID: id, Generation: info.Generation}}
			label := u.programLabel(id)
			if label == "" {
				label = id
			}
			items = append(items, menuItem{label: label, meta: info.State, mutates: true, run: func() {
				summary := []string{"Discards the retained screen.", label + " · " + u.workspaceLabel(a.WorkspaceID)}
				u.menu = confirmation("Release stopped terminal slot?", summary, nil, menuItem{label: "Release terminal slot", danger: true, mutates: true, run: func() {
					u.background("Releasing stopped terminal…", func() (core.NativeSession, error) {
						raw, _ := json.Marshal(a)
						if _, err := rpc.Call(u.ctx, u.socket, "terminal.retire", raw, rpc.Meta{}); err != nil {
							return core.NativeSession{}, err
						}
						return readNativeSession(u.ctx, u.socket)
					}, nil)
				}})
			}})
		}
	}
	u.menu = &picker{title: "Release hidden stopped terminal · hide first; borrowed terminals must return", items: items}
}

// Terminal inventory is a keyboard path to stopped and hidden programs, not a
// second process owner. Restore and restart keep their normal explicit actions.
func (u *workspaceUI) terminalPicker() {
	items := []menuItem{}
	if saved := u.saved(); saved != nil {
		ids := []string{}
		seen := map[string]bool{}
		for _, term := range saved.Buffer.Terminals {
			ids = append(ids, term.ID)
			seen[term.ID] = true
		}
		// A borrowed terminal is owned by another buffer, but is still a
		// visible program here. Include its placement without changing ownership.
		for _, tab := range saved.Buffer.Tabs {
			for _, node := range tab.Nodes {
				if node.TerminalID != "" && !seen[node.TerminalID] {
					ids = append(ids, node.TerminalID)
					seen[node.TerminalID] = true
				}
			}
		}
		for _, id := range ids {
			state := u.terminalInfo(id).State
			if state == "" {
				state = "not started"
			} else if state == "running" {
				state = ""
			}
			label := u.programLabel(id)
			if label == "" {
				label = id
			}
			placed := false
			for _, tab := range saved.Buffer.Tabs {
				for _, node := range tab.Nodes {
					if node.TerminalID != id {
						continue
					}
					placed = true
					tabID, paneID := tab.ID, node.ID
					item := menuItem{label: label, meta: state, detail: fmt.Sprintf("%s · %s", id, tab.Name), run: func() {
						if !u.focusTerminal(id) {
							u.chooseTab(tabID)
							u.focus = paneID
							u.reconcile()
						}
					}}
					if node.Kind == "placeholder" {
						item.meta = strings.TrimSuffix("away · "+state, " · ")
					}
					items = append(items, item)
				}
			}
			if !placed {
				item := menuItem{label: label, meta: strings.TrimSuffix("hidden · "+state, " · "), detail: id, mutates: true, run: func() {
					a := u.args()
					a.Change = u.placementChange()
					a.Change.Operation = "place"
					a.Change.TerminalID = id
					a.Change.PaneID = "pane_" + a.RequestID
					u.submit("pane.edit", a, a.Change.PaneID)
				}}
				if u.readOnly || u.view == nil {
					item.disabled = "Writable view required to restore"
				}
				items = append(items, item)
			}
		}
	}
	u.menu = &picker{title: "Terminals · Enter focuses or restores · stopped programs keep their output", items: items}
}
