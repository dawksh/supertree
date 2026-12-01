package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/dawksh/supertree/internal/rpc"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/muxui"
	"github.com/dawksh/supertree/internal/terminal"
)

func nativeCommand(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] != "attach" {
		return nativeWorkspaceCommand(ctx, args, os.Stdout)
	}
	if len(args) == 0 || args[0] != "attach" {
		return &command.Error{Code: "invalid_arguments", Message: "usage: st native attach --state <host-dir> --terminal <id> --generation <n> [--read-only]; Option-q detaches"}
	}
	flags := flag.NewFlagSet("native attach", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dir := flags.String("state", "", "explicit native host namespace")
	id := flags.String("terminal", "", "existing native terminal ID")
	generation := flags.Int64("generation", 0, "explicit terminal generation")
	readOnly := flags.Bool("read-only", false, "view without owning input or geometry")
	if err := flags.Parse(args[1:]); err != nil {
		return &command.Error{Code: "invalid_arguments", Message: err.Error()}
	}
	if flags.NArg() != 0 || *dir == "" || *id == "" || *generation < 1 {
		return &command.Error{Code: "invalid_arguments", Message: "native attach requires --state, --terminal and --generation"}
	}
	return muxui.Attach(ctx, *dir, terminal.Target{TerminalID: *id, Generation: *generation}, *readOnly, os.Stdin, os.Stdout)
}

func nativeWorkspaceCommand(ctx context.Context, args []string, out io.Writer) error {
	action := args[0]
	offset := 1
	if action == "daemon" {
		if len(args) < 2 {
			return fmt.Errorf("native daemon requires start, serve, status or stop")
		}
		action = args[1]
		offset = 2
	}
	flags := flag.NewFlagSet("native", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	root := flags.String("native-state", "", "separate private native control root")
	options, err := environment()
	if err != nil {
		return err
	}
	flags.StringVar(&options.WorktreeRoot, "worktree-root", options.WorktreeRoot, "Git worktree search root")
	flags.StringVar(&options.Directory, "directory", options.Directory, "repository checkout")
	flags.Bool("json", true, "structured output")
	wid := flags.String("workspace", "", "existing native buffer ID")
	tab := flags.String("tab", "", "existing tab ID")
	readOnly := flags.Bool("read-only", false, "view without claiming input")
	config := flags.String("native-config", "", "trusted user TOML recipes")
	method := flags.String("method", "", "typed native command; arguments are read from stdin")
	if err = flags.Parse(args[offset:]); err != nil {
		return err
	}
	if *root == "" || flags.NArg() != 0 {
		return fmt.Errorf("native requires an explicit --native-state and no positional arguments")
	}
	options.StateDir, err = filepath.Abs(*root)
	if err != nil {
		return err
	}
	options.Directory, err = filepath.Abs(options.Directory)
	if err != nil {
		return err
	}
	options.WorktreeRoot, err = filepath.Abs(options.WorktreeRoot)
	if err != nil {
		return err
	}
	options.TmuxSocket = ""
	socket := rpc.SocketPath(options.StateDir)
	if action == "serve" {
		if err = rpc.CheckAssembly(options.StateDir, true, true); err != nil {
			return err
		}
		var ready func()
		if os.Getenv("ST_NEXT_STARTUP_LOCK") == "1" {
			os.Unsetenv("ST_NEXT_STARTUP_LOCK")
			unix.CloseOnExec(3)
			lock := os.NewFile(3, "startup.lock")
			defer lock.Close()
			ready = func() { lock.Close() }
		}
		return rpc.ServeNativeReady(ctx, options, socket, os.Stderr, ready)
	}
	if err = rpc.CheckAssembly(options.StateDir, true, action == "start"); err != nil {
		return err
	}
	if action == "start" {
		status, err := startDaemonMode(ctx, options, socket, true)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(status)
	}
	status, err := daemonStatus(ctx, options, socket)
	if err != nil {
		return err
	}
	if status.Running && !slices.Contains(status.Capabilities, "native-workspace-metadata") {
		return fmt.Errorf("state is served by a legacy daemon; select a separate native state root")
	}
	switch action {
	case "status":
		return json.NewEncoder(out).Encode(status)
	case "stop":
		if status.Running {
			if _, err = rpc.Call(ctx, socket, "daemon.stop", json.RawMessage(`{}`), clientMeta(options)); err != nil {
				return err
			}
			wait, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			for {
				running, err := rpc.Running(options.StateDir)
				if err != nil {
					return err
				}
				if !running {
					break
				}
				if err = pause(wait); err != nil {
					return err
				}
			}
		}
		return json.NewEncoder(out).Encode(map[string]bool{"stopped": true})
	case "workspace":
		if *wid == "" {
			return fmt.Errorf("native workspace requires --workspace")
		}
		return muxui.Workspace(ctx, socket, filepath.Join(options.StateDir, "native-host"), *wid, *tab, *readOnly, *config, os.Stdin, os.Stdout)
	case "invoke":
		explicitRoot := false
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "worktree-root" {
				explicitRoot = true
			}
		})
		if !explicitRoot {
			options.WorktreeRoot = status.WorktreeRoot
		}
		if *method == "" {
			return fmt.Errorf("native invoke requires --method; pass JSON on stdin")
		}
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, rpc.MaxFrame+1))
		if err != nil {
			return err
		}
		if len(raw) > rpc.MaxFrame {
			return fmt.Errorf("native arguments exceed frame bound")
		}
		result, err := rpc.Call(ctx, socket, *method, raw, clientMeta(options))
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(result)
	default:
		return fmt.Errorf("unknown native action %q", action)
	}
}
