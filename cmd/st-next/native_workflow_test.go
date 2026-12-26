package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workspace"
)

// This model-free acceptance uses real worktrees, PTYs and Neovim. Agent/shell
// slots are explicit fixture programs; no model or synthetic chat is involved.
func TestNativeRecordedWorkflowCreatesTwoTreesAndPreservesPrograms(t *testing.T) {
	nvim, err := exec.LookPath("nvim")
	if err != nil {
		t.Skip("real Neovim required")
	}
	base := workspace.CanonicalPath(t.TempDir())
	binary := nativeWorkspaceBinary(t, base)
	checkout := filepath.Join(base, "checkout", "bin")
	if err = os.MkdirAll(checkout, 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-R", "../../bin/st", "../../bin/st-lib", checkout}, {binary, filepath.Join(checkout, "st-next")}} {
		if out, err := exec.Command("cp", args...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	repo, trees, root := filepath.Join(base, "repo"), filepath.Join(base, "trees"), filepath.Join(base, "native")
	for _, args := range [][]string{{"init", "-q", "-b", "main", repo}, {"-C", repo, "-c", "user.name=Workflow fixture", "-c", "user.email=workflow@example.invalid", "commit", "--allow-empty", "-qm", "initial"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	configPath := filepath.Join(base, "native.toml")
	legacy := filepath.Join(base, "legacy")
	_ = os.WriteFile(legacy, nil, 0600)
	config := nativeconfig.Config{Version: 1, Tabs: []string{"agent", "editor", "shell"}, Keyboard: nativeconfig.Keyboard{Profile: "emacs"}, Bindings: map[string]string{"macro.save": "f5", "macro.run": "f6", "config.reload": "f9"}, Programs: map[string]nativeconfig.Program{
		"agent":  {Role: "agent", FreshArgv: []string{"/bin/sh", "-c", "printf AGENT_FIXTURE_READY; exec sleep 600"}, Cwd: "."},
		"editor": {Role: "editor", FreshArgv: []string{nvim, "--clean", "--cmd", "set noswapfile"}, Cwd: "."},
		"shell":  {Role: "shell", FreshArgv: []string{"/bin/sh", "-c", "printf SHELL_FIXTURE_READY; exec sleep 600"}, Cwd: "."},
		"tests":  {Role: "custom", FreshArgv: []string{"/bin/sh", "-c", "printf original > workflow-test"}, Cwd: "."},
	}}
	var encoded bytes.Buffer
	if err = toml.NewEncoder(&encoded).Encode(config); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(configPath, encoded.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{"ST_STATE": filepath.Join(base, "legacy-state"), "ST_NATIVE_STATE": root, "ST_WORKTREE_ROOT": trees, "ST_CONFIG": legacy, "ST_NATIVE_CONFIG": configPath, "ST_ENTRYPOINT": filepath.Join(checkout, "st"), "ST_AGENT_TOOLS": "0"} {
		t.Setenv(key, value)
	}
	ctx := context.Background()
	dir := filepath.Join(root, "native-host")
	t.Cleanup(func() {
		_, _ = exec.Command(binary, "native", "daemon", "stop").CombinedOutput()
		if h, e := terminal.Call(ctx, dir, terminal.Request{Op: "hello"}); e == nil {
			_, _ = terminal.Call(ctx, dir, terminal.Request{Op: "shutdown", Epoch: h.Status.Epoch, Force: true})
			nativeAwait(t, func() bool { running, err := terminal.Running(dir); return err == nil && !running })
		}
	})
	outer := startNativeClientPTY(t, binary, []string{"native", "--directory", repo, "--worktree-root", trees}, 120, 36)
	send := func(keys string) {
		t.Helper()
		if err := outer.write([]byte(keys)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(80 * time.Millisecond)
	}
	paste := func(text string) { send("\x1b[200~" + text + "\x1b[201~") }
	await := func(label string, pred func() bool) {
		t.Helper()
		deadline := time.Now().Add(18 * time.Second)
		for time.Now().Before(deadline) {
			if pred() {
				return
			}
			// Completion can race the first predicate check, especially detach.
			if code, done := outer.clientCode(); done && !pred() {
				t.Fatalf("%s: client exited %d: %s", label, code, outer.text())
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("%s: timed out: %s", label, outer.text())
	}
	session := func() core.NativeSession {
		raw, e := rpc.Call(ctx, rpc.SocketPath(root), "native.session", json.RawMessage(`{}`), rpc.Meta{})
		var s core.NativeSession
		if e == nil {
			_ = json.Unmarshal(raw, &s)
		}
		return s
	}
	findTree := func(branch string) (workspace.Workspace, bool) {
		for _, w := range session().Workspaces {
			if w.Branch == branch {
				return w, true
			}
		}
		return workspace.Workspace{}, false
	}
	await("base fixture", func() bool { return strings.Contains(outer.text(), "AGENT_FIXTURE_READY") })
	send("\x1bOR") // Emacs profile F3 starts semantic recording.
	await("recording", func() bool { return strings.Contains(outer.text(), "Recording") })
	send("\x1br")
	await("repository picker", func() bool { return strings.Contains(outer.text(), "1/5") })
	send("\r")
	paste("workflow-a")
	send("\r")
	await("base picker", func() bool { return strings.Contains(outer.text(), "3/5") })
	send("\r")
	send("\r")
	await("create review", func() bool { return strings.Contains(outer.text(), "5/5") })
	send("\r")
	await("first tree", func() bool {
		_, ok := findTree("workflow-a")
		// The creation footer and sidebar can name the new tree while the
		// original agent is still on screen. Wait for the active breadcrumb.
		screen := outer.text()
		return ok && strings.Contains(screen, "repo / workflow-a") && strings.Contains(screen, "AGENT_FIXTURE_READY")
	})
	first, _ := findTree("workflow-a")
	before := map[string]int{}
	for _, info := range session().Host.Terminals {
		if info.WorkspaceID == first.ID {
			before[info.TerminalID] = info.PID
		}
	}
	if len(before) != 3 {
		t.Fatalf("first open: %d terminals", len(before))
	}
	send("\x1bm")
	paste("editor")
	send("\r")
	await("merged editor", func() bool { return strings.Contains(outer.text(), "● Nvim") })
	send("i")
	await("editor insert mode", func() bool { return strings.Contains(outer.text(), "-- INSERT --") })
	paste("PRIVATE_NOT_A_MACRO_STEP")
	await("unsaved editor", func() bool { return strings.Contains(outer.text(), "PRIVATE_NOT_A_MACRO_STEP") })
	send("\x1b3")
	await("shell slot", func() bool { return strings.Contains(outer.text(), "SHELL_FIXTURE_READY") })
	send("\x1b0")
	await("hidden shell", func() bool { return strings.Contains(outer.text(), "Empty tab") })
	send("\x1b1")
	send("\x1bv")
	paste("tests")
	send("\r")
	await("first tests", func() bool {
		b, _ := os.ReadFile(filepath.Join(first.Path, "workflow-test"))
		return string(b) == "original"
	})
	send("\x1bOS") // F4 ends recording, subsequent F4 replays it.
	await("recording stopped", func() bool { return strings.Contains(outer.text(), "Recorded") })
	send("\x1b[15~")
	await("save picker", func() bool { return strings.Contains(outer.text(), "Save workflow name") })
	paste("work")
	send("\r")
	await("saved workflow", func() bool { c, e := nativeconfig.Load(configPath); return e == nil && len(c.Macros["work"].Steps) > 0 })
	data, _ := os.ReadFile(configPath)
	if bytes.Contains(data, []byte("PRIVATE_NOT_A_MACRO_STEP")) {
		t.Fatal("recorded raw editor input")
	}
	c, err := nativeconfig.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	def := c.Macros["work"]
	actions := []string{}
	for _, step := range def.Steps {
		actions = append(actions, step.Action)
	}
	for _, needed := range []string{"workspace.create", "workspace.open", "pane.merge", "tab.3", "pane.hide", "tab.1", "program.start"} {
		if !strings.Contains(strings.Join(actions, ","), needed) {
			t.Fatal("missing recorded action", needed, actions)
		}
	}
	for _, info := range session().Host.Terminals {
		if pid, ok := before[info.TerminalID]; ok && info.PID != pid {
			t.Fatal("arrangement replaced original terminal")
		}
	}
	send("\x1bOS")
	await("branch parameter", func() bool { return strings.Contains(outer.text(), "branch1") })
	paste("workflow-b")
	send("\r")
	await("macro confirmation", func() bool { return strings.Contains(outer.text(), "Create workflow-b from") })
	// Reload changes future recipes, not this run's frozen definition/config.
	updated := strings.Replace(string(data), "printf original > workflow-test", "printf changed > workflow-test", 1)
	if err = os.WriteFile(configPath, []byte(updated), 0600); err != nil {
		t.Fatal(err)
	}
	send("\x1b[20~") // F9 reloads while waiting for confirmation.
	send("\x1b[B\r")
	await("workflow completion", func() bool {
		return strings.Contains(outer.text(), fmt.Sprintf("Workflow completed %d/%d", len(def.Steps), len(def.Steps)))
	})
	second, ok := findTree("workflow-b")
	if !ok {
		t.Fatal("second tree missing")
	}
	if b, _ := os.ReadFile(filepath.Join(second.Path, "workflow-test")); string(b) != "original" {
		t.Fatal("config reload changed in-flight recipe", string(b))
	}
	secondCount := 0
	for _, info := range session().Host.Terminals {
		if info.WorkspaceID == second.ID {
			secondCount++
		}
	}
	if secondCount != 4 {
		t.Fatal("workflow duplicated or skipped programs", secondCount)
	}
	send("\x1bOS")
	await("cancel parameters", func() bool { return strings.Contains(outer.text(), "branch1") })
	paste("workflow-c")
	send("\r")
	await("cancel confirmation", func() bool { return strings.Contains(outer.text(), "Create workflow-c from") })
	send("\x07")
	await("workflow cancelled", func() bool { return strings.Contains(outer.text(), "Workflow stopped") })
	if _, ok := findTree("workflow-c"); ok {
		t.Fatal("cancelled workflow created tree")
	}
	send("\x1bOS")
	await("collision parameter", func() bool { return strings.Contains(outer.text(), "branch1") })
	paste("workflow-b")
	send("\r")
	await("collision confirmation", func() bool { return strings.Contains(outer.text(), "Create workflow-b from") })
	send("\x1b[B\r")
	await("collision stops", func() bool { return strings.Contains(outer.text(), "Workflow stopped after 0/") })
	count := 0
	for _, info := range session().Host.Terminals {
		if info.WorkspaceID == second.ID {
			count++
		}
	}
	if count != secondCount {
		t.Fatal("failed run duplicated programs")
	}
	send("\x1bOS")
	await("detach parameter", func() bool { return strings.Contains(outer.text(), "branch1") })
	paste("workflow-d")
	send("\r")
	await("detach confirmation", func() bool { return strings.Contains(outer.text(), "Create workflow-d from") })
	send("\x1bq")
	await("detach", func() bool { _, done := outer.clientCode(); return done })
	if _, ok := findTree("workflow-d"); ok {
		t.Fatal("detach ran a queued creation")
	}
}
