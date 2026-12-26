package muxui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/workflow"
)

// Actions name user intent. Raw keys/paste never enter this catalog, which is
// shared by effective bindings, help and the palette. Recordings use typed
// adapters for completed actions, rather than replaying interactive pickers.
type actionID string
type clientAction struct {
	ID      actionID
	Title   string
	Keys    []string
	Mutates bool
	// Interactive actions collect answers (names, confirmations). The recorder
	// captures only their completed semantic operation, never the raw answers.
	Interactive bool
}
type keymap struct {
	actions []clientAction
	keys    map[string]actionID
	prefix  string
}

func actionCatalog() []clientAction {
	actions := []clientAction{
		{ID: "terminal.pick", Title: "Terminals: focus, restore hidden, inspect stopped"},
		{ID: "terminal.retire", Title: "Release a hidden stopped terminal slot", Mutates: true, Interactive: true},
		{ID: "macro.record", Title: "Start recording workspace workflow"},
		{ID: "macro.stop", Title: "Stop recording workspace workflow"},
		{ID: "macro.replay", Title: "Replay last recorded workflow"},
		{ID: "macro.end-or-replay", Title: "End recording or replay last workflow"},
		{ID: "macro.repeat", Title: "Repeat last workflow (bounded count)"},
		{ID: "macro.run", Title: "Run named workflow / inspect steps"},
		{ID: "macro.save", Title: "Save last recording to native config"},
		{ID: "macro.cancel", Title: "Cancel queued workflow steps (keeps issued work)"},
		{ID: "macro.result", Title: "Inspect last workflow result / recovery details"},
		{ID: "handoff.inspect", Title: "Read agent handoff"},
		{ID: "handoff.review", Title: "Review agent work"},
		{ID: "agent.activity", Title: "Worktree activity"},
		{ID: "scratchpad.pick", Title: "Scratchpads", Interactive: true},
		{ID: "buffer.pick", Title: "Switch worktree", Keys: []string{"alt+w"}},
		{ID: "buffer.next", Title: "Next buffer", Keys: []string{"alt+j"}},
		{ID: "buffer.previous", Title: "Previous buffer", Keys: []string{"alt+k"}},
		{ID: "buffer.last", Title: "Return to last buffer", Keys: []string{"alt+tab"}},
		{ID: "buffer.new", Title: "New worktree / setup", Keys: []string{"alt+r"}, Mutates: true, Interactive: true},
		{ID: "buffer.remove", Title: "Remove this worktree (guarded)", Mutates: true, Interactive: true},
		{ID: "config.reload", Title: "Reload config (keeps last good on error)"},
		{ID: "sidebar.toggle", Title: "Toggle sidebar", Keys: []string{"alt+B"}},
		{ID: "sidebar.focus", Title: "Focus sidebar", Keys: []string{"alt+s"}},
		{ID: "tab.next", Title: "Next tab", Keys: []string{"alt+n"}},
		{ID: "tab.previous", Title: "Previous tab", Keys: []string{"alt+p"}},
		{ID: "tab.primary", Title: "Toggle first two tabs", Keys: []string{"alt+e"}},
		{ID: "pane.left", Title: "Focus pane left", Keys: []string{"alt+h", "alt+left"}},
		{ID: "pane.right", Title: "Focus pane right", Keys: []string{"alt+l", "alt+right"}},
		{ID: "pane.up", Title: "Focus pane above", Keys: []string{"alt+up"}},
		{ID: "pane.down", Title: "Focus pane below", Keys: []string{"alt+down"}},
		{ID: "pane.move-left", Title: "Move pane left", Keys: []string{"alt+H"}, Mutates: true},
		{ID: "pane.move-right", Title: "Move pane right", Keys: []string{"alt+L"}, Mutates: true},
		{ID: "pane.move-up", Title: "Move pane above", Keys: []string{"alt+K"}, Mutates: true},
		{ID: "pane.move-down", Title: "Move pane below", Keys: []string{"alt+J"}, Mutates: true},
		{ID: "pane.zoom", Title: "Toggle pane zoom", Keys: []string{"alt+z"}},
		{ID: "pane.copy", Title: "Scroll, select and copy terminal output", Keys: []string{"alt+c"}, Interactive: true},
		{ID: "pane.resize", Title: "Resize split", Keys: []string{"alt+R"}, Mutates: true},
		{ID: "pane.restart", Title: "Restart stopped program (resume or fresh)", Mutates: true},
		{ID: "pane.actions", Title: "Pane actions", Keys: []string{"alt+o"}},
		{ID: "pane.restore", Title: "Restore hidden terminal", Mutates: true},
		{ID: "tab.move-left", Title: "Move tab left", Mutates: true},
		{ID: "tab.move-right", Title: "Move tab right", Mutates: true},
		{ID: "pane.hide", Title: "Hide pane (keep program running)", Keys: []string{"alt+0"}, Mutates: true},
		{ID: "pane.split", Title: "Start new program or merge existing", Keys: []string{"alt+v"}, Mutates: true},
		{ID: "pane.merge", Title: "Merge a program from another tab or worktree", Keys: []string{"alt+m"}, Mutates: true},
		{ID: "pane.borrow", Title: "Borrow a program from another worktree", Keys: []string{"alt+V"}, Mutates: true},
		{ID: "pane.return", Title: "Return borrowed / merged terminal", Keys: []string{"alt+u"}, Mutates: true},
		{ID: "pane.stop", Title: "Close pane and stop program (confirm)", Keys: []string{"alt+x"}, Mutates: true},
		{ID: "pane.force-stop", Title: "Close pane and force stop program (confirm)", Mutates: true},
		{ID: "view.reconnect", Title: "Reconnect same programs"},
		{ID: "view.takeover", Title: "Take over writable view (disconnect other client)", Interactive: true},
		{ID: "actions", Title: "Action palette", Keys: []string{"alt+space"}},
		{ID: "help", Title: "Help / effective keys", Keys: []string{"alt+/"}},
		{ID: "detach", Title: "Detach (keep programs running)", Keys: []string{"alt+q", "alt+Q"}},
	}
	for slot := 1; slot <= 9; slot++ {
		actions = append(actions, clientAction{ID: actionID(fmt.Sprintf("tab.%d", slot)), Title: fmt.Sprintf("Select tab slot %d", slot), Keys: []string{fmt.Sprintf("alt+%d", slot)}})
	}
	return actions
}
func parseBinding(text string) (uv.Key, error) {
	parts := strings.Split(text, "+")
	var k uv.Key
	for _, mod := range parts[:len(parts)-1] {
		switch mod {
		case "alt":
			k.Mod |= uv.ModAlt
		case "ctrl":
			k.Mod |= uv.ModCtrl
		case "shift":
			k.Mod |= uv.ModShift
		default:
			return k, fmt.Errorf("unsupported key modifier; use alt, ctrl or shift")
		}
	}
	last := parts[len(parts)-1]
	named := map[string]rune{"space": ' ', "tab": uv.KeyTab, "enter": uv.KeyEnter, "escape": uv.KeyEscape, "left": uv.KeyLeft, "right": uv.KeyRight, "up": uv.KeyUp, "down": uv.KeyDown, "home": uv.KeyHome, "end": uv.KeyEnd, "pageup": uv.KeyPgUp, "pagedown": uv.KeyPgDown, "backspace": uv.KeyBackspace, "delete": uv.KeyDelete}
	if code, ok := named[last]; ok {
		k.Code = code
	} else if strings.HasPrefix(last, "f") && len(last) >= 2 && len(last) <= 3 {
		n, err := strconv.Atoi(last[1:])
		if err != nil || n < 1 || n > 12 {
			return k, fmt.Errorf("unsupported function key")
		}
		k.Code = uv.KeyF1 + rune(n-1)
	} else if utf8.RuneCountInString(last) == 1 {
		k.Code, _ = utf8.DecodeRuneInString(last)
		if unicode.IsControl(k.Code) {
			return k, fmt.Errorf("use a named control key")
		}
	} else {
		return k, fmt.Errorf("invalid key; use a single character, a named key or f1-f12")
	}
	return k, nil
}
func keyName(k uv.Key) string {
	if unicode.IsUpper(k.Code) {
		k.Code = unicode.ToLower(k.Code)
		k.Mod |= uv.ModShift
	}
	k.Mod &^= uv.ModCapsLock | uv.ModNumLock
	k.Text = ""
	k.ShiftedCode = 0
	k.BaseCode = 0
	return k.Keystroke()
}
func buildKeymap(config nativeconfig.Config) (*keymap, error) {
	m := &keymap{actions: actionCatalog(), keys: map[string]actionID{}}
	if config.Keyboard.Profile == "emacs" {
		for i := range m.actions {
			if m.actions[i].ID == "macro.record" {
				m.actions[i].Keys = []string{"f3"}
			}
			if m.actions[i].ID == "macro.end-or-replay" {
				m.actions[i].Keys = []string{"f4"}
			}
		}
	}
	names := []string{}
	for name := range config.Macros {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if err := workflow.Validate(config.Macros[name]); err != nil {
			return nil, err
		}
		m.actions = append(m.actions, clientAction{ID: actionID("workflow." + name), Title: "Workflow: " + name, Interactive: true})
	}
	for id := range config.Bindings {
		known := false
		for _, a := range m.actions {
			known = known || a.ID == actionID(id)
		}
		if !known {
			return nil, fmt.Errorf("unknown native action %q", id)
		}
	}
	for i := range m.actions {
		a := &m.actions[i]
		if binding, ok := config.Bindings[string(a.ID)]; ok {
			a.Keys = nil
			if binding != "" {
				a.Keys = []string{binding}
			}
		}
		for _, text := range a.Keys {
			k, err := parseBinding(text)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", a.ID, err)
			}
			name := keyName(k)
			if old, ok := m.keys[name]; ok && old != a.ID {
				return nil, fmt.Errorf("native key %q is assigned to both %s and %s", text, old, a.ID)
			}
			m.keys[name] = a.ID
		}
	}
	reachable := false
	for _, id := range m.keys {
		reachable = reachable || id == "actions" || id == "help" || id == "detach"
	}
	if !reachable {
		return nil, fmt.Errorf("keep a key for actions, help or detach so the workspace remains escapable")
	}
	if config.Keyboard.Prefix != "" {
		k, err := parseBinding(config.Keyboard.Prefix)
		if err != nil {
			return nil, err
		}
		if k.Mod&uv.ModCtrl == 0 && (k.Code < uv.KeyF1 || k.Code > uv.KeyF12) {
			return nil, fmt.Errorf("native prefix must use Control or a function key")
		}
		m.prefix = keyName(k)
		if _, ok := m.keys[m.prefix]; ok {
			return nil, fmt.Errorf("native prefix conflicts with an action key")
		}
	}
	return m, nil
}
func (u *workspaceUI) dispatch(id actionID) {
	if u.recording != nil && (id == "buffer.remove" || id == "pane.restart" || id == "pane.force-stop") {
		u.stopRecording()
		u.message = "Recording stopped: this operation has no safe recording adapter"
	}
	if u.workflowRun != nil && !u.workflowDispatch && id != "detach" && id != "macro.cancel" && id != "config.reload" {
		u.message = "A workflow is running · C-g cancels"
		return
	}
	if strings.HasPrefix(string(id), "workflow.") {
		name := strings.TrimPrefix(string(id), "workflow.")
		if def, ok := u.config.Macros[name]; ok {
			u.promptWorkflow(name, def, 1)
		}
		return
	}
	if strings.HasPrefix(string(id), "macro.") {
		u.dispatchMacro(id)
		return
	}
	if u.recording != nil && !strings.HasPrefix(string(id), "buffer.") {
		mutates := false
		for _, a := range u.keys.actions {
			if a.ID == id {
				mutates = a.Mutates
			}
		}
		if !mutates {
			for _, d := range workflow.Registry(nil).Definitions() {
				if d.Name == string(id) && len(d.ArgumentSchema["properties"].(map[string]any)) == 0 {
					defer func() {
						if !u.pending && u.menu == nil && u.draft == nil {
							u.recordAction(string(id), struct{}{}, workflow.LocalResult{WorkspaceID: u.workspace})
						}
					}()
					break
				}
			}
		}
	}
	if id == "detach" && u.workflowRun != nil {
		u.cancelWorkflow()
	}
	if u.sidebarFocused && (strings.HasPrefix(string(id), "pane.") || strings.HasPrefix(string(id), "tab.move-")) {
		u.message = "Enter selects the sidebar buffer; Escape returns to its pane"
		return
	}
	if strings.HasPrefix(string(id), "tab.") {
		if n, err := strconv.Atoi(strings.TrimPrefix(string(id), "tab.")); err == nil {
			if b := u.saved(); b != nil && n >= 1 && n <= len(b.Buffer.Tabs) {
				u.chooseTab(b.Buffer.Tabs[n-1].ID)
				u.reconcile()
			}
			return
		}
	}
	for _, a := range u.keys.actions {
		if a.ID == id && a.Mutates && u.removingID != "" && u.workspace == u.removingID && id != "buffer.new" {
			u.message = "Worktree removal in progress"
			return
		}
		if a.ID == id && a.Mutates && (u.readOnly || u.view == nil) {
			u.message = "Writable view required"
			return
		}
	}
	switch id {
	case "terminal.pick":
		u.terminalPicker()
	case "handoff.inspect":
		u.openAgentHandoff()
	case "handoff.review":
		u.reviewAgentWork()
	case "agent.activity":
		u.worktreeActivity()
	case "scratchpad.pick":
		u.openScratchpads()
	case "terminal.retire":
		if u.recording != nil {
			u.stopRecording()
		}
		u.retirePicker()
	case "pane.copy":
		u.startCopy()
	case "detach":
		if u.creating != nil && !u.detachAnyway {
			u.detachAnyway = true
			u.message = "Press detach again to leave. Worktree setup is still running. You may need to open it later"
			return
		}
		if u.removingID != "" && !u.detachAnyway {
			u.detachAnyway = true
			u.message = "Still removing a worktree. Press detach again to leave now; you may need to remove it again later"
			return
		}
		if u.longTask != "" && !u.detachAnyway {
			u.detachAnyway = true
			u.message = u.longTask + " is still running. Press detach again to leave; it finishes in the background, but the worktree is not opened or its layout forgotten"
			return
		}
		u.wantDetach = true
	case "buffer.pick":
		u.bufferPicker()
	case "buffer.next":
		u.cycleBuffer(1)
	case "buffer.previous":
		u.cycleBuffer(-1)
	case "buffer.last":
		u.lastBuffer()
	case "buffer.new":
		u.startCreate()
	case "buffer.remove":
		u.startRemove()
	case "config.reload":
		u.reloadConfig()
	case "pane.restart":
		u.restartMenu()
	case "sidebar.toggle":
		u.sidebarVisible = !u.sidebarVisible
		if !u.sidebarVisible {
			u.sidebarFocused = false
		}
		u.reconcile()
	case "sidebar.focus":
		u.sidebarVisible = true
		u.sidebarFocused = true
		u.sidebarSelection = u.workspace
		u.reconcile()
	case "tab.next":
		u.cycleTab(1)
	case "tab.previous":
		u.cycleTab(-1)
	case "tab.primary":
		if b := u.saved(); b != nil && len(b.Buffer.Tabs) > 1 {
			target := b.Buffer.Tabs[0].ID
			if u.tab == target {
				target = b.Buffer.Tabs[1].ID
			}
			u.chooseTab(target)
			u.reconcile()
		}
	case "pane.left":
		u.focusDirection('h', false)
	case "pane.right":
		u.focusDirection('l', false)
	case "pane.up":
		u.focusDirection('k', false)
	case "pane.down":
		u.focusDirection('j', false)
	case "pane.move-left":
		u.focusDirection('h', true)
	case "pane.move-right":
		u.focusDirection('l', true)
	case "pane.move-up":
		u.focusDirection('k', true)
	case "pane.move-down":
		u.focusDirection('j', true)
	case "pane.zoom":
		u.zoom = !u.zoom
		u.reconcile()
	case "pane.resize":
		t := u.currentTab()
		t.Nodes = slices.Clone(t.Nodes)
		u.draft = &t
		u.resizeChange = buffer.Change{}
		u.message = "Resize: arrows adjust nearest split; Enter saves; Esc cancels"
	case "pane.actions":
		u.paneMenu()
	case "pane.restore":
		u.restorePicker()
	case "tab.move-left":
		u.reorderTab(-1)
	case "tab.move-right":
		u.reorderTab(1)
	case "pane.hide":
		a := u.args()
		a.Change = buffer.Change{Operation: "hide", TabID: u.tab, PaneID: u.focus}
		u.submit("pane.edit", a, "")
	case "pane.split":
		u.splitMenu(splitPrograms)
	case "pane.merge":
		u.splitMenu(mergePrograms)
	case "pane.borrow":
		u.splitMenu(borrowPrograms)
	case "pane.return":
		u.returnPane()
	case "pane.stop":
		u.confirmStop(false)
	case "pane.force-stop":
		u.confirmStop(true)
	case "view.reconnect":
		u.claimView()
		u.reconcile()
	case "view.takeover":
		if u.readOnly {
			u.message = "Read-only attachment cannot take over a writer"
			return
		}
		summary := []string{"Programs keep running.", u.workspaceLabel(u.workspace)}
		u.menu = confirmation("Disconnect the other writer?", summary, nil, menuItem{
			label: "Take over input for this buffer",
			run:   func() { u.claimViewWithTakeover(true); u.reconcile() },
		})
	case "actions":
		u.actionMenu(false)
	case "help":
		u.help()
	}
}

var keyHintModifiers = strings.NewReplacer("alt+", "M-", "ctrl+", "C-", "shift+", "S-")

func (u *workspaceUI) keyHint(id actionID) string {
	if u.keys != nil {
		for _, a := range u.keys.actions {
			if a.ID == id && len(a.Keys) > 0 {
				return keyHintModifiers.Replace(a.Keys[0])
			}
		}
	}
	return "palette"
}
