package muxui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workflow"
)

func TestRecordingOnlyCapturesSemanticActionsAndNamedRecipes(t *testing.T) {
	u := navigationFixture()
	p := &livePane{queue: make(chan paneInput, 16)}
	u.panes[u.focus] = p
	u.startRecording()
	u.key(uv.Key{Code: 'a', Text: "PRIVATE_TERMINAL_TEXT"})
	u.key(uv.Key{Code: 'c', Mod: uv.ModCtrl})
	u.dispatch("tab.2")
	a := core.PaneArgs{WorkspaceID: "a", RequestID: "new", Recipe: "tests", View: "PRIVATE_VIEW_TOKEN", Definition: &terminal.Definition{Args: []string{"PRIVATE_ARGV"}, Environment: map[string]string{"SECRET": "PRIVATE_ENV"}}}
	complete := u.recordSubmission("pane.split", a)
	complete(nil)
	u.stopRecording()
	raw, _ := json.Marshal(u.lastWorkflow)
	for _, secret := range []string{"PRIVATE_TERMINAL_TEXT", "PRIVATE_VIEW_TOKEN", "PRIVATE_ARGV", "PRIVATE_ENV"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("captured private input", secret)
		}
	}
	if len(u.lastWorkflow.Steps) != 2 || u.lastWorkflow.Steps[0].Action != "tab.2" || u.lastWorkflow.Steps[1].Action != "program.start" {
		t.Fatal("lost semantic recording", string(raw))
	}

	u.startRecording()
	u.dispatch("tab.1")
	a.Recipe = ""
	u.recordSubmission("pane.split", a)(nil)
	if u.recording != nil || len(u.lastWorkflow.Steps) != 1 || u.lastWorkflow.Steps[0].Action != "tab.1" {
		t.Fatal("recording should stop before an agent launch without a configured recipe")
	}
}
func TestStopRecordingWaitsForAcknowledgedOperation(t *testing.T) {
	u := navigationFixture()
	u.startRecording()
	u.pending = true
	u.stopRecording()
	if !u.recordStopPending || u.recording == nil || len(u.lastWorkflow.Steps) != 0 {
		t.Fatal("froze recording before acknowledgement")
	}
	u.recordAction("pane.hide", struct{}{}, workflow.LocalResult{WorkspaceID: "a"})
	u.pending = false
	u.recordStopPending = false
	u.stopRecording()
	if len(u.lastWorkflow.Steps) != 1 {
		t.Fatal("pending step was lost")
	}
}

func TestFailedRecordedActionStopsBeforeLaterActions(t *testing.T) {
	u := navigationFixture()
	u.startRecording()
	u.recordAction("pane.zoom", struct{}{}, workflow.LocalResult{WorkspaceID: "a"})
	complete := u.recordSubmission("pane.split", core.PaneArgs{Recipe: "tests"})
	complete(fmt.Errorf("reply lost; delivery uncertain"))
	u.dispatch("tab.2")
	if u.recording != nil || len(u.lastWorkflow.Steps) != 1 || !strings.Contains(u.message, "uncertain") {
		t.Fatal("recording continued through an uncertain effect")
	}
}

func TestRecordingSelectorsOnlyReplaceIdentityArguments(t *testing.T) {
	u := navigationFixture()
	u.startRecording()
	u.recordAction("workspace.create", workflow.CreateArgs{Repository: "/repo", Branch: "new", Base: "main"}, workflow.TreeResult{WorkspaceID: "matching-text", Path: "/repo/new"})
	u.recordAction("program.start", workflow.ProgramArgs{Program: "matching-text"}, workflow.TerminalResult{WorkspaceID: "matching-text", TerminalID: "term"})
	if got := u.recording.Steps[1].Args["program"]; got != "matching-text" {
		t.Fatal("rewrote a literal recipe as an identity selector", got)
	}
}
func TestEmacsProfileIsOptInAndMacroBindingsAreConfigurable(t *testing.T) {
	keys, err := buildKeymap(nativeconfig.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if keys.keys[keyName(uv.Key{Code: uv.KeyF3})] != "" || keys.keys[keyName(uv.Key{Code: uv.KeyF4})] != "" {
		t.Fatal("default stole editor function keys")
	}
	keys, err = buildKeymap(nativeconfig.Config{Keyboard: nativeconfig.Keyboard{Profile: "emacs"}, Bindings: map[string]string{"macro.record": "ctrl+r"}})
	if err != nil || keys.keys[keyName(uv.Key{Code: 'r', Mod: uv.ModCtrl})] != "macro.record" || keys.keys[keyName(uv.Key{Code: uv.KeyF4})] != "macro.end-or-replay" {
		t.Fatal("profile/binding precedence", err)
	}
}
func TestRunningWorkflowSuppressesChildInputAndCancelKeepsPrograms(t *testing.T) {
	u := navigationFixture()
	p := &livePane{queue: make(chan paneInput, 16)}
	u.panes[u.focus] = p
	ctx, cancel := context.WithCancel(context.Background())
	u.workflowRun = &clientWorkflow{cancel: cancel}
	u.key(uv.Key{Code: 'x', Text: "private"})
	u.key(uv.Key{Code: 'w', Mod: uv.ModAlt})
	if len(p.queue) != 0 || u.menu != nil {
		t.Fatal("workflow input reached a program or changed navigation")
	}
	u.key(uv.Key{Code: 'g', Mod: uv.ModCtrl})
	if ctx.Err() == nil || len(p.queue) != 0 || u.panes[u.focus] != p {
		t.Fatal("cancel killed or typed into a program")
	}
}
func TestExitedPaneInputAndResizeKeepFinalScreenCopyable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dir := filepath.Join(t.TempDir(), "host")
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- terminal.ServeReady(ctx, dir, func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("host not ready")
	}
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	hello, err := terminal.Call(ctx, dir, terminal.Request{Op: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	l := terminal.Launch{RequestID: "short", TerminalID: "short", Generation: 1, Definition: terminal.Definition{WorkspaceID: "tree", Executable: "/bin/sh", Args: []string{"-c", "printf FINAL_SCREEN; exit 0"}, Directory: dir, Environment: map[string]string{"PATH": "/bin:/usr/bin"}, Columns: 80, Rows: 24}}
	if _, err = terminal.Call(ctx, dir, terminal.Request{Op: "ensure", Epoch: hello.Status.Epoch, Launch: &l}); err != nil {
		t.Fatal(err)
	}
	paneCtx, paneCancel := context.WithCancel(ctx)
	p := &livePane{ctx: paneCtx, cancel: paneCancel, target: terminal.Target{TerminalID: "short", Generation: 1}, queue: make(chan paneInput, 8), done: make(chan struct{})}
	go p.run(dir, "", false, make(chan struct{}, 1), nil)
	defer func() { paneCancel(); <-p.done }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s, _, err, _ := p.read()
		if err != nil {
			t.Fatal(err)
		}
		if s != nil && s.Info.State == "exited" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no final screen")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !p.resize(100, 30) {
		t.Fatal("resize queue")
	}
	for {
		s, g, err, ready := p.read()
		if err != nil {
			t.Fatal(err)
		}
		if ready && s != nil && s.Screen.Geometry >= g {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("exited resize hid final screen")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Known exited panes discard both keys and paste without closing the stream.
	p.queue <- paneInput{key: &uv.Key{Code: 'x', Text: "x"}}
	p.queue <- paneInput{text: "pasted after exit", paste: true}
	if err := p.quiesce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err, _ := p.read(); err != nil {
		t.Fatal("input hid final output", err)
	}
	// Also cover input accepted before the final snapshot reaches the client.
	p.mu.Lock()
	stale := *p.snapshot
	stale.Info.State = "running"
	p.snapshot = &stale
	p.mu.Unlock()
	p.queue <- paneInput{text: "racing exit", paste: true}
	if err := p.quiesce(ctx); err != nil {
		t.Fatal(err)
	}
	for {
		s, _, err, _ := p.read()
		if err != nil {
			t.Fatal("exit racing input hid final output", err)
		}
		if s.Info.State == "exited" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("final snapshot not refreshed after exit raced input")
		}
		time.Sleep(10 * time.Millisecond)
	}
	u := navigationFixture()
	u.ctx, u.hostDir = ctx, dir
	u.panes[u.focus] = p
	u.dispatch("pane.copy")
	if u.copy == nil || len(u.requests) != 1 {
		t.Fatal("retained output cannot be opened for copy", u.message)
	}
	reply := (<-u.requests)()
	if reply.copy.err != nil {
		t.Fatal(reply.copy.err)
	}
	u.copy.loaded(reply.copy.history)
	if !strings.Contains(u.copy.selected(), "FINAL_SCREEN") {
		t.Fatal("retained output missing from copy", u.copy.selected())
	}
	clipboard, err := os.CreateTemp(t.TempDir(), "clipboard")
	if err != nil {
		t.Fatal(err)
	}
	defer clipboard.Close()
	u.outer = &outer{output: clipboard}
	u.copyKey(uv.Key{Code: 'y'})
	if u.copy != nil || !strings.Contains(u.message, "Copy sent") {
		t.Fatal("final output could not be copied", u.message)
	}
}

func TestWorkflowCloseUsesNormalDefaultCancelConfirmation(t *testing.T) {
	u := navigationFixture()
	u.panes[u.focus] = &livePane{target: terminal.Target{TerminalID: "test", Generation: 1}}
	req := &workflowRequest{ctx: context.Background(), call: workflow.Call{ID: "run-step", Action: "pane.stop", Args: json.RawMessage(`{}`)}, done: make(chan workflowResponse, 1), issued: true}
	u.workflowStep = req
	if err := u.executeWorkflow(req); err != nil {
		t.Fatal(err)
	}
	if u.menu == nil || u.menu.items[0].label != "Cancel" || len(u.requests) != 0 {
		t.Fatal("macro bypassed close confirmation")
	}
	u.pickerKey(uv.Key{Code: uv.KeyEnter})
	if result := <-req.done; result.err == nil || len(u.requests) != 0 {
		t.Fatal("default confirmation stopped a program")
	}
}

func TestWorkflowConfirmationsCancelWithControlCIncludingDetails(t *testing.T) {
	for _, action := range []string{"pane.stop", "workspace.create"} {
		for _, details := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/details=%v", action, details), func(t *testing.T) {
				u := navigationFixture()
				u.panes[u.focus] = &livePane{target: terminal.Target{TerminalID: "test", Generation: 1}, queue: make(chan paneInput, 8)}
				u.workflowRun = &clientWorkflow{}
				args := json.RawMessage(`{}`)
				if action == "workspace.create" {
					args = json.RawMessage(`{"repository":"/repo","branch":"new","base":"main"}`)
				}
				req := &workflowRequest{ctx: context.Background(), call: workflow.Call{ID: "run-step", Action: action, Args: args}, done: make(chan workflowResponse, 1), issued: true}
				u.workflowStep = req
				if err := u.executeWorkflow(req); err != nil {
					t.Fatal(err)
				}
				if u.menu == nil {
					t.Fatal("confirmation missing")
				}
				if details {
					u.key(uv.Key{Code: uv.KeyTab})
					if !u.menu.inspect {
						t.Fatal("confirmation details unavailable")
					}
				}
				u.key(uv.Key{Code: 'c', Mod: uv.ModCtrl})
				if u.menu != nil || u.workflowStep != nil || len(u.requests) != 0 || len(u.panes[u.focus].queue) != 0 {
					t.Fatal("cancellation left a pending confirmation or issued work")
				}
				select {
				case result := <-req.done:
					if result.err == nil || !strings.Contains(result.err.Error(), "cancelled") {
						t.Fatal("workflow confirmation did not report cancellation", result.err)
					}
				default:
					t.Fatal("workflow is still awaiting its confirmation")
				}
			})
		}
	}
}

func TestTerminalInventoryIncludesHiddenStoppedAndBorrowedPrograms(t *testing.T) {
	u := navigationFixture()
	u.readOnly = true
	saved := u.saved()
	saved.Buffer.Terminals = []buffer.Terminal{{ID: "aagent"}, {ID: "aeditor"}, {ID: "ashell"}, {ID: "hidden"}}
	saved.Buffer.Tabs = append(saved.Buffer.Tabs, buffer.Tab{ID: "borrowed", Root: "borrowed-pane", Nodes: []buffer.Node{{ID: "borrowed-pane", Kind: "pane", TerminalID: "bborrowed", LoanID: "loan"}}})
	u.data.Host.Terminals = []terminal.Info{{TerminalID: "ashell", State: "exited"}, {TerminalID: "hidden", State: "running"}}
	u.terminalPicker()
	if len(u.menu.items) != 5 {
		t.Fatal("inventory omitted or duplicated a program", len(u.menu.items))
	}
	hidden, stopped, borrowed := false, false, false
	for _, item := range u.menu.items {
		switch {
		case item.detail == "hidden":
			hidden = strings.Contains(item.meta, "hidden") && item.disabled != ""
		case strings.HasPrefix(item.detail, "ashell "):
			stopped = item.meta == "exited" && item.disabled == ""
		case strings.HasPrefix(item.detail, "bborrowed "):
			borrowed = true
		}
	}
	if !hidden || !stopped || !borrowed || len(u.requests) != 0 {
		t.Fatal("inventory lost lifecycle state or tried to mutate a read-only buffer", hidden, stopped, borrowed)
	}
}
