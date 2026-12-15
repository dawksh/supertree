package muxui

import (
	"path/filepath"
	"testing"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/terminal"
)

func TestOnlyRestoreStoppedOriginalTabsWithWriter(t *testing.T) {
	u := lifecycleFixture(t)
	u.view.Claim.WorkspaceID = "a"
	u.config.Programs["task"] = nativeconfig.Program{Role: "custom"}
	u.saved().Buffer.Tabs = []buffer.Tab{
		{ID: "tab_open_0", Name: "agent", Nodes: []buffer.Node{
			{ID: "pane_open_0", Kind: "pane", TerminalID: "agent"},
			{ID: "extra", Kind: "pane", TerminalID: "split"},
		}},
		{ID: "tab_open_1", Name: "shell", Nodes: []buffer.Node{{ID: "pane_open_1", Kind: "pane", TerminalID: "shell"}}},
		{ID: "tab_open_2", Name: "task", Nodes: []buffer.Node{{ID: "pane_open_2", Kind: "pane", TerminalID: "task"}}},
	}
	u.data.Recipes = map[string]string{"split": "agent", "hidden": "shell"}
	for _, id := range []string{"agent", "shell", "task", "hidden", "split"} {
		u.data.Host.Terminals = append(u.data.Host.Terminals, terminal.Info{WorkspaceID: "a", TerminalID: id, Generation: 3, State: "exited"})
	}
	u.data.Host.Terminals[1].State = "lost"
	if got := u.stoppedTabs(); len(got) != 2 || got[0].recipe != "agent" || got[1].target != (terminal.Target{TerminalID: "shell", Generation: 3}) {
		t.Fatalf("unexpected restore targets %+v", got)
	}
	u.readOnly = true
	if got := u.stoppedTabs(); len(got) != 0 {
		t.Fatalf("read-only restarted %+v", got)
	}
	u.readOnly = false
	u.view.Claim.WorkspaceID = "b"
	if got := u.stoppedTabs(); len(got) != 0 {
		t.Fatalf("wrong view restarted %+v", got)
	}
	u.view.Claim.WorkspaceID = "a"
	u.data.Host.Terminals[4].State = "running"
	u.saved().Buffer.Tabs[1].Nodes[0].LoanID = "loan"
	if got := u.stoppedTabs(); len(got) != 0 {
		t.Fatalf("active agent split or borrowed shell restarted %+v", got)
	}
	u.data.Host.Terminals[4].State = "exited"
	delete(u.config.Programs, "agent")
	u.saved().Buffer.Tabs[1].Nodes[0].LoanID = ""
	u.data.Host.Terminals[1].WorkspaceID = "b"
	if got := u.stoppedTabs(); len(got) != 0 {
		t.Fatalf("missing recipe or wrong owner restarted %+v", got)
	}
}

func TestRememberLastSelectionOnlyForMatchingWorktree(t *testing.T) {
	u := lifecycleFixture(t)
	u.hostDir = filepath.Join(t.TempDir(), "native-host")
	u.view.Claim.WorkspaceID = "a"
	u.saveSelection()
	u.readOnly = true
	u.focus = "left"
	u.saveSelection()
	u.workspace = "b"
	if got := u.lastSelection(); got != "" {
		t.Fatalf("used another worktree's selection: %s", got)
	}
	u.workspace = "a"
	u.tab, u.focus = "", ""
	u.chooseTab(u.lastSelection())
	if u.tab != "agent" || u.focus != "right" {
		t.Fatalf("restored %s/%s", u.tab, u.focus)
	}
	u.saved().Buffer.Tabs = u.saved().Buffer.Tabs[1:]
	u.tab, u.focus = "", ""
	u.chooseTab(u.lastSelection())
	if u.tab != "shell" || u.focus != "shell-pane" {
		t.Fatalf("stale selection %s/%s", u.tab, u.focus)
	}
}
