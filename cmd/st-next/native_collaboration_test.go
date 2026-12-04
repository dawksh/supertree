package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestNativeCollaborationThroughMCPAndHumanWorkspace(t *testing.T) {
	base := workspace.CanonicalPath(t.TempDir())
	binary := nativeWorkspaceBinary(t, base)
	entry, err := filepath.Abs("../../bin/st")
	if err != nil {
		t.Fatal(err)
	}
	repo, root, trees := filepath.Join(base, "repo"), filepath.Join(base, "native"), filepath.Join(base, "trees")
	legacy, config := filepath.Join(base, "legacy.config"), filepath.Join(base, "native.toml")
	write := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(legacy, "")
	write(config, `version = 1
tabs = ["shell"]
[programs.shell]
role = "shell"
fresh_argv = ["/bin/sh", "-c", "printf 'HUMAN_SHELL_READY\\n'; exec sleep 600"]
cwd = "."
[programs.worker]
role = "agent"
fresh_argv = ["/bin/sh", "-c", "printf 'DELEGATED_WORK_READY\\n'; printf done > result.txt; exec sleep 600"]
cwd = "."
`)
	for k, v := range map[string]string{
		"ST_STATE": filepath.Join(base, "legacy"), "ST_NATIVE_STATE": root, "ST_WORKTREE_ROOT": trees,
		"ST_CONFIG": legacy, "ST_NATIVE_CONFIG": config, "ST_ENTRYPOINT": entry, "ST_AGENT_TOOLS": "0",
	} {
		t.Setenv(k, v)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Second)
	defer cancel()
	run := func(executable, dir string, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", filepath.Base(executable), args, err, out)
		}
		return out
	}
	run("git", base, "init", "-q", "-b", "main", repo)
	run("git", repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "base", "--allow-empty")
	head := strings.TrimSpace(string(run("git", repo, "rev-parse", "HEAD")))
	run("git", repo, "branch", "preexisting")
	write(filepath.Join(repo, ".supertree"), `ST_POST_CREATE='
  printf "called\n" >> setup-count
  case "$ST_TREE_BRANCH" in
    broken-setup) exit 9;;
    feature)
      i=0
      while [ ! -e continue-setup ] && [ "$i" -lt 600 ]; do sleep .05; i=$((i+1)); done
      test -e continue-setup;;
  esac'
`)
	dir := filepath.Join(root, "native-host")
	t.Cleanup(func() {
		_, _ = exec.Command(binary, "native", "daemon", "stop").CombinedOutput()
		if h, e := terminal.Call(context.Background(), dir, terminal.Request{Op: "hello"}); e == nil {
			_, _ = terminal.Call(context.Background(), dir, terminal.Request{Op: "shutdown", Epoch: h.Status.Epoch, Force: true})
			nativeAwait(t, func() bool { running, err := terminal.Running(dir); return err == nil && !running })
		}
	})
	socket := rpc.SocketPath(root)
	admin := func(method string, args any) json.RawMessage {
		t.Helper()
		raw, _ := json.Marshal(args)
		out, err := rpc.Call(ctx, socket, method, raw, rpc.Meta{Directory: repo})
		if err != nil {
			t.Fatal(method, err)
		}
		return out
	}
	credential := filepath.Join(base, "grant")
	grantRaw := run(binary, repo, "native", "agent", "grant", "--grant-file", credential, "--allow", "inspect,create,launch,handoff,cancel,output", "--recipes", "worker")
	var grant struct {
		ID          string
		WorkspaceID string `json:"workspace_id"`
	}
	if err := json.Unmarshal(grantRaw, &grant); err != nil || grant.ID == "" || grant.WorkspaceID == "" {
		t.Fatalf("grant: %s %v", grantRaw, err)
	}
	token, err := readNativeCredential(credential)
	if err != nil || strings.Contains(string(grantRaw), token) {
		t.Fatal("grant credential missing or printed")
	}
	connect := func(credential string) *mcp.ClientSession {
		t.Helper()
		client := mcp.NewClient(&mcp.Implementation{Name: "native-agent-fixture", Version: "test"}, nil)
		cmd := exec.Command(binary, "native", "mcp", "--grant-file", credential)
		cmd.Dir = repo
		session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		if err != nil {
			t.Fatal("connect MCP:", err)
		}
		t.Cleanup(func() { _ = session.Close() })
		return session
	}
	session := connect(credential)
	tool := func(name string, args any, dest any, code string) {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || result.IsError != (code != "") {
			t.Fatalf("%s: %+v %v", name, result, err)
		}
		raw := result.Content[0].(*mcp.TextContent).Text
		if code != "" {
			var failure struct{ Error command.Error }
			if err := json.Unmarshal([]byte(raw), &failure); err != nil || failure.Error.Code != code {
				t.Fatalf("%s: expected %s, got %s", name, code, raw)
			}
		} else if err := json.Unmarshal([]byte(raw), dest); err != nil {
			t.Fatalf("%s: %v (%s)", name, err, raw)
		}
	}
	var inspected core.AgentWorkspace
	tool("agent_inspect", struct{}{}, &inspected, "")
	if inspected.Workspace.ID != grant.WorkspaceID || inspected.Trust != "needs_review" {
		t.Fatalf("scope or trust mismatch: %#v", inspected)
	}
	create := core.AgentCreateArgs{RequestID: "new-feature", Repository: repo, Branch: "feature", Base: "main"}
	tool("agent_create", create, nil, "trust_required")
	run(entry, repo, "trust")
	duplicate := create
	duplicate.Branch = "preexisting"
	tool("agent_create", duplicate, nil, "conflict")
	mainUI := startNativeClientPTY(t, binary, []string{"native", "open", "--workspace", grant.WorkspaceID, "--directory", repo}, 110, 30)
	nativeAwait(t, func() bool { return strings.Contains(mainUI.text(), "HUMAN_SHELL_READY") })
	var tree core.AgentTree
	tool("agent_create", create, &tree, "")
	if tree.Setup != "creating" || tree.Path == "" || tree.BaseCommit != head {
		t.Fatalf("initial receipt: %#v", tree)
	}
	nativeAwait(t, func() bool { _, err := os.Stat(filepath.Join(tree.Path, "setup-count")); return err == nil })
	duplicate = create
	duplicate.RequestID = "concurrent-feature"
	tool("agent_create", duplicate, nil, "conflict")
	// Lose control while setup is in flight. The Git receipt and detached
	// setup process must survive and the same request never runs the hook twice.
	run(binary, repo, "native", "daemon", "stop")
	run(binary, repo, "native", "daemon", "start")
	tool("agent_create", create, &tree, "")
	if tree.Setup != "creating" {
		t.Fatalf("interrupted control lost setup: %#v", tree)
	}
	write(filepath.Join(tree.Path, "continue-setup"), "")
	nativeAwait(t, func() bool {
		tool("agent_create_status", core.AgentCreateStatusArgs{RequestID: create.RequestID}, &tree, "")
		return tree.Setup != "creating"
	})
	if tree.Setup != "ready" || tree.WorkspaceID == "" || tree.BaseCommit != head {
		t.Fatalf("ready receipt: %#v", tree)
	}
	tool("agent_create", create, &tree, "")
	count, err := os.ReadFile(filepath.Join(tree.Path, "setup-count"))
	if string(count) != "called\n" || err != nil {
		t.Fatalf("setup replay: %q %v", count, err)
	}
	changed := create
	changed.Base = "HEAD"
	tool("agent_create", changed, nil, "conflict")
	broken := core.AgentCreateArgs{RequestID: "broken", Repository: repo, Branch: "broken-setup", Base: "main"}
	var failed core.AgentTree
	tool("agent_create", broken, &failed, "")
	nativeAwait(t, func() bool {
		tool("agent_create_status", core.AgentCreateStatusArgs{RequestID: broken.RequestID}, &failed, "")
		return failed.Setup != "creating"
	})
	if failed.Setup != "setup_failed" || failed.WorkspaceID == "" {
		t.Fatalf("missing kept checkout: %#v", failed)
	}
	if system := strings.Count(mainUI.text(), "DELEGATED_WORK_READY"); system != 0 {
		t.Fatal("background work took focus")
	}

	readOnly := filepath.Join(base, "read-only")
	run(binary, repo, "native", "agent", "grant", "--grant-file", readOnly)
	second := connect(readOnly)
	list, err := second.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, def := range list.Tools {
		names = append(names, def.Name)
	}
	slices.Sort(names)
	if want := []string{"agent_handoff_inspect", "agent_inspect", "agent_status"}; !slices.Equal(names, want) {
		t.Fatalf("wrong read-only tool discovery: %v", names)
	}
	secondToken, err := readNativeCredential(readOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct{ method, args string }{
		{"agent.inspect", fmt.Sprintf(`{"workspace_id":%q}`, tree.WorkspaceID)},
		{"agent.create", `{}`}, {"daemon.stop", `{}`}, {"terminal.launch", `{}`}, {"agent.grant", `{}`},
	} {
		_, err := rpc.Call(ctx, socket, check.method, json.RawMessage(check.args), rpc.Meta{AgentGrant: secondToken, Actor: "cli"})
		var coded *command.Error
		if !errors.As(err, &coded) || coded.Code != "capability_denied" {
			t.Fatalf("%s didn't enforce grant on invocation: %v", check.method, err)
		}
	}
	launch := core.AgentLaunchArgs{WorkspaceID: tree.WorkspaceID, RequestID: "worker-1", Recipe: "worker", ExpectedRevision: 7}
	tool("agent_launch", launch, nil, "conflict")
	launch.ExpectedRevision, launch.Recipe = 0, "shell"
	tool("agent_launch", launch, nil, "capability_denied")
	launch.Recipe = "worker"
	var job core.AgentJob
	tool("agent_launch", launch, &job, "")
	if job.State != "running" || job.Generation != 1 || job.TabID == "" {
		t.Fatalf("launch: %#v", job)
	}
	target := core.AgentJobArgs{WorkspaceID: tree.WorkspaceID, RequestID: launch.RequestID}
	var output core.AgentOutput
	nativeAwait(t, func() bool {
		tool("agent_output", target, &output, "")
		return slices.Contains(output.Lines, "DELEGATED_WORK_READY")
	})
	if strings.Contains(mainUI.text(), "DELEGATED_WORK_READY") {
		t.Fatal("agent launch switched the human workspace")
	}
	var replay core.AgentJob
	tool("agent_launch", launch, &replay, "")
	if replay != job {
		t.Fatalf("launch replay changed identity: %#v vs %#v", replay, job)
	}
	handoff := core.AgentHandoffArgs{WorkspaceID: tree.WorkspaceID, Handoff: core.AgentHandoffBody{
		Intent: "Prepare the delegated work", Mode: "independent_terminal", Summary: "The delegated work is ready",
		ChangedFiles: []string{"result.txt"}, Commits: []string{}, Checks: []string{"fixture output observed"}, Blockers: []string{},
		Continue: "Review result.txt", LaunchRequestID: launch.RequestID,
	}}
	var saved core.AgentHandoff
	tool("agent_handoff_submit", handoff, &saved, "")
	if saved.Revision != 1 {
		t.Fatalf("handoff: %#v", saved)
	}
	tool("agent_handoff_submit", handoff, &saved, "")
	handoff.Handoff.Summary = "A stale update"
	tool("agent_handoff_submit", handoff, nil, "conflict")
	workerUI := startNativeClientPTY(t, binary, []string{"native", "open", "--workspace", tree.WorkspaceID, "--tab", job.TabID, "--directory", repo}, 110, 30)
	nativeAwait(t, func() bool { return strings.Contains(workerUI.text(), "DELEGATED_WORK_READY") })
	tool("agent_cancel", target, nil, "writer_busy")
	if err := workerUI.write([]byte("\x1b ")); err != nil {
		t.Fatal(err)
	}
	nativeAwait(t, func() bool { return strings.Contains(workerUI.text(), "Actions / keys") })
	_ = workerUI.write([]byte("Read agent handoff\r"))
	nativeAwait(t, func() bool { return strings.Contains(workerUI.text(), "The delegated work is ready") })
	_ = workerUI.write([]byte("\x1bq"))
	nativeAwait(t, func() bool { _, done := workerUI.clientCode(); return done })
	run(binary, repo, "native", "daemon", "stop")
	run(binary, repo, "native", "daemon", "start")
	tool("agent_status", target, &replay, "")
	if replay != job {
		t.Fatalf("reconnected launch changed: %#v vs %#v", replay, job)
	}
	if err := json.Unmarshal(admin("agent.handoff.inspect", core.InspectArgs{WorkspaceID: tree.WorkspaceID}), &saved); err != nil || saved.Handoff.Summary != "The delegated work is ready" {
		t.Fatalf("reconnected handoff: %#v %v", saved, err)
	}
	tool("agent_cancel", target, &replay, "")
	if replay.State != "exited" {
		t.Fatalf("cancel did not stop owned launch: %#v", replay)
	}
	raw := admin("native.session", struct{}{})
	var state core.NativeSession
	if err := json.Unmarshal(raw, &state); err != nil || !slices.ContainsFunc(state.Host.Terminals, func(i terminal.Info) bool { return i.WorkspaceID == grant.WorkspaceID && i.State == "running" }) {
		t.Fatalf("cancel affected the human's program: %s %v", raw, err)
	}
	run(binary, repo, "native", "agent", "revoke", "--id", grant.ID)
	if _, err := session.ListTools(ctx, nil); err == nil {
		t.Fatal("revoked session still lists tools")
	}
	tool("agent_status", target, nil, "capability_denied")
}
