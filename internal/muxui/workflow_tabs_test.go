package muxui

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workflow"
	"github.com/dawksh/supertree/internal/workspace"
)

func TestRecordedCreationReplaysSelectedStartingTabs(t *testing.T) {
	base := workspace.CanonicalPath(t.TempDir())
	repo, trees, state := filepath.Join(base, "repo"), filepath.Join(base, "trees"), filepath.Join(base, "native")
	for _, args := range [][]string{{"init", "-q", "-b", "main", repo}, {"-C", repo, "-c", "user.name=Workflow", "-c", "user.email=workflow@example.invalid", "commit", "--allow-empty", "-qm", "initial"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	if err := os.Mkdir(trees, 0700); err != nil {
		t.Fatal(err)
	}
	// Keep this fixture's shell creation small; the native client still records
	// the wizard's answers and replays creation, discovery and real program opens.
	entry := filepath.Join(base, "st")
	if err := os.WriteFile(entry, []byte(`#!/bin/sh
[ "$1" = _create ] || exit 2
new_path="$ST_TEST_TREES/$2"
git -C "$ST_TEST_REPO" worktree add -qb "$2" "$new_path" >&2 || exit 1
printf '%s\n' "$new_path"
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ST_ENTRYPOINT", entry)
	t.Setenv("ST_TEST_REPO", repo)
	t.Setenv("ST_TEST_TREES", trees)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	hostReady, hostDone := make(chan struct{}), make(chan error, 1)
	go func() {
		hostDone <- terminal.ServeReady(ctx, filepath.Join(state, "native-host"), func() { close(hostReady) })
	}()
	select {
	case <-hostReady:
	case err := <-hostDone:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer func() { cancel(); <-hostDone }()
	socket := rpc.SocketPath(state)
	coreReady, coreDone := make(chan struct{}), make(chan error, 1)
	options := workspace.Options{StateDir: state, WorktreeRoot: trees, Directory: repo}
	go func() {
		coreDone <- rpc.ServeNativeReady(ctx, options, socket, io.Discard, func() { close(coreReady) })
	}()
	select {
	case <-coreReady:
	case err := <-coreDone:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer func() { cancel(); <-coreDone }()
	config := nativeconfig.Config{Version: 1, Tabs: []string{"agent", "shell", "editor"}, Programs: map[string]nativeconfig.Program{}}
	for _, name := range config.Tabs {
		config.Programs[name] = nativeconfig.Program{Role: "custom", FreshArgv: []string{"/bin/sleep", "120"}, Cwd: "."}
	}
	main, err := inspectAt(ctx, socket, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := EnsureBuffer(ctx, socket, rpc.Meta{}, main, config, config.TabOrder()); err != nil {
		t.Fatal(err)
	}
	u := navigationFixture()
	u.ctx, u.socket, u.workspace, u.view, u.config = ctx, socket, main.ID, nil, config
	u.viewError = true // This semantic test does not acquire an outer UI's view.
	u.data, err = readNativeSession(ctx, socket)
	if err != nil {
		t.Fatal(err)
	}
	u.workspaces = map[string]workspace.Workspace{}
	for _, w := range u.data.Workspaces {
		u.workspaces[w.ID] = w
	}
	u.chooseTab("")
	selected := []string{"shell", "editor"}
	assertTabs := func(branch string, want []string) {
		t.Helper()
		var id string
		for _, w := range u.workspaces {
			if w.Branch == branch {
				id = w.ID
			}
		}
		saved := u.savedByID(id)
		if saved == nil {
			t.Fatal("created buffer missing", branch)
		}
		got := []string{}
		for _, tab := range saved.Buffer.Tabs {
			got = append(got, tab.Name)
		}
		if !reflect.DeepEqual(got, want) || len(saved.Buffer.Terminals) != len(want) {
			t.Fatalf("%s: got tabs %v and %d programs, want %v", branch, got, len(saved.Buffer.Terminals), want)
		}
	}
	u.startRecording()
	u.create = &createAnswers{repo: repo, repoLabel: "repo", branch: "recorded", base: "main", tabs: selected, tabsSet: true}
	u.runCreate()
	runQueued(t, u)
	runQueued(t, u)
	u.stopRecording()
	assertTabs("recorded", selected)
	def := u.lastWorkflow
	if len(def.Steps) != 2 {
		t.Fatal("creation/open recording incomplete", def)
	}
	// Persist through the same TOML surface as Save last before replaying.
	path := filepath.Join(base, "config.toml")
	if err := nativeconfig.SaveMacro(path, "selected", def); err != nil {
		t.Fatal(err)
	}
	savedConfig, err := nativeconfig.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	def = savedConfig.Macros["selected"]
	for _, test := range []struct {
		branch string
		tabs   []string
	}{
		{"replayed", selected},
		{"legacy", config.TabOrder()},
	} {
		if test.branch == "legacy" {
			delete(def.Steps[1].Args, "tabs")
		}
		out := workflow.Run(ctx, test.branch, def, map[string]string{"branch1": test.branch}, 1, func(ctx context.Context, call workflow.Call) (json.RawMessage, error) {
			req := &workflowRequest{ctx: ctx, call: call, config: config, done: make(chan workflowResponse, 1), issued: true}
			u.workflowStep = req
			if err := u.executeWorkflow(req); err != nil {
				return nil, err
			}
			if u.menu != nil {
				confirmation := u.menu
				u.menu = nil
				confirmation.items[1].run()
			}
			runQueued(t, u)
			// This test exercises semantic creation/open and host programs without
			// an outer UI; acknowledge the local focus after its control reply.
			u.finishWorkflowStep(nil)
			reply := <-req.done
			return reply.raw, reply.err
		}, nil)
		if out.Error != "" || out.Completed != 2 {
			t.Fatal("replaying creation/open failed", out)
		}
		assertTabs(test.branch, test.tabs)
	}
}
