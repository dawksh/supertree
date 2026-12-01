package muxui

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
