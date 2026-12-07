package muxui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
)

func (u *workspaceUI) openScratchpads() {
	id := u.workspace
	root := u.scratchpadDraftRoot()
	u.loadPicker("Scratchpads", func(ctx context.Context) (func(), error) {
		var notes []core.ScratchpadInfo
		if err := scratchpadCall(ctx, u.socket, "scratchpad.list", core.InspectArgs{WorkspaceID: id}, &notes); err != nil {
			return nil, err
		}
		drafts, err := listScratchpadDrafts(root, notes)
		return func() { u.showScratchpads(notes, drafts) }, err
	})
}

func (u *workspaceUI) showScratchpads(notes []core.ScratchpadInfo, drafts []scratchpadDraft) {
	writable := !u.readOnly && u.view != nil
	items := make([]menuItem, 0, len(notes)+len(drafts)+1)
	for _, note := range notes {
		open := func() { u.readScratchpad(note.ID) }
		if writable {
			open = func() { u.startScratchpadEdit(note.ID, "") }
		}
		items = append(items, menuItem{label: note.Title, detail: note.ID, run: open})
	}
	if writable {
		for _, draft := range drafts {
			items = append(items, menuItem{label: "Recover " + draft.title, run: func() { u.confirmScratchpadRecovery(draft) }})
		}
		items = append(items, menuItem{label: "New scratchpad…", run: u.nameScratchpad})
	}
	u.message = ""
	u.menu = &picker{title: "Scratchpads", items: items, empty: "No scratchpads in this worktree"}
}

func (u *workspaceUI) nameScratchpad() {
	p := &picker{title: "Name the scratchpad", back: u.openScratchpads}
	p.free = func(value string) {
		title := strings.TrimSpace(value)
		if title == "" || len(title) > core.ScratchpadTitleLimit || strings.IndexFunc(title, unicode.IsControl) >= 0 {
			p.notice = "Enter a single-line title of up to 128 bytes"
			u.menu = p
			return
		}
		u.startScratchpadEdit("pad_"+requestID(), title)
	}
	u.menu = p
}

func (u *workspaceUI) readScratchpad(id string) {
	args := core.ScratchpadArgs{WorkspaceID: u.workspace, ID: id}
	u.loadPicker("Scratchpads", func(ctx context.Context) (func(), error) {
		var note core.Scratchpad
		err := scratchpadCall(ctx, u.socket, "scratchpad.read", args, &note)
		return func() {
			u.menu = &picker{title: "Scratchpad", inspect: true, items: []menuItem{{label: note.Title, detail: note.Text}}, back: u.openScratchpads}
		}, err
	})
}

func (u *workspaceUI) startScratchpadEdit(id, title string) {
	if u.readOnly || u.view == nil || u.pending {
		u.message = "Editing a scratchpad needs an idle writable view"
		return
	}
	editor, err := u.scratchpadEditor()
	if err != nil {
		u.message = err.Error()
		return
	}
	args := core.ScratchpadArgs{WorkspaceID: u.workspace, ID: id}
	root := u.scratchpadDraftRoot()
	u.loadPicker("Scratchpads", func(ctx context.Context) (func(), error) {
		var note core.Scratchpad
		var err error
		if title != "" {
			err = scratchpadCall(ctx, u.socket, "scratchpad.create", core.ScratchpadCreate{WorkspaceID: args.WorkspaceID, ID: args.ID, Title: title}, &note)
		} else {
			err = scratchpadCall(ctx, u.socket, "scratchpad.read", args, &note)
		}
		return func() {
			if u.view == nil || u.pending {
				u.message = "Editing a scratchpad needs an idle writable view"
				return
			}
			u.scratchpadEdit = &scratchpadEdit{note: note, args: args, root: root, editor: editor}
		}, err
	})
}

func (u *workspaceUI) scratchpadEditor() (terminal.Definition, error) {
	checkout := u.workspaces[u.workspace]
	for _, names := range [][]string{u.config.TabOrder(), u.config.Names()} {
		for _, name := range names {
			if u.config.Programs[name].Role == "editor" {
				return u.config.Resolve(name, checkout.ID, checkout.Path)
			}
		}
	}
	return terminal.Definition{}, errors.New("Configure an editor recipe to edit scratchpads")
}

func (u *workspaceUI) scratchpadDraftRoot() string {
	return filepath.Join(filepath.Dir(u.hostDir), "next", "scratchpad-drafts", u.workspace)
}

func (u *workspaceUI) confirmScratchpadRecovery(draft scratchpadDraft) {
	u.menu = &picker{title: "Recover as a new scratchpad?", choicesOnly: true, summary: []string{draft.title}, back: u.openScratchpads,
		items: []menuItem{{label: "Save a copy", run: func() { u.recoverScratchpad(draft) }}, {label: "Cancel", run: u.openScratchpads}}}
}

func (u *workspaceUI) recoverScratchpad(draft scratchpadDraft) {
	if u.readOnly || u.view == nil || u.pending {
		u.message = "Recovering a scratchpad needs an idle writable view"
		return
	}
	id := u.workspace
	u.loadPicker("Scratchpads", func(ctx context.Context) (func(), error) {
		lock, err := lockScratchpadDraft(draft.dir, 0)
		if err != nil {
			return nil, err
		}
		defer lock.Close()
		text, err := readScratchpadDraft(draft.dir)
		if err != nil {
			return nil, err
		}
		title := draft.title + " (recovered)"
		if len(title) > core.ScratchpadTitleLimit {
			title = "Recovered scratchpad"
		}
		// An interrupted reply can be retried without creating another copy.
		noteID := fmt.Sprintf("pad_%x", shaRequest(filepath.Base(draft.dir)))
		args := core.ScratchpadCreate{WorkspaceID: id, ID: noteID, Title: title, Text: text}
		var saved core.Scratchpad
		if err = scratchpadCall(ctx, u.socket, "scratchpad.create", args, &saved); err != nil {
			return nil, err
		}
		err = os.RemoveAll(draft.dir)
		return func() { u.message = "Scratchpad recovered" }, err
	})
}

func scratchpadCall(ctx context.Context, socket, method string, args, result any) error {
	raw, err := json.Marshal(args)
	if err != nil {
		return err
	}
	data, err := rpc.Call(ctx, socket, method, raw, rpc.Meta{Actor: "native-ui"})
	if err != nil {
		return err
	}
	return json.Unmarshal(data, result)
}
