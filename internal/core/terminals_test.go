package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/store"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workspace"
)

func TestNativeLaunchIntentSurvivesControlRestartAndPendingReply(t *testing.T) {
	options, repo := fixture(t)
	rejectLegacyTools(t)
	dir := filepath.Join(options.StateDir, "native-host")
	hostCtx, cancelHost := context.WithCancel(context.Background())
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- terminal.ServeReady(hostCtx, dir, func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("host startup")
	}
	defer func() {
		cancelHost()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	ctx := context.Background()
	c, err := core.OpenNative(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if c != nil {
			c.Close()
		}
	}()
	snapshot, _ := c.Snapshot("")
	workspaceID := snapshot.Workspaces[0].ID
	args := core.TerminalLaunchArgs{RequestID: "human-start", Definition: terminal.Definition{WorkspaceID: workspaceID, Executable: "/bin/sh", Args: []string{"-c", `printf x >> launch-count; exec sleep 60`}, Directory: repo, Environment: map[string]string{"PATH": "/usr/bin:/bin", "PRIVATE_TOKEN": "test-private-value"}, Columns: 80, Rows: 24}}
	r := nativeRegistry(t, c)
	const n = 8
	results := make(chan terminal.Info, n)
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			value, err := callNative(ctx, r, "terminal.launch", args)
			if err != nil {
				errs <- err
				return
			}
			results <- value.(terminal.Info)
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	var original terminal.Info
	for info := range results {
		if original.PID != 0 && original.PID != info.PID {
			t.Fatal("concurrent intents duplicated terminal")
		}
		original = info
	}
	if original.PID == 0 {
		t.Fatal("no terminal launched")
	}
	// Hiding and restoring a display is metadata only, including for a live
	// program. Its identity, generation, cwd and process survive both edits.
	doc := buffer.Document{Version: 1, WorkspaceID: workspaceID, Terminals: []buffer.Terminal{{ID: original.TerminalID}}, Tabs: []buffer.Tab{{ID: "agent", Name: "Codex", Root: "pane", Nodes: []buffer.Node{{ID: "pane", Kind: "pane", TerminalID: original.TerminalID}}}}, Loans: []buffer.Loan{}}
	if _, err := callNative(ctx, r, "buffer.save", core.BufferSave{Edits: []core.BufferEdit{{Buffer: doc}}}); err != nil {
		t.Fatal(err)
	}
	for i, change := range []buffer.Change{
		{Operation: "hide", TabID: "agent", PaneID: "pane"},
		{Operation: "place", TabID: "agent", PaneID: "restored", TerminalID: original.TerminalID},
	} {
		if _, err := callNative(ctx, r, "buffer.edit", core.BufferChange{WorkspaceID: workspaceID, ExpectedRevision: int64(i + 1), Change: change}); err != nil {
			t.Fatal(err)
		}
		status, err := terminal.Call(ctx, dir, terminal.Request{Op: "inspect", Epoch: original.HostEpoch, Target: &terminal.Target{TerminalID: original.TerminalID, Generation: original.Generation}})
		if err != nil || status.Info.PID != original.PID || status.Info.State != "running" {
			t.Fatal("display edit stopped or replaced a live program")
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		b, _ := os.ReadFile(filepath.Join(repo, "launch-count"))
		if string(b) == "x" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("launch marker")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err = c.Close(); err != nil {
		t.Fatal(err)
	}
	c = nil
	// Simulate the controller losing its final receipt commit after the host
	// has spawned: its durable intent remains pending across a control restart.
	s, err := store.Open(options.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := s.Documents(ctx, "native-terminal-intent-v1")
	if err != nil || len(docs) != 1 {
		t.Fatal("missing durable intent")
	}
	var intent map[string]any
	if err = json.Unmarshal(docs[0].Data, &intent); err != nil {
		t.Fatal(err)
	}
	intent["complete"] = false
	if _, err = s.PutDocument(ctx, "native-terminal-intent-v1", docs[0].ID, intent, docs[0].Revision); err != nil {
		t.Fatal(err)
	}
	s.Close()
	c, err = core.OpenNative(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	r = nativeRegistry(t, c)
	value, err := callNative(ctx, r, "terminal.launch", args)
	if err != nil {
		t.Fatal(err)
	}
	reconciled := value.(terminal.Info)
	if reconciled.PID != original.PID || reconciled.Generation != 1 || reconciled.HostEpoch != original.HostEpoch {
		t.Fatal("control restart replaced program")
	}
	b, _ := os.ReadFile(filepath.Join(repo, "launch-count"))
	if string(b) != "x" {
		t.Fatal("pending intent replayed")
	}
	args.Definition.Args = []string{"-c", "exit 0"}
	if _, err = callNative(ctx, r, "terminal.launch", args); err == nil {
		t.Fatal("request ID reused with changed definition")
	}
	action := core.TerminalActionArgs{WorkspaceID: workspaceID, RequestID: "stop-human", Target: terminal.Target{TerminalID: original.TerminalID, Generation: 1}, Force: true}
	if _, err = callNative(ctx, r, "terminal.stop", action); err != nil {
		t.Fatal(err)
	}
	action.RequestID = "restart-human"
	value, err = callNative(ctx, r, "terminal.restart", action)
	if err != nil {
		t.Fatal(err)
	}
	if value.(terminal.Info).Generation != 2 {
		t.Fatal("restart did not advance generation")
	}
	value2, err := callNative(ctx, r, "terminal.restart", action)
	if err != nil || value2.(terminal.Info).PID != value.(terminal.Info).PID {
		t.Fatal("restart request duplicated program")
	}
	value, err = callNative(ctx, r, "terminal.inspect", core.InspectArgs{WorkspaceID: workspaceID})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(value)
	if strings.Contains(string(encoded), "test-private-value") {
		t.Fatal("private launch environment leaked")
	}
}

func TestNativeLaunchValidationDoesNotStartHost(t *testing.T) {
	options, repo := fixture(t)
	c, err := core.OpenNative(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r := nativeRegistry(t, c)
	snapshot, _ := c.Snapshot("")
	args := core.TerminalLaunchArgs{RequestID: "explicit", Definition: terminal.Definition{WorkspaceID: snapshot.Workspaces[0].ID, Executable: "/bin/sh", Directory: filepath.Dir(repo), Environment: map[string]string{}, Columns: 80, Rows: 24}}
	if _, err = callNative(context.Background(), r, "terminal.launch", args); err == nil {
		t.Fatal("foreign cwd accepted")
	}
	args.Definition.Directory = repo
	if _, err = callNative(context.Background(), r, "terminal.launch", args); err == nil {
		t.Fatal("launch implicitly started host")
	}
	if running, _ := terminal.Running(filepath.Join(options.StateDir, "native-host")); running {
		t.Fatal("validation started a host")
	}
	for _, definition := range r.Definitions() {
		if definition.Name == "terminal.launch" && len(definition.SensitiveArguments) == 0 {
			t.Fatal("missing sensitive argument metadata")
		}
	}
	if _, err = callNative(context.Background(), r, "terminal.launch", map[string]any{"request_id": "x", "unexpected": "bad"}); err == nil {
		t.Fatal("unknown launch fields accepted")
	}
	legacy, err := core.Open(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	registry, err := legacy.Registry(func(_ context.Context, args core.InspectArgs) (workspace.Snapshot, error) {
		return legacy.Snapshot(args.WorkspaceID)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, definition := range registry.Definitions() {
		if strings.HasPrefix(definition.Name, "terminal.") {
			t.Fatal("native terminal commands leaked into legacy core")
		}
	}
}

func TestNativeBufferOpenStartsConfiguredTabsOnce(t *testing.T) {
	options, repo := fixture(t)
	rejectLegacyTools(t)
	ctx := context.Background()
	c, err := core.OpenNative(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { c.Close() }()
	snapshot, _ := c.Snapshot("")
	workspaceID := snapshot.Workspaces[0].ID
	tabs := func(marker string) core.BufferOpen {
		program := func(name string) core.OpenTab {
			return core.OpenTab{Name: name, Definition: terminal.Definition{WorkspaceID: workspaceID, Executable: "/bin/sh", Args: []string{"-c", `printf '%s\n' "$MARKER" >> launches-` + name + `; exec sleep 60`}, Directory: repo, Environment: map[string]string{"PATH": "/usr/bin:/bin", "MARKER": marker}, Columns: 80, Rows: 24}}
		}
		return core.BufferOpen{WorkspaceID: workspaceID, Tabs: []core.OpenTab{program("agent"), program("shell")}}
	}
	r := nativeRegistry(t, c)
	// No host yet: the intent is recorded, nothing starts, and the retry below
	// must use these definitions even though its environment differs.
	if _, err := callNative(ctx, r, "buffer.open", tabs("first")); err == nil {
		t.Fatal("open succeeded without a host")
	}
	dir := filepath.Join(options.StateDir, "native-host")
	hostCtx, cancelHost := context.WithCancel(context.Background())
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- terminal.ServeReady(hostCtx, dir, func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("host startup")
	}
	defer func() {
		cancelHost()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	value, err := callNative(ctx, r, "buffer.open", tabs("second"))
	if err != nil {
		t.Fatal(err)
	}
	opened := value.(core.Buffers).Buffers[0].Buffer
	if len(opened.Tabs) != 2 || opened.Tabs[0].Name != "agent" || opened.Tabs[1].Name != "shell" || len(opened.Terminals) != 2 {
		t.Fatalf("unexpected opened buffer: %+v", opened)
	}
	c.Close()
	c, err = core.OpenNative(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	r = nativeRegistry(t, c)
	value, err = callNative(ctx, r, "buffer.open", tabs("third"))
	if err != nil {
		t.Fatal(err)
	}
	reopened := value.(core.Buffers).Buffers[0].Buffer
	if reopened.Terminals[0].ID != opened.Terminals[0].ID || reopened.Terminals[1].ID != opened.Terminals[1].ID {
		t.Fatal("reopen changed terminal identity")
	}
	for _, name := range []string{"agent", "shell"} {
		path := filepath.Join(repo, "launches-"+name)
		deadline := time.Now().Add(5 * time.Second)
		var data []byte
		for time.Now().Before(deadline) {
			if data, _ = os.ReadFile(path); len(data) > 0 {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if string(data) != "first\n" {
			t.Fatalf("%s launches = %q; want one launch from the first recorded intent", name, data)
		}
	}
	status, err := callNative(ctx, r, "terminal.inspect", core.InspectArgs{WorkspaceID: workspaceID})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(status.(terminal.Status).Terminals); n != 2 {
		t.Fatalf("host has %d terminals; want 2", n)
	}
}

func TestNativeRestartResumeAndCloseRemovedBuffer(t *testing.T) {
	options, repo := fixture(t)
	rejectLegacyTools(t)
	linked := filepath.Join(options.WorktreeRoot, "feature")
	git(t, repo, "worktree", "add", "-q", "-b", "feature", linked)
	linked = workspace.CanonicalPath(linked)
	ctx := context.Background()
	c, err := core.OpenNative(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { c.Close() }()
	r := nativeRegistry(t, c)
	if _, err = callNative(ctx, r, "workspace.inspect", core.InspectArgs{}); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := c.Snapshot("")
	workspaceID := ""
	for _, w := range snapshot.Workspaces {
		if w.Path == linked {
			workspaceID = w.ID
		}
	}
	if workspaceID == "" || workspaceID != workspace.IDForPath(linked) {
		t.Fatalf("linked worktree not discovered or IDForPath disagrees: %q", workspaceID)
	}
	dir := filepath.Join(options.StateDir, "native-host")
	hostCtx, cancelHost := context.WithCancel(context.Background())
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- terminal.ServeReady(hostCtx, dir, func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("host startup")
	}
	defer func() {
		cancelHost()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	program := func(script string) terminal.Definition {
		return terminal.Definition{WorkspaceID: workspaceID, Executable: "/bin/sh", Args: []string{"-c", script}, Directory: linked, Environment: map[string]string{"PATH": "/usr/bin:/bin"}, Columns: 80, Rows: 24}
	}
	main := nativeDocument(workspace.IDForPath(repo), "shell")
	if _, err := callNative(ctx, r, "buffer.save", core.BufferSave{Edits: []core.BufferEdit{{Buffer: main}}}); err != nil {
		t.Fatal(err)
	}
	open := core.BufferOpen{WorkspaceID: workspaceID, Tabs: []core.OpenTab{{Name: "agent", Definition: program("printf fresh >> runs; exit 0")}}}
	var saved core.SavedBuffer
	for range 2 {
		value, err := callNative(ctx, r, "buffer.open", open)
		if err != nil {
			t.Fatal(err)
		}
		buffers := value.(core.Buffers).Buffers
		if len(buffers) != 1 || buffers[0].Buffer.WorkspaceID != workspaceID || buffers[0].Revision != 1 {
			t.Fatalf("open did not return only the selected worktree: %+v", buffers)
		}
		saved = buffers[0]
	}
	id := saved.Buffer.Terminals[0].ID
	waitState := func(generation int64, want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			status, err := callNative(ctx, r, "terminal.inspect", core.InspectArgs{WorkspaceID: workspaceID})
			if err != nil {
				t.Fatal(err)
			}
			for _, info := range status.(terminal.Status).Terminals {
				if info.TerminalID == id && info.Generation == generation && info.State == want {
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("terminal generation %d did not reach %s", generation, want)
	}
	waitState(1, "exited")
	other := program("exit 0")
	other.WorkspaceID = "ws_other"
	restart := core.TerminalActionArgs{WorkspaceID: workspaceID, RequestID: "resume-1", Target: terminal.Target{TerminalID: id, Generation: 1}, Definition: &other}
	if _, err = callNative(ctx, r, "terminal.restart", restart); err == nil {
		t.Fatal("restart accepted a definition for another workspace")
	}
	resume := program("printf resume >> runs; exec sleep 60")
	restart.RequestID, restart.Definition = "resume-2", &resume
	info, err := callNative(ctx, r, "terminal.restart", restart)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.(terminal.Info); got.TerminalID != id || got.Generation != 2 {
		t.Fatalf("restart identity = %+v", got)
	}
	waitState(2, "running")
	deadline := time.Now().Add(5 * time.Second)
	for data, _ := os.ReadFile(filepath.Join(linked, "runs")); string(data) != "freshresume"; data, _ = os.ReadFile(filepath.Join(linked, "runs")) {
		if time.Now().After(deadline) {
			t.Fatalf("runs = %q; want the fresh then resume definitions", data)
		}
		time.Sleep(20 * time.Millisecond)
	}
	closeArgs := core.BufferClose{WorkspaceID: workspaceID, ExpectedRevision: saved.Revision}
	if _, err = callNative(ctx, r, "buffer.close", closeArgs); err == nil || !strings.Contains(err.Error(), "still exists") {
		t.Fatalf("closed the buffer of an existing worktree: %v", err)
	}
	if err = os.RemoveAll(linked); err != nil {
		t.Fatal(err)
	}
	if _, err = callNative(ctx, r, "buffer.close", closeArgs); err == nil || !strings.Contains(err.Error(), "stop this worktree's programs") {
		t.Fatalf("closed the buffer while its program runs: %v", err)
	}
	if _, err = callNative(ctx, r, "terminal.stop", core.TerminalActionArgs{WorkspaceID: workspaceID, Target: terminal.Target{TerminalID: id, Generation: 2}, Force: true}); err != nil {
		t.Fatal(err)
	}
	waitState(2, "exited")
	value, err := callNative(ctx, r, "buffer.close", closeArgs)
	if err != nil {
		t.Fatal(err)
	}
	remaining := value.(core.Buffers).Buffers
	if len(remaining) != 1 || remaining[0].Buffer.WorkspaceID != main.WorkspaceID || remaining[0].Revision != 1 {
		t.Fatalf("close did not preserve the other worktree: %+v", remaining)
	}
}

func TestNativePartialOpenSavesStartedTabsAndCloseFreesSlots(t *testing.T) {
	options, repo := fixture(t)
	rejectLegacyTools(t)
	linked := filepath.Join(options.WorktreeRoot, "feature")
	git(t, repo, "worktree", "add", "-q", "-b", "feature", linked)
	linked = workspace.CanonicalPath(linked)
	ctx := context.Background()
	c, err := core.OpenNative(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { c.Close() }()
	r := nativeRegistry(t, c)
	if _, err = callNative(ctx, r, "workspace.inspect", core.InspectArgs{}); err != nil {
		t.Fatal(err)
	}
	mainID, featureID := workspace.IDForPath(repo), workspace.IDForPath(linked)
	dir := filepath.Join(options.StateDir, "native-host")
	hostCtx, cancelHost := context.WithCancel(context.Background())
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- terminal.ServeReady(hostCtx, dir, func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("host startup")
	}
	defer func() {
		cancelHost()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	program := func(workspaceID, directory, script string) terminal.Definition {
		return terminal.Definition{WorkspaceID: workspaceID, Executable: "/bin/sh", Args: []string{"-c", script}, Directory: directory, Environment: map[string]string{"PATH": "/usr/bin:/bin"}, Columns: 80, Rows: 24}
	}
	// Leave exactly one free host slot, so the second tab cannot start.
	for i := 0; i < terminal.MaxTerminals-1; i++ {
		if _, err = callNative(ctx, r, "terminal.launch", core.TerminalLaunchArgs{RequestID: fmt.Sprintf("filler-%d", i), Definition: program(mainID, repo, "exit 0")}); err != nil {
			t.Fatal(err)
		}
	}
	open := core.BufferOpen{WorkspaceID: featureID, Tabs: []core.OpenTab{{Name: "agent", Definition: program(featureID, linked, "exec sleep 60")}, {Name: "shell", Definition: program(featureID, linked, "exec sleep 60")}}}
	_, err = callNative(ctx, r, "buffer.open", open)
	var coded *command.Error
	if !errors.As(err, &coded) || coded.Code != core.PartialOpen || !strings.Contains(coded.Message, "opened 1 of 2") || !strings.Contains(coded.Message, "[host] max_terminals") {
		t.Fatalf("partial open error = %v", err)
	}
	value, err := callNative(ctx, r, "buffer.inspect", core.InspectArgs{WorkspaceID: featureID})
	if err != nil {
		t.Fatal(err)
	}
	saved := value.(core.Buffers).Buffers[0]
	if saved.Revision < 1 || len(saved.Buffer.Tabs) != 1 || saved.Buffer.Tabs[0].Name != "agent" {
		t.Fatalf("started tab was not saved: %+v", saved)
	}
	again, err := callNative(ctx, r, "buffer.open", open)
	if err != nil || again.(core.Buffers).Buffers[0].Revision != saved.Revision {
		t.Fatalf("reopen after a partial open: %v", err)
	}
	session, err := callNative(ctx, r, "native.session", struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	if got := session.(core.NativeSession).Recipes[saved.Buffer.Terminals[0].ID]; got != "agent" {
		t.Fatalf("open did not record the tab's recipe: %q", got)
	}
	if err = os.RemoveAll(linked); err != nil {
		t.Fatal(err)
	}
	id := saved.Buffer.Terminals[0].ID
	if _, err = callNative(ctx, r, "terminal.stop", core.TerminalActionArgs{WorkspaceID: featureID, Target: terminal.Target{TerminalID: id, Generation: 1}, Force: true}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		value, err = callNative(ctx, r, "buffer.close", core.BufferClose{WorkspaceID: featureID, ExpectedRevision: saved.Revision})
		if err == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	status, err := callNative(ctx, r, "terminal.inspect", core.InspectArgs{})
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range status.(terminal.Status).Terminals {
		if info.WorkspaceID == featureID {
			t.Fatalf("closed worktree still holds host slot %s", info.TerminalID)
		}
	}
	if _, err = callNative(ctx, r, "terminal.launch", core.TerminalLaunchArgs{RequestID: "after-close-1", Definition: program(mainID, repo, "exit 0")}); err != nil {
		t.Fatalf("freed slot was not reusable: %v", err)
	}
	if _, err = callNative(ctx, r, "terminal.launch", core.TerminalLaunchArgs{RequestID: "after-close-2", Definition: program(mainID, repo, "exit 0")}); err == nil {
		t.Fatal("host admitted more than its bound")
	}
}

func TestNativeLaunchChecksOnlyOwningWorktree(t *testing.T) {
	options, repo := fixture(t)
	tree := filepath.Join(options.WorktreeRoot, "my checkout")
	git(t, repo, "worktree", "add", "-q", "-b", "feature", tree)
	other := workspace.CanonicalPath(t.TempDir())
	git(t, other, "init", "-q", "-b", "main")
	if err := os.MkdirAll(options.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(options.StateDir, "repos"), []byte(other+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c, err := core.OpenNative(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	snapshot, _ := c.Snapshot("")
	if len(snapshot.Workspaces) != 3 {
		t.Fatalf("expected both repositories and linked worktree: %v", snapshot.Workspaces)
	}
	trace := filepath.Join(t.TempDir(), "git-trace")
	t.Setenv("GIT_TRACE_SETUP", trace)
	def := terminal.Definition{WorkspaceID: workspace.IDForPath(tree), Executable: "/bin/sh", Args: []string{}, Directory: tree, Environment: map[string]string{}, Columns: 80, Rows: 24}
	args := core.BufferOpen{WorkspaceID: def.WorkspaceID, Tabs: []core.OpenTab{{Name: "one", Definition: def}, {Name: "two", Definition: def}}}
	args.Tabs[1].Definition.Directory = other
	if _, err := callNative(ctx, nativeRegistry(t, c), "buffer.open", args); err == nil || !strings.Contains(err.Error(), "cwd") {
		t.Fatalf("unsafe second tab not rejected before host contact: %v", err)
	}
	data, err := os.ReadFile(trace)
	if err != nil || !strings.Contains(string(data), tree) || strings.Contains(string(data), other) {
		t.Fatalf("launch must only scan its repo: %v\n%s", err, data)
	}
	after, _ := c.Snapshot("")
	if len(after.Workspaces) != 3 || after.Sequence != snapshot.Sequence {
		t.Fatal("preflight changed the reconciled workspace inventory")
	}
}
