package muxui

import (
	"path/filepath"

	"github.com/dawksh/supertree/internal/core"
)

func activityLabel(state string) (label, mark string) {
	switch state {
	case core.ActivityInput:
		return "Needs input", "!"
	case core.ActivityRunning:
		return "Running", "~"
	case core.ActivityDone:
		return "Turn done", "+"
	default:
		return "Unknown", "?"
	}
}

func (u *workspaceUI) worktreeActivity() {
	var items []menuItem
	entries := u.worktreeEntries()
	for _, state := range []string{core.ActivityInput, core.ActivityRunning, core.ActivityDone, core.ActivityUnknown} {
		label, _ := activityLabel(state)
		for _, entry := range entries {
			if entry.Activity == state {
				items = append(items, menuItem{label: entry.Label, meta: label, detail: filepath.Base(entry.Repo) + "\n" + entry.Path, run: func() { u.openWorktree(entry) }})
			}
		}
	}
	u.menu = &picker{title: "Worktree activity", items: items, empty: "No recent activity"}
}
