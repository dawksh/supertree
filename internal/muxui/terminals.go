package muxui

import (
	"fmt"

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
					result := workflow.TerminalResult{WorkspaceID: u.workspace, TerminalID: id}
					if u.recordRefs[id] != "" {
						u.recordAction("terminal.focus", workflow.TerminalArgs{TerminalID: id}, result)
					} else if recipe := u.recipeFor(id); recipe != "" {
						u.recordAction("program.focus", workflow.ProgramArgs{Program: recipe}, result)
					} else if u.recording != nil {
						u.stopRecording()
						u.message = "Recording stopped: this terminal has no named recipe or prior result"
					}
					return true
				}
			}
		}
	}
	return false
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
						item.meta = "away · " + state
					}
					items = append(items, item)
				}
			}
			if !placed {
				item := menuItem{label: label, meta: "hidden · " + state, detail: id, mutates: true, run: func() {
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
