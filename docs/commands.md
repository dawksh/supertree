# Commands and navigation

[← SuperTree](../README.md)

This reference describes the default tmux workflow. For native workspace commands and keys, see [Native workspaces](native.md).

## Quick start

```sh
cd ~/projects/webauth
st                     # reopen the last tree, or open the current tree/home list
st new feat-otp        # worktree + deps + env + session, drops you in the agent
# ... work ...
M-q                    # detach from tmux; the tree keeps running
st                     # from anywhere: resume the last tree
st home                # open the home shell and tree list explicitly
M-w                    # jump to any other tree
st down feat-otp       # close the tree session; agent history stays
st rm feat-otp         # remove after confirmation; deletes the branch if merged
```

## Commands

| command | what it does |
|---|---|
| `st` | Reopen the most recent tree; otherwise open the current tree or focus the home tree list. |
| `st home` | Open the persistent Supertree home shell and sidebar. Registers the current repository if needed. |
| `st open` | Go directly to the current tree, or the most recently used tree outside a known checkout. |
| `st new <branch>` | Create the worktree, bootstrap it, build the tmux session, switch to it. Reuses the branch if it already exists, otherwise creates it. |
| `st trust [--show]` | Trust the current contents of this repository's reviewed `.supertree` file. Run again if the file changes. `--show` prints what changed since you last trusted it. |
| `st go [query]` | Switch to a tree. No query opens an fzf picker; a query picks the first match. Builds the session first if the tree is closed. |
| `st resume [query]` | Same as `go`. Named for the case where you closed a tree earlier and want it back. |
| `st roots` | Create a tree in any known repository: pick the repo, then a branch (what `M-r` runs). |
| `st last` | Switch to the tree you were in before (what `M-Tab` runs). |
| `st split [--horizontal\|--vertical]` | Split side by side or stacked (`M-v` / `M-V`). Copy this tab, start a fresh agent or borrow a tab from another open tree. |
| `st down [branch]` | Close a tree's tmux session. Worktree, branch and agent history stay. No branch = the tree you are in. |
| `st down --all` | Close every tree session. Lists them and asks first. |
| `st down --subtrees` | Close linked worktree sessions and keep main sessions open. Lists them and asks first. |
| `st ls` | Every known tree grouped by repo: agent state, uncommitted (`±`) and unpushed (`↑`) counts, `⌂` for the main checkout. Trees waiting on you come first. Piped output is one tab-separated line per tree: `tree, session, agent, changes, type`. Use a tree name with `st go` to switch to it. |
| `st status [tree]` | Check one agent: `running`, `input`, `done`, or `closed`. Omit the tree name inside its tmux session. |
| `st rm <branch>` | Destructive: kills the session, removes the worktree, deletes the branch if merged. |
| `st remove all [--force]` | List and remove Git checkouts under `ST_WORKTREE_ROOT`, including standalone repositories. Asks before removal. |
| `st update [--channel stable\|canary]` | Check for the latest release on your channel (stable by default) and install it automatically when available. `--channel` switches channels and remembers the choice. |
| `st uninstall` | Remove the installed command, shell config and tmux source line. Refuses live/uncertain native hosts; retains native state and matching clients. |
| `st doctor` | Check dependencies, fzf (0.45+) and tmux (3.3+) versions, config syntax, generated bindings, and live tmux keys. Each problem comes with a `fix` line; in a terminal it ends with a problem count. |
| `st config` | Change the agent, the windows and their order, the waiting count on the status line, desktop notices, and the sidebar from an fzf screen. Writes the config file; open trees pick up agent and window changes when reopened. Piped, it prints the current settings. |
| `st repair` | Reinstall this release and reload its tmux bindings. |
| `st keys` | Print every tmux key binding (`M-/` shows the same list in a popup). |
| `st help` | List commands grouped by task (trees, setup), then keys. `st --version` prints the installed version. |

### Flags

```
st new <branch> --from <base>    branch off <base> instead of current HEAD
st new <branch> --bare           skip deps, env and the agent; just print the worktree path
st rm <branch> --force           remove even with uncommitted or unpushed work
st remove all --force            also remove standalone repositories and their history
st down --all -y                 skip the confirmation
```

### Internal

`st window`, `st agent`, `st toggle`, `st leave`, `st go --picker`, `st go --popup`,
`st roots --popup`, `st _run`, `st _agent`, `st _sessions`, `st _tree-next`, `st _tree-prev`,
the `st _split-*` commands and the `st _sidebar*` commands are called by the tmux bindings and the sidebar, not by hand.

## Keys

`M` is Meta — the Option/Alt key.

| key | does |
|---|---|
| `M-w` | worktree picker: a `+ new worktree` row, then worktrees waiting on you, then most recently opened |
| `M-e` | toggle between the first two configured windows |
| `M-Tab` | switch to the tree you were in before; press again to come back |
| `M-r` | new tree in any repo you have used `st new` in — pick the repo, then the branch; no `cd` needed |
| `M-1` … `M-9` | select a configured window (tab) by position |
| `M-n` / `M-p` | next / previous tab |
| `M-j` / `M-k` | next / previous open tree, in sidebar order |
| `M-h` / `M-l` | move to the pane on the left / right (the sidebar is leftmost) |
| `M-x` | close the focused pane after a y/n prompt (does nothing on the sidebar); a pane shown from another tree goes back to it instead |
| `M-v` | split side by side. Press Enter to copy the tab's program, choose **Start** for a fresh agent in the focused pane's directory, or pick another open tree to borrow one of its tabs |
| `M-V` (Option-Shift-V) | same as `M-v`, above or below the current pane |
| `M-s` | focus the tree sidebar with the cursor on the tree you are in; Escape goes back to the tab |
| `M-B` (Option-Shift-B) | hide or show the sidebar in every tree window; showing it also focuses it |
| `M-q` | detach from tmux; keep the current tree running |
| `M-Q` (Option-Shift-Q) | leave tmux; keep the current tree session running |
| `M-/` | popup listing every key (`st keys` prints the same list) |

The split picker offers installed Codex, Claude Code and OpenCode agents, plus
your configured custom harness. In the agent tab, **this tab (another copy)**
already starts a fresh session of that agent. Choosing another agent leaves
your default and the running conversation alone. If copy is the only choice,
or there is no attached client or fzf, the split opens a copy immediately.

To change a key, set its variable in `~/.config/supertree/config` and re-run
the installer, which writes the keys into the installed tmux fragment:

```sh
ST_KEY_LAST=M-o         # M-Tab
ST_KEY_WINDOW_1=F1      # M-1   (also ST_KEY_WINDOW_2 … ST_KEY_WINDOW_9)
```

The others are `ST_KEY_PICKER` (`M-w`), `ST_KEY_TOGGLE` (`M-e`),
`ST_KEY_ROOTS` (`M-r`), `ST_KEY_NEXT_TAB` (`M-n`), `ST_KEY_PREV_TAB` (`M-p`),
`ST_KEY_NEXT_TREE` (`M-j`), `ST_KEY_PREV_TREE` (`M-k`), `ST_KEY_PANE_LEFT`
(`M-h`), `ST_KEY_PANE_RIGHT` (`M-l`), `ST_KEY_CLOSE_PANE` (`M-x`),
`ST_KEY_SPLIT` (`M-v`), `ST_KEY_SPLIT_VERTICAL` (`M-V`), `ST_KEY_SIDEBAR` (`M-s`), `ST_KEY_SIDEBAR_TOGGLE`
(`M-B`), `ST_KEY_HELP` (`M-/`), `ST_KEY_LEAVE` (`M-q`) and `ST_KEY_DETACH`
(`M-Q`). Use tmux key names made of letters, digits, `-`, `_` and `/`. Source installs load
`tmux/supertree.conf` as-is; add your own `unbind`/`bind` lines after it instead.
If an existing config uses `M-V` for `ST_KEY_SPLIT`, the installer assigns
`M-U` to the vertical split unless you set `ST_KEY_SPLIT_VERTICAL` yourself.

New worktrees (`M-r`, `C-n` in the picker, or its `+ new worktree` row) take two steps:
pick the repo (the one you are in comes first; skipped when there is only one), then
pick a local or remote branch or type a new name. Tab picks the branch to start
from, Ctrl-B toggles a bare tree (no deps, env, or agent). Names are checked with
`git check-ref-format`.

The worktree picker opens on the first worktree. Each row starts with its state:
`◆` needs you, `●` working, `✓` done (the agent exited), `·` closed. Press Enter
to open a worktree, `C-n` for a new one, `C-d` to remove the selected worktree
without leaving the picker, Tab to mark several for one `C-d`, `C-r` to pick a repo,
`C-/` to show or hide the preview, or Escape to close. The preview shows the
tree's uncommitted files, unpushed commits, and the agent's last lines; it hides
itself in narrow terminals. Use `st ls` to compare uncommitted (`±`) and
unpushed (`↑`) counts across worktrees. The picker needs fzf 0.45 or newer.
With fzf 0.73 or newer it refreshes the worktree list and agent states every
two seconds while open.

Prefix stays `C-a`. `M-arrow` pane movement and `S-Enter` are untouched.
The top strip shows the current repository/branch and your configured tab slots
(`1 agent`, `2 vim`, `3 shell` by default). These labels leave the actual Codex,
Neovim and shell windows and their shortcuts in place. Long tree names keep
their start and end with an ellipsis. Below 100 columns the tabs become numbers.
The strip stays one row high at every size, leaving the remaining rows for your
programs without blank rows above or below the navigation.
Resizing preserves sidebar visibility, terminal programs and keyboard focus.
The strip uses native tmux formats, without launching a command on each redraw.

Supertree fills the terminal cell grid. Gutters outside that grid belong to the
terminal emulator; neither tmux nor an application inside it can draw there.
For an edge-to-edge workspace, set the host terminal's padding to zero:

- [WezTerm](https://wezterm.org/config/lua/config/window_padding.html), in `wezterm.lua`:

  ```lua
  config.window_padding = { left = 0, right = 0, top = 0, bottom = 0 }
  config.enable_scroll_bar = false
  ```

- [Ghostty](https://ghostty.org/docs/config/reference#window-padding-x), in its config:

  ```ini
  window-padding-x = 0
  window-padding-y = 0
  window-padding-balance = false
  ```

- [Kitty](https://sw.kovidgoyal.net/kitty/conf/#opt-kitty.window_padding_width), in `kitty.conf`:

  ```conf
  window_padding_width 0
  window_margin_width 0
  single_window_padding_width 0
  single_window_margin_width 0
  ```

These are terminal preferences, not Supertree settings. Whole terminal cells
may still leave a thin pixel remainder at the edge of an arbitrarily sized
window; OS full-screen mode does not remove configured terminal padding.
Zero padding alone cannot eliminate that remainder. To make it blend into the
workspace, WezTerm can use the same default background as Supertree's dark
surface (use `#f6f7f9` with the light theme):

```lua
config.colors = config.colors or {}
config.colors.background = '#121212'
```

[Ghostty](https://ghostty.org/docs/config/reference#window-padding-color) can
extend the nearest cell's color with `window-padding-color = extend-always`;
[Kitty](https://sw.kovidgoyal.net/kitty/conf/#opt-kitty.padding_fill_strategy)
offers `padding_fill_strategy neighboring_cell`. Support depends on the terminal
version. These affect the fill outside the grid; they do not give the TUI more
rows or columns. Supertree's split dividers use its workspace surface as well.

Agent state appears in `st ls` and the `M-w` picker. `running` means the agent
process is active, `input` means its pane shows a prompt, `done` means the agent
exited, and `closed` means the tree session is not open. Prompt detection is a
best effort check of the pane; custom agents may need their own prompt pattern.

## Layout

```
~/projects/webauth                        main checkout
~/projects/.worktrees/webauth-2a305/feat-otp-53fa2  worktree
tmux session "webauth/feat-otp"                     windows: codex, nvim, shell
```

The 5-character IDs in worktree paths are the start of stable hashes of the main
checkout path and the exact branch name. They keep branches such as `feat/a-b`
and `feat-a-b`, and repositories with the same directory name, separate, while
keeping the path short enough to read in your prompt and in the agent's footer.
Trees created before this change keep their full 32-character paths and keep
working; so do worktrees from the even older path layout, when Git confirms the
exact repository and branch. State files (`idx`, `seen`, `trust`) still use the
full hash, so nothing is lost. Session names stay readable as `<repo>/<branch>`; a short hash is added
only when two trees would otherwise get the same name. Sessions opened under the
older hashed names are renamed the next time supertree lists trees. Windows are addressed
by **name**, not index, so your `base-index` setting is irrelevant.

Each program window drops to an interactive shell in the same worktree when its
program exits. Window order and selection are configurable.

## Trees side by side

`M-v` (or `M-V`) with another tree open asks what to put beside the current pane:
another copy of this tab, or one tab of another open tree. The other tree's
program moves over as it is, so its agent keeps the same conversation; that tree
shows a holder pane in its place until it goes back. Move between the halves
with `M-h` / `M-l`. Press `M-x` on either the moved pane or its holder, or Enter
in the holder, to send it home. Closing either tree also sends its pane home
first. The sidebar and tree status keep following the moved agent.

## Closing, resuming, exiting

**Leave the agent, keep the tree open** — use the agent's exit command or
`Ctrl-D`. The window falls back to a shell in the worktree. `M-1` recreates the
configured agent window if it has been closed.

**Leave tmux** — `M-q` and `M-Q` detach your client and return to your terminal
shell. The tree session, agent, and editor keep running. Reattach with
`st` for the most recent tree, `st home` for home, `st resume [branch]` for a
specific tree, or `tmux attach`.

**Close the tree** — `st down`. Kills only the tmux session. Unsaved editor
buffers in that session are lost.

For `st down` and `st rm`, `st` moves attached clients off a session before
closing it — back to the session they came from when possible (remembered per
client tty under `~/.local/state/supertree/origin/`), otherwise to a remaining
session. `st down --all` can detach clients when it closes the last tmux
session. Tree sessions set `detach-on-destroy off` for themselves, so when the
last program in a tree exits you land in your most recent session instead of
leaving tmux; your global `detach-on-destroy` setting is left alone.

**Close subtrees** — `st down --subtrees` closes every linked worktree
session and leaves each repository's main session open. If a main session is
closed, `st` opens a shell there before closing its linked trees so tmux can
keep the client attached. `st down --all` closes the main sessions too.

**Come back** — `st resume [branch]` or `M-w`. The session is rebuilt and the
configured agent resumes that worktree's own conversation. The first launch for
each agent in a tree starts fresh and leaves a marker; later launches use that
agent's continuation command. Agent transcripts live in their native stores, so
this survives a hard `kill-session`, not just a clean exit.

**Delete the tree** — `st rm <branch>`. Refuses while there are uncommitted
changes or unpushed commits unless you pass `--force`, lists what it will
remove, says up front whether the branch will be deleted (only if it is merged),
and asks. With `--force` and work that would be lost, you type the branch name
instead of `y`. In the `M-w` picker, highlight a worktree and press `C-d` to run
the same guarded removal; the picker stays open afterwards. If the worktree has
unsaved work, the picker lists it and offers Enter to open it, `C-f` to
force remove, or Escape to go back. The main checkout cannot be removed.
Mark several worktrees with Tab and press `C-d` to remove them after one prompt;
those with unsaved work are skipped and stay for a one-at-a-time removal.

**Clear the worktree root** — `st remove all` inventories Git checkouts at the
root and one directory below it. It removes linked worktrees through Git and
leaves their branches when they are not merged. Standalone repositories need
`--force` because their Git history lives in the directory being deleted.
Uncommitted or unpushed work in linked trees also needs `--force`. The command
prints every target and asks once; unrelated files under the root are left alone.

**Uninstall** — `st uninstall` asks before removing the installed `st` command,
its installed modules, Supertree config and state, and the matching source line from `~/.tmux.conf`.
It closes known Supertree sessions. Worktrees and coding-agent installs remain;
run `st remove all` first if you want the worktrees removed. The installer
records custom config locations for uninstall. A source install removes only
the `st` symlink, not the checkout.
Native hosts must be stopped explicitly first. An installation with a core retains
its state/registry and a matching client for recovery; native configuration and
receipt state are not deleted. Shell-only uninstall keeps its existing cleanup.

## State

| path | holds |
|---|---|
| `~/projects/.worktrees/<repo>-<id>/<branch>-<id>` | new worktrees, 5-character IDs (old paths remain usable) |
| `~/.local/state/supertree/repos` | registered repository paths |
| `~/.local/state/supertree/recent` | trees in the order you last opened them; bare `st`, `st open`, and `M-w` read it |
| `~/.local/state/supertree/sidebar/` | sidebar row cache, refresher lock, and one fzf socket per sidebar |
| `~/.local/state/supertree/idx/<repo-id>/<branch-id>` | that tree's `ST_TREE_INDEX` |
| `~/.local/state/supertree/seen/<repo-id>/<branch-id>.<harness>` | marker meaning that agent has run here, drives continuation |
| `~/.local/state/supertree/trust/<repo-id>` | hash of the reviewed `.supertree` contents |
| `~/.local/state/supertree/trust/<repo-id>.sh` | copy of that version, used to show what changed |
| `~/.local/state/supertree/origin/<tty>` | which session a client came from, so closing a tree returns it there |

A repo only shows up in `st go` / `st ls` after `st new` or `st home` registers it. Override the
worktree root with `ST_WORKTREE_ROOT`, the state dir with `ST_STATE`.

## Troubleshooting

**Agent colors are missing after updating** — Supertree now clears an inherited
`NO_COLOR` setting for new panes. Restart an already running agent to apply it.

**`M-w` does nothing** — your terminal is eating Option. In WezTerm, Option must
send Meta rather than composing characters. Your `M-arrow` pane binds are the
quick test: if those work, these do.

**Option-V does not split** — run `st split` from a Supertree pane. If that
works, run `st doctor` to check the generated and live `M-v` binding, then
`st repair` if either is missing. If the binding is present, set the terminal's
Option key to send Meta (or bind `ST_KEY_SPLIT` to a key your terminal sends).

**`M-Tab` or `M-1`–`M-9` do nothing on Linux** — the desktop or terminal
already uses them (Alt-Tab switches apps; Alt-digit switches terminal tabs).
Rebind them with `ST_KEY_*` in the config, as described under [Keys](#keys).

**`st go` says "no current client"** — run from a shell that is not attached to a
tmux client. Harmless from scripts; from a real pane it switches normally.

**A tree is missing from the picker** — its repo was never registered. Run
`st home` or `st new` once in that repo, or add the main checkout path to
`~/.local/state/supertree/repos`.

**`st new` ran a full install instead of linking** — the main checkout's lockfile
differs from the new tree's, usually because you have uncommitted lockfile
changes on main. Intended.

**The agent started fresh instead of continuing** — check `st doctor`, the
configured harness, and that tree's `seen` marker. Each agent keeps a separate
marker and its own native history.

**OpenRouter is selected but no models appear** — run `opencode`, enter
`/connect`, choose OpenRouter, then use `/models` to select a model.

See [Customization](customization.md) for window order, agent selection, themes and repository hooks, or [Installation](installation.md) for setup and updates.
