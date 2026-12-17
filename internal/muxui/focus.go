package muxui

import (
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/buffer"
)

type panePress struct {
	at   uv.Position
	pane *livePane
}

// Only target panes that were actually painted. Their headings are clickable
// too, while dividers and workspace chrome stay outside the hit area.
func (u *workspaceUI) paneAt(at uv.Position) *livePane {
	if len(u.geometry.Panes) < 2 || u.pending || u.menu != nil || u.copy != nil || u.draft != nil || u.sidebarFocused || u.prefixPending || u.workflowRun != nil {
		return nil
	}
	for _, src := range u.outer.selectable {
		p := src.pane
		if p == nil || u.panes[p.placement.PaneID] != p {
			continue
		}
		r := p.placement.Rect
		if at.In(src.area) || (r.Height >= 3 && at.In(uv.Rect(r.X, r.Y, r.Width, 1))) {
			return p
		}
	}
	return nil
}

// Wait for release so dragging across an unfocused split still copies text
// without redirecting the next key. Never forward the click to the child.
func (u *workspaceUI) paneClickEvent(event uv.Event) bool {
	switch e := event.(type) {
	case uv.MouseClickEvent:
		u.press = panePress{}
		if e.Button == uv.MouseLeft && e.Mod == 0 {
			at := uv.Pos(e.X, e.Y)
			u.press = panePress{at: at, pane: u.paneAt(at)}
		}
	case uv.MouseMotionEvent, uv.MouseWheelEvent, uv.KeyPressEvent, uv.PasteEvent, uv.BlurEvent:
		u.press = panePress{}
	case uv.MouseReleaseEvent:
		press := u.press
		u.press = panePress{}
		if press.pane == nil || (e.Button != uv.MouseLeft && e.Button != uv.MouseNone) || e.Mod != 0 ||
			press.at != uv.Pos(e.X, e.Y) || u.paneAt(press.at) != press.pane || press.pane.placement.PaneID == u.focus {
			return false
		}
		// Both split panes are already visible. Queue focus before any
		// immediately following key, without reattaching either terminal.
		u.focus = press.pane.placement.PaneID
		u.motion = paneMotion{}
		u.placementNotice = ""
		u.syncFocus()
		u.recordTerminalFocus(press.pane.placement.TerminalID)
		return true
	}
	return false
}

// Returning from a source holder restores that pane in place. Returning
// from the destination removes the leaf, so prefer another running program
// before falling back to a stopped pane or an outbound holder.
func (u *workspaceUI) focusAfterReturn(tab buffer.Tab) string {
	running, real := "", ""
	for _, node := range tab.Nodes {
		if node.Kind == "split" {
			continue
		}
		if node.ID == u.focus {
			return u.focus
		}
		if node.Kind != "pane" {
			continue
		}
		if real == "" {
			real = node.ID
		}
		if running == "" && u.terminalInfo(node.TerminalID).State == "running" {
			running = node.ID
		}
	}
	if running != "" {
		return running
	}
	if real != "" {
		return real
	}
	return firstLeaf(tab)
}

// Focus follows keyboard ownership, including overlays and the outer terminal.
// It uses the same leased/acknowledged queue as keys, never an independent
// writer. Failed enqueue is retried at the next paint rather than remembered.
func (u *workspaceUI) syncFocus() {
	for id, p := range u.panes {
		focused := id == u.focus && !u.readOnly && !u.outerBlurred && !u.sidebarFocused && u.menu == nil && u.draft == nil && u.copy == nil
		if p.focused != nil && *p.focused == focused {
			continue
		}
		select {
		case p.queue <- paneInput{focused: &focused}:
			p.focused = &focused
		default:
		}
	}
}
