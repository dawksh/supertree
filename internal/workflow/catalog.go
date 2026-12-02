// Package workflow compiles bounded declarative workspace workflows. Execution
// belongs to the human client; this package never reads or writes a terminal.
package workflow

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/dawksh/supertree/internal/command"
)

type CreateArgs struct {
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	Base       string `json:"base,omitempty"`
}
type WorkspaceArgs struct {
	WorkspaceID string `json:"workspace_id"`
}
type OpenArgs struct {
	WorkspaceID string `json:"workspace_id"`
	// Omission retains the configured initial tabs. A nonempty selection
	// preserves the starting tabs chosen while recording worktree creation.
	Tabs []string `json:"tabs,omitempty"`
}
type ProgramArgs struct {
	Program string `json:"program"`
	Axis    string `json:"axis,omitempty"`
}
type BorrowArgs struct {
	WorkspaceID string `json:"workspace_id"`
	Program     string `json:"program"`
	Axis        string `json:"axis,omitempty"`
}
type TerminalArgs struct {
	TerminalID string `json:"terminal_id"`
}
type ResizeArgs struct {
	Axis  string `json:"axis"`
	Ratio int    `json:"ratio"`
}
type TreeResult struct {
	WorkspaceID string `json:"workspace_id"`
	Path        string `json:"path"`
}
type TerminalResult struct {
	WorkspaceID string `json:"workspace_id"`
	TerminalID  string `json:"terminal_id"`
}
type LocalResult struct {
	WorkspaceID string `json:"workspace_id"`
}

// Invoke bridges the typed catalog to the existing client dispatcher. Request
// IDs travel separately from saved arguments; view tokens and launch argv never
// become workflow data. All mutating adapters call the normal core operations.
type Invoke func(context.Context, string, json.RawMessage) (json.RawMessage, error)

func register[A, R any](r *command.Registry, name string, effects []string, invoke Invoke) {
	err := command.Register(r, command.Definition{Name: name, Version: 1, Description: name, Recordable: true, Repeatable: true, Effects: effects}, func(ctx context.Context, a A) (R, error) {
		var result R
		if invoke == nil {
			return result, fmt.Errorf("workflow has no executing client")
		}
		raw, err := json.Marshal(a)
		if err != nil {
			return result, err
		}
		out, err := invoke(ctx, name, raw)
		if len(out) > 0 {
			decodeErr := json.Unmarshal(out, &result)
			if err == nil {
				err = decodeErr
			}
		}
		return result, err
	})
	if err != nil {
		panic(err)
	} // All catalog types are concrete, checked at build/test.
}

func Registry(invoke Invoke) *command.Registry {
	r := command.New()
	register[CreateArgs, TreeResult](r, "workspace.create", []string{"worktree.create"}, invoke)
	register[OpenArgs, TreeResult](r, "workspace.open", []string{"terminal.launch", "client.focus"}, invoke)
	register[WorkspaceArgs, TreeResult](r, "workspace.focus", []string{"client.focus"}, invoke)
	register[ProgramArgs, TerminalResult](r, "program.start", []string{"terminal.launch"}, invoke)
	register[ProgramArgs, TerminalResult](r, "pane.merge", []string{"terminal.placement"}, invoke)
	register[BorrowArgs, TerminalResult](r, "pane.borrow", []string{"terminal.placement"}, invoke)
	register[ProgramArgs, TerminalResult](r, "program.restore", []string{"terminal.placement"}, invoke)
	register[ProgramArgs, TerminalResult](r, "program.focus", []string{"client.focus"}, invoke)
	register[TerminalArgs, TerminalResult](r, "terminal.focus", []string{"client.focus"}, invoke)
	register[ResizeArgs, LocalResult](r, "layout.resize", []string{"terminal.placement"}, invoke)
	for _, id := range []string{"buffer.next", "buffer.previous", "buffer.last", "tab.next", "tab.previous", "tab.primary", "pane.left", "pane.right", "pane.up", "pane.down", "pane.zoom", "sidebar.toggle"} {
		register[struct{}, LocalResult](r, id, []string{"client.focus"}, invoke)
	}
	for _, id := range []string{"pane.hide", "pane.return", "pane.move-left", "pane.move-right", "pane.move-up", "pane.move-down", "tab.move-left", "tab.move-right"} {
		register[struct{}, LocalResult](r, id, []string{"terminal.placement"}, invoke)
	}
	register[struct{}, LocalResult](r, "pane.stop", []string{"terminal.stop", "terminal.placement"}, invoke)
	for n := 1; n <= 9; n++ {
		register[struct{}, LocalResult](r, fmt.Sprintf("tab.%d", n), []string{"client.focus"}, invoke)
	}
	return r
}
