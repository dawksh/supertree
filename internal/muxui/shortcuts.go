package muxui

import (
	"fmt"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/dawksh/supertree/internal/buffer"
)

// Measure the key and caption together. Dropping a whole hint is preferable
// to showing a partial binding or letting it crowd out a status message.
type shortcutHint struct {
	key, caption    string
	keyWidth, width int
}

func (u *workspaceUI) shortcut(id actionID, caption string) shortcutHint {
	key := u.keyHint(id)
	if key == "palette" {
		return shortcutHint{}
	}
	key = u.ownedText(key)
	n := ansi.StringWidth(key)
	return shortcutHint{key, caption, n, n + 1 + ansi.StringWidth(caption)}
}

func (u *workspaceUI) paintShortcut(screen uv.Screen, x, y int, h shortcutHint, kind string) {
	style := u.style(kind)
	key := style
	key.Fg = u.style("text").Fg
	key.Attrs |= uv.AttrBold
	putStyledText(screen, x, y, h.keyWidth, h.key, key)
	putStyledText(screen, x+h.keyWidth+1, y, h.width-h.keyWidth-1, h.caption, style)
}

func (u *workspaceUI) footerHelp() shortcutHint {
	help := u.shortcut("help", "Keys")
	if help.width == 0 {
		help = u.shortcut("actions", "Actions")
	}
	if help.width == 0 {
		help = u.shortcut("detach", "Detach")
	}
	return help
}

func (u *workspaceUI) paintFooter(screen uv.Screen, status string, progress time.Time) {
	y := u.height - 1
	row := buffer.Rect{Y: y, Width: u.width}
	if !progress.IsZero() || u.menu != nil {
		elapsed := ""
		if seconds := int(time.Since(progress).Seconds()); !progress.IsZero() && seconds > 0 {
			elapsed = fmt.Sprintf("%ds", seconds)
		}
		u.chromeRow(screen, row, " "+status, elapsed, "surface")
		return
	}

	groups := u.footerActivity(status)
	u.chromeRow(screen, row, " "+status, "", "surface")
	x, end := 1, u.width-1
	if len(groups) > 0 {
		x = u.paintActivityFooter(screen, groups) + 2
	} else if status != "" {
		x += ansi.StringWidth(u.ownedText(status)) + 2
	}

	// Keep a way to discover the remaining bindings, including when help
	// itself has been unbound. Status and activity always take precedence.
	help := u.footerHelp()
	if x == 1 && help.width >= end && help.width <= u.width {
		u.paintShortcut(screen, u.width-help.width, y, help, "surface")
		return
	}
	if help.width > 0 && end-x >= help.width {
		end -= help.width
		u.paintShortcut(screen, end, y, help, "surface")
		end -= 2
	}
	if status != "" {
		if !u.readOnly && u.view != nil && !u.sidebarFocused {
			merge := u.shortcut("pane.merge", "Merge")
			if merge.width > 0 && x+merge.width <= end {
				u.paintShortcut(screen, end-merge.width, y, merge, "surface")
			}
		}
		return
	}
	for _, item := range []struct {
		id      actionID
		caption string
	}{
		{"buffer.pick", "Switch"}, {"buffer.new", "New"}, {"pane.split", "Split"}, {"pane.merge", "Merge"},
	} {
		if item.id != "buffer.pick" && (u.readOnly || u.view == nil) {
			break
		}
		h := u.shortcut(item.id, item.caption)
		if h.width == 0 {
			continue
		}
		if x+h.width > end {
			break
		}
		u.paintShortcut(screen, x, y, h, "surface")
		x += h.width + 2
	}
}
