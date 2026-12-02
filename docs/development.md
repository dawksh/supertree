# Development

[← SuperTree](../README.md)

Use the isolated local launcher to work on this checkout without changing your installed release. Native and tmux workspaces have separate development state.

## Local workflow

Try this checkout through the usual worktree, agent, Neovim, and shell workflow.
The Go controls are an optional addition to that workspace.

```sh
./dev open                    # build and open this checkout's local workspace
./dev                         # reopen the last local worktree
./dev new <branch>             # create a worktree through the usual flow
./dev test                    # automated checks, in a disposable test environment
```

For a first manual check:

1. Run `./dev open` from this checkout. Use Option-1 for the agent, Option-2
   for Neovim, and Option-3 for the shell. Option-S focuses the tree sidebar.
2. Edit in Neovim and run a command in the shell. The existing Option-v split
   command lets you bring terminals beside each other.
3. From the local shell, run `st new local-harness-test` to try a new worktree.
   Use Option-w to switch trees. Each keeps its own programs.
4. Use Option-Tab to return to the previous tree and Option-q to detach. Run
   `./dev` again to return to your workspace with its programs still running.

Optional controls open with `st control`; `q` returns to your terminal. They are
not needed to delegate work, answer the agent, edit code, or switch projects.
To try agent workspace tools and editor sharing, explicitly set
`ST_AGENT_TOOLS=1` in `.dev/config` before launching a new agent/editor. Shared
requests and captured context can then be inspected through those tools or the
control popup when you choose to use them.

Inside the sandbox, `st` points to this checkout. Outside it, use `./dev` so
commands target the local environment. `./dev test` runs automated tests; it does
not open your manual workspace.

## Build and test commands

Additional development commands:

```sh
./dev control                 # optional controls; popup when inside local tmux
./dev next inspect --json      # rebuild and inspect local workspaces
./dev next commands --json     # rebuild and discover commands
./dev next daemon start        # start the isolated persistent workspace core
./dev next events --json       # watch workspace changes (Ctrl-C to disconnect)
./dev package                 # build release assets in .dev/releases; no publishing
./dev stop                    # close local sessions; keep worktrees and state
```

This needs Go 1.24+, Git, tmux, and fzf for the sidebar. It creates an ignored
`.dev/` directory with separate config, state, worktrees, and command wrappers,
plus a separate tmux socket per checkout. It does not install anything or change
your dotfiles. Commands keep their caller's working directory, so you can also
run `/path/to/supertree/dev` from another repository.

Fresh sandboxes use `ST_WINDOWS='agent vim shell'`. Edit `.dev/config` to choose
your agent or customize the existing layout. Older sandboxes retain their config;
if yours says `ST_WINDOWS=shell`, change it to `ST_WINDOWS='agent vim shell'` and
reopen the tree. Missing tabs are added without restarting existing programs.
Local terminals use a clean Bash shell, with `st` pointing to this checkout.
Keyboard shortcuts and background jobs use the same local wrappers.
Shortcut bindings use absolute checkout paths so a changed server PATH cannot
send them to an installed release. Option-1 returns to the shell from the home
sidebar; Option-S focuses the sidebar.

State and sessions persist between launches; `./dev stop` closes the local core
and tmux server without removing worktrees. `./dev tmux list-sessions` inspects that server.
Each launch rebuilds the Go client; commands inside the sandbox use the current
build without rebuilding on every keypress. `./dev build` rebuilds it explicitly.
An already running daemon keeps its loaded code: run `./dev next daemon stop`
then `./dev next daemon start` after changing core code. Stopping only the daemon
leaves your local terminals running.

## Modules

`bin/st` loads `bin/st-lib/*.sh` in filename order and dispatches commands
registered by those modules. A source-install symlink resolves back to the
repository, so the modules stay beside `bin/st`. Release installs put modules
in `st-lib-<version>` beside the installed command.

The numbered modules make the boundaries explicit:

| Module | Responsibility |
| --- | --- |
| `00-core` through `50-tmux` | Shared helpers for output styling (`05-ui`), identity, repository state, bootstrap, agent, and tmux |
| `55-sidebar` | Tree sidebar panes and their refresher |
| `60-picker` | Tree picker and `go`/`resume` |
| `70-worktrees` | Worktree creation, trust, listing, status, and removal |
| `90-maintenance` | `doctor`, `update`, and `version` |

To add a command, put a shell file such as `bin/st-lib/85-greeting.sh` in the
module directory:

```bash
cmd_greet() { printf 'hello %s\n' "${1:-world}"; }
st_register_command greet cmd_greet 'greet someone'
```

The command appears under "more" in `st help` automatically. Remove that file to remove
the command. The picker, worktree, and maintenance modules can also be removed
individually; the shared modules provide the functions used across features.
Run the shell tests after changing modules.

## Terminal-stack experiment

The separate [native terminal-stack experiment](../experiments/terminal-stack/README.md)
tests the feasibility of a native Go terminal multiplexer.
It has its own Go module and explicit launcher; ordinary `st` and `./dev open`
continue using the [default workspace workflow](commands.md). Its dependency and terminal acceptance
gates remain separate from passing the existing product tests.

## Compatibility baseline

The default workflow follows [release v0.4.34](https://github.com/dawksh/supertree/releases/tag/v0.4.34):
open or resume a worktree, use the real agent/editor/shell tabs, switch trees,
split panes, and detach while programs keep running. Existing key bindings,
picker actions, configured tab order, resume commands, and removal confirmations
are the compatibility baseline. Visual updates and reliability fixes may improve
these actions; new features must add optional actions without redirecting them.
Installing or building the Go core alone does not enable integration or start it
when opening the normal workspace. Agent questions and approvals stay in the
actual harness. Controls, shared requests, named processes and native pairing
remain explicit additions to this flow.

See [Installation from source](installation.md#from-source), [Workspace core](workspace-core.md), [Agent collaboration](agent-collaboration.md), [Native runtime](native-runtime.md), [Performance](native-performance.md) and [Releases](releases.md).
