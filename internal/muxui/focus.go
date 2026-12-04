package muxui

import "github.com/dawksh/supertree/internal/buffer"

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
