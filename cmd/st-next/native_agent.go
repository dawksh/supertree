package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/harness"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sys/unix"
)

func nativeAgentCommand(ctx context.Context, args []string, out io.Writer) error {
	action, rest := args[0], args[1:]
	if action == "agent" {
		if len(rest) == 0 {
			return fmt.Errorf("usage: st native agent <grant|revoke|transfer-handoff|tools|call|harness|hook-config|skill> [options]")
		}
		action, rest = rest[0], rest[1:]
		if action == "hook-config" {
			return nativeHookConfig(rest, out)
		}
		if action == "hook" {
			reportNativeHook(ctx, os.Stdin)
			return nil
		}
		if action == "skill" {
			if len(rest) != 0 {
				return fmt.Errorf("native agent skill takes no arguments")
			}
			_, err := io.WriteString(out, harness.NativeSkill)
			return err
		}
		if !slices.Contains([]string{"grant", "revoke", "transfer-handoff", "tools", "call", "harness"}, action) {
			return fmt.Errorf("unknown native agent action %q", action)
		}
	}
	options, err := environment()
	if err != nil {
		return err
	}
	f := flag.NewFlagSet("native agent "+action, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	root := f.String("native-state", nativeStateRoot(options.StateDir), "native control namespace")
	credential := f.String("grant-file", "", "private file holding the native grant credential")
	var id, allow, recipes, config, method *string
	var statusHooks bool
	var transfer core.AgentHandoffTransfer
	switch action {
	case "grant":
		id = f.String("workspace", "", "initiating checkout ID (defaults to current checkout)")
		allow = f.String("allow", "inspect", "allowed capabilities, comma-separated")
		recipes = f.String("recipes", "", "allowed configured recipes, comma-separated")
		config = f.String("native-config", "", "trusted user recipe file when starting control")
		f.StringVar(&options.WorktreeRoot, "worktree-root", options.WorktreeRoot, "Git worktree search root")
	case "revoke":
		id = f.String("id", "", "grant ID returned when granted")
	case "transfer-handoff":
		f.StringVar(&transfer.WorkspaceID, "workspace", "", "checkout with a saved handoff")
		f.StringVar(&transfer.GrantID, "to", "", "new handoff grant scoped directly to that checkout")
		f.Int64Var(&transfer.ExpectedRevision, "expected-revision", 0, "current handoff revision")
	case "call":
		method = f.String("method", "", "scoped agent command; JSON arguments on stdin")
	case "harness":
		f.BoolVar(&statusHooks, "status-hooks", false, "enable a status route for configured provider hooks")
	}
	if err := f.Parse(rest); err != nil {
		return err
	}
	if action != "harness" && f.NArg() != 0 {
		return fmt.Errorf("unexpected positional native agent arguments")
	}
	legacyState := options.StateDir
	options.StateDir, err = filepath.Abs(*root)
	if err != nil {
		return err
	}
	socket := rpc.SocketPath(options.StateDir)
	switch action {
	case "grant":
		if *credential == "" {
			return fmt.Errorf("native agent grant requires --grant-file")
		}
		if *config != "" {
			options.NativeConfig, err = filepath.Abs(*config)
			if err != nil {
				return err
			}
		}
		options.WorktreeRoot, err = filepath.Abs(options.WorktreeRoot)
		if err != nil {
			return err
		}
		return grantNativeAgent(ctx, out, socket, legacyState, *credential, options, core.AgentGrantArgs{WorkspaceID: *id, Capabilities: strings.Split(*allow, ","), Recipes: splitRecipes(*recipes)})
	case "revoke":
		if *id == "" {
			return fmt.Errorf("native agent revoke requires --id")
		}
		raw, _ := json.Marshal(map[string]string{"id": *id})
		_, err := rpc.Call(ctx, socket, "agent.revoke", raw, rpc.Meta{Actor: "cli"})
		return err
	case "transfer-handoff":
		raw, _ := json.Marshal(transfer)
		result, err := rpc.Call(ctx, socket, "agent.handoff.transfer", raw, rpc.Meta{Actor: "cli"})
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(result)
	}
	file, err := filepath.Abs(*credential)
	if err != nil {
		return err
	}
	if *credential == "" {
		return fmt.Errorf("native agent %s requires --grant-file", action)
	}
	token, err := readNativeCredential(file)
	if err != nil {
		return err
	}
	call := func(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
		return rpc.CallNativeAgent(ctx, socket, token, name, args)
	}
	if action == "call" {
		if *method == "" {
			return fmt.Errorf("native agent call requires --method")
		}
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, rpc.MaxFrame+1))
		if err != nil {
			return err
		}
		if len(raw) > rpc.MaxFrame {
			return fmt.Errorf("native agent arguments exceed the frame bound")
		}
		result, err := call(ctx, *method, raw)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(result)
	}
	raw, err := call(ctx, "agent.tools", json.RawMessage(`{}`))
	if err != nil {
		return err
	}
	switch action {
	case "tools":
		return json.NewEncoder(out).Encode(raw)
	case "mcp":
		var discovery core.AgentDiscovery
		if err := json.Unmarshal(raw, &discovery); err != nil {
			return err
		}
		s := harness.NativeServer(version, discovery.WorkspaceID, discovery.Recipes, discovery.Commands, call)
		return s.Run(ctx, &mcp.IOTransport{Reader: os.Stdin, Writer: writerCloser{out}})
	case "harness":
		argv := f.Args()
		if len(argv) == 0 || (argv[0] != "codex" && argv[0] != "claude") {
			return fmt.Errorf("usage: st native agent harness --grant-file <path> -- <codex|claude> [arguments]")
		}
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		serverArgs := []string{"native", "mcp", "--native-state", options.StateDir, "--grant-file", file}
		childEnv := withoutNativeHookEnvironment()
		if statusHooks {
			var discovery core.AgentDiscovery
			if err := json.Unmarshal(raw, &discovery); err != nil {
				return err
			}
			if !slices.Contains(discovery.Capabilities, "activity") {
				return fmt.Errorf("--status-hooks requires an activity grant")
			}
			childEnv = nativeHookEnvironment(executable, options.StateDir, file, argv[0])
		}
		return runHarness(ctx, argv[0], argv[1:], "supertree_native", executable, serverArgs, map[string]string{}, childEnv, options.Directory, out, os.Stderr)
	default:
		return fmt.Errorf("unknown native agent action %q", action)
	}
}

func splitRecipes(value string) []string {
	if value == "" {
		return nil
	}
	return strings.Split(value, ",")
}

func grantNativeAgent(ctx context.Context, out io.Writer, socket, legacyState, credential string, options workspace.Options, args core.AgentGrantArgs) error {
	// Reserve a new owner-only credential file before creating a grant.
	// Existing files are never overwritten, including symbolic links.
	f, err := os.OpenFile(credential, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(credential)
		}
	}()
	if err := rememberNativeRoot(legacyState, options.StateDir); err != nil {
		return err
	}
	if _, err := startDaemonMode(ctx, options, socket, true); err != nil {
		return err
	}
	meta := clientMeta(options)
	data, err := rpc.Call(ctx, socket, "workspace.inspect", json.RawMessage(`{}`), meta)
	if err != nil {
		return err
	}
	var snapshot workspace.Snapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return err
	}
	w, ok := openTarget(snapshot.Workspaces, args.WorkspaceID, options.Directory)
	if !ok {
		return fmt.Errorf("no known initiating checkout; run from a worktree or pass --workspace")
	}
	args.WorkspaceID = w.ID
	raw, _ := json.Marshal(args)
	data, err = rpc.Call(ctx, socket, "agent.grant", raw, meta)
	if err != nil {
		return err
	}
	var grant core.AgentGrant
	if err := json.Unmarshal(data, &grant); err != nil {
		return err
	}
	defer func() {
		if !keep {
			raw, _ := json.Marshal(map[string]string{"id": grant.ID})
			_, _ = rpc.Call(context.WithoutCancel(ctx), socket, "agent.revoke", raw, meta)
		}
	}()
	if slices.Contains(args.Capabilities, "launch") {
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		if _, err := terminal.StartHost(ctx, filepath.Join(options.StateDir, "native-host"), executable); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(f, grant.Token); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	keep = true
	return json.NewEncoder(out).Encode(map[string]string{"id": grant.ID, "workspace_id": w.ID, "grant_file": credential})
}

func readNativeCredential(file string) (string, error) {
	fd, err := unix.Open(file, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", err
	}
	f := os.NewFile(uintptr(fd), file)
	defer f.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return "", err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0077 != 0 || int(stat.Uid) != os.Geteuid() {
		return "", errors.New("grant file must be an owner-only regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, 66))
	if err != nil {
		return "", err
	}
	token := strings.TrimSuffix(string(data), "\n")
	if decoded, err := hex.DecodeString(token); err != nil || len(decoded) != 32 {
		return "", errors.New("grant file does not contain a native agent credential")
	}
	return token, nil
}
