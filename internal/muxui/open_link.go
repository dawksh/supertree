package muxui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/terminal"
)

type browserFailed struct{}

func webTarget(ref string) bool {
	return len(ref) >= 4 && strings.EqualFold(ref[:4], "http") && terminal.ValidLinkURL(ref)
}

// Only a local user click may launch the desktop opener. SSH clients use
// the hyperlink rendered by their own terminal, never a remote browser.
func (o *outer) openWeb(target string) string {
	if !webTarget(target) {
		return "Unsupported web link"
	}
	if os.Getenv("SSH_TTY") != "" || os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_CLIENT") != "" {
		return "Use your terminal’s link shortcut over SSH"
	}
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	cmd := exec.Command(name, target)
	if err := cmd.Start(); err != nil {
		return "Could not start the browser · use your terminal’s link shortcut"
	}
	go func() {
		if cmd.Wait() != nil {
			select {
			case o.events <- browserFailed{}:
			case <-o.ctx.Done():
			}
		}
	}()
	return ""
}

type fileOpener struct {
	config                     *nativeconfig.Config
	workspace, root, directory string
	readOnly                   bool
}

// A miss on ordinary text must fall through to the usual pane click.
func (f fileOpener) prepare(ctx context.Context, ref string) (foregroundEdit, string) {
	loc, ok := parseFileLocation(ref)
	if !ok {
		return nil, ""
	}
	resolved, ok := loc.resolve(f.root, f.directory)
	if !ok {
		if fileURL(ref) || loc.diagnostic() {
			return nil, "Linked file not found"
		}
		return nil, ""
	}
	if f.readOnly {
		return nil, "A writable view is required to edit files"
	}
	if f.config == nil { // Standalone attach has no workspace config in memory.
		config, err := nativeconfig.Load("")
		if err != nil {
			return nil, "Could not load the editor configuration"
		}
		f.config = &config
	}
	editor, err := configuredEditor(*f.config, f.workspace, f.root)
	if err != nil {
		return nil, err.Error()
	}
	return func(input, output *os.File) string {
		if err := runEditor(ctx, editor, input, output, resolved.args(editor.Executable)...); err != nil {
			return "Could not open the file in the configured editor"
		}
		return ""
	}, ""
}

// A link takes priority over click-to-focus. Ordinary clicks keep the
// existing pane binding, and a drag remains a selection.
func (u *workspaceUI) followLink(e uv.Event) bool {
	o := u.outer
	ref := o.clickedLink(e)
	if ref == "" || u.menu != nil || u.draft != nil || u.sidebarFocused || u.prefixPending || u.workflowRun != nil || u.pending {
		return false
	}
	s := o.drag
	var id string
	if p := s.pane; p != nil {
		if u.copy != nil || u.panes[p.placement.PaneID] != p {
			return false
		}
		id = p.placement.TerminalID
	} else if s.history != nil && u.copy != nil && u.copy.history == s.history && !u.copy.searching {
		id = s.history.TerminalID
	} else {
		return false
	}
	var msg string
	if webTarget(ref) {
		msg = o.openWeb(ref)
	} else {
		checkout, ok := u.workspaces[u.terminalInfo(id).WorkspaceID]
		if !ok {
			return false
		}
		cwd := s.directory
		if cwd == "" { // A host predating link support has no launch directory.
			cwd = filepath.Join(checkout.Path, u.config.Programs[u.data.Recipes[id]].Cwd)
		}
		opener := fileOpener{config: &u.config, workspace: checkout.ID, root: checkout.Path, directory: cwd, readOnly: u.readOnly || u.view == nil}
		u.foregroundEdit, msg = opener.prepare(u.ctx, ref)
		if u.foregroundEdit == nil && msg == "" {
			return false
		}
	}
	o.drag = nil
	u.press = panePress{}
	u.showMessage(msg)
	return true
}

func (u *workspaceUI) showMessage(msg string) {
	if u.copy != nil {
		u.copy.message = msg
	} else {
		u.message = msg
	}
}
