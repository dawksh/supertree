package muxui

import (
	"fmt"
	"path/filepath"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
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

func activityTone(state string) string {
	switch state {
	case core.ActivityInput:
		return "warning"
	case core.ActivityRunning:
		return "running"
	case core.ActivityDone:
		return "success"
	default:
		return "muted"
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

type activityGroup struct{ text, kind string }

func (u *workspaceUI) footerActivity(footer string) []activityGroup {
	if u.menu != nil || footer != "" || !u.config.Footer.Activity {
		return nil
	}
	counts := map[string]int{}
	for _, entry := range u.worktreeEntries() {
		counts[entry.Activity]++
	}
	var groups []activityGroup
	for _, kind := range []struct{ state, style string }{{core.ActivityInput, "warning"}, {core.ActivityRunning, "running"}, {core.ActivityDone, "success"}} {
		if counts[kind.state] == 0 {
			continue
		}
		label, mark := activityLabel(kind.state)
		groups = append(groups, activityGroup{text: fmt.Sprintf("%s %d %s", mark, counts[kind.state], strings.ToLower(label)), kind: kind.style})
	}
	return groups
}

// The counts keep the left edge; key hints give up pieces from the left until
// both fit, then the counts truncate if even the help hint has no room.
func (u *workspaceUI) paintActivityFooter(screen uv.Screen, groups []activityGroup, switchHint, hint string) {
	y := u.height - 1
	u.chrome(screen, 0, y, u.width, "", "surface")
	countsWidth := 0
	for i, g := range groups {
		countsWidth += ansi.StringWidth(u.ownedText(g.text))
		if i > 0 {
			countsWidth += 2
		}
	}
	right := ""
	for _, candidate := range []string{switchHint + "  " + hint, hint, u.keyHint("help") + " Keys"} {
		candidate = u.ownedText(strings.TrimSpace(candidate))
		if 1+countsWidth+2+ansi.StringWidth(candidate) <= u.width {
			right = candidate
			break
		}
	}
	room := u.width - 1
	if right != "" {
		rw := ansi.StringWidth(right)
		putStyledText(screen, u.width-rw-1, y, rw, right, u.style("surface"))
		room -= rw + 2
	}
	x := 1
	for i, g := range groups {
		text := u.ownedText(g.text)
		if i > 0 {
			text = "  " + text
		}
		width := room - (x - 1)
		if width <= 0 {
			return
		}
		if ansi.StringWidth(text) > width {
			text = ansi.Truncate(text, width, u.ellipsis())
		}
		putStyledText(screen, x, y, width, text, u.style(g.kind))
		x += ansi.StringWidth(text)
	}
}
