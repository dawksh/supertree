# Customization

[← SuperTree](../README.md)

The default workspace reads `~/.config/supertree/config` as trusted shell configuration. Run `st config` for interactive settings. Native workspaces use a [separate TOML configuration](native.md#configuration). See [Keys](commands.md#keys) to change tmux shortcuts.

## Windows

Set `ST_WINDOWS` in `~/.config/supertree/config` to choose which tmux windows
each tree receives and the order in which they appear:

```sh
# Default terminal-editor layout
ST_WINDOWS='agent vim shell'

# VS Code or another external editor
ST_WINDOWS='agent shell'

# No coding-agent window
ST_WINDOWS='vim shell'

# Minimal session
ST_WINDOWS='shell'
```

The supported logical names are `agent`, `vim`, and `shell`. `agent` resolves to
the configured harness name, such as `codex`; `vim` runs Neovim and labels its
tab `nvim`. At least one unique window is required.

Any other name is a custom tab. Give it a command with `ST_TAB_<name>`; names
use letters, digits and `_`. The command runs through `sh -c` in the worktree,
and the tab drops to a shell when it exits:

```sh
ST_WINDOWS='agent vim shell dev git'
ST_TAB_dev='npm run dev'
ST_TAB_git='lazygit'
```

Program panes share the workspace background (`#121212` in the dark theme).
Codex and shells inherit it for default-colour cells. Neovim launched through
Supertree gets a local palette overlay for its surfaces and syntax, including
after a lazy colourscheme loads. Your Vim configuration, plugins, mappings and
buffers stay in place; Vim opened outside Supertree keeps its usual theme.
Set `ST_PROGRAM_THEME=native` in the Supertree config to keep native program
themes and terminal backgrounds, or use `ST_THEME=ansi` for terminal-owned colours.
The editor overlay applies to newly launched Vim instances. An existing editor
can load it with `:lua dofile('/path/to/supertree/bin/st-lib/program-theme.lua').setup()`.
Split panes get a quiet divider; a single program uses the full area.

Tree sessions show their configured windows as tabs at the top (`1 agent`,
`2 vim`, `3 shell` by default), with a cyan label and filled background on the
active tab. The current repository and branch appear on the left. Other tmux
sessions keep your own status line.

When an agent in another tree starts waiting for you, tmux shows a short notice
(`◆ webauth/feat-otp needs you · M-w`) to every terminal looking at a different
tree. Messages from the window keys (`M-e`, `M-1` … `M-9`, `M-Tab`) also appear
on tmux's message line. Set `ST_STATUS_RIGHT=1` in the config to add a running
count on the right of every tree's status line (`◆ 2 need you · M-w`). Set
`ST_NOTIFY=1` to also send a local desktop notice when an agent starts waiting
for you (via `osascript` on macOS or `notify-send` on Linux). Both settings are
available in `st config`.

Order controls startup focus, `M-1` through `M-9`, and the pair switched by
`M-e`. Reopening a tree adds newly configured windows and selects a newly
configured agent, while keeping other open programs running. Set `ST_SHELL`
in the config to override your login shell for new shell tabs and program
fallbacks. Re-run the installer once
after upgrading from v0.3.0 so the positional tmux bindings are installed.

## Sidebar

Every tree window gets a narrow pane on the left listing all trees, grouped by
repository:

```
webauth
  · main          closed
  ● feat-otp      agent running (bold: the tree you are in)
  ◆ crypto-mon    agent waiting for input

fe
  ✓ old-branch    agent exited
```

Branches retain their full names. Long names are clipped at the sidebar edge;
the top bar and picker show the full repository and branch.

Double-click a tree to switch to it (a single click moves the highlight). The
agent's tab mirrors its state: `●` working, `◆` needs you, `✓` done. Done only
means the agent exited; it does not say the work succeeded.

`M-j` / `M-k` step through open trees without touching the sidebar. Every switch
lands in the tab's program pane, never in the sidebar. In the sidebar, Enter
switches to the highlighted tree (`j`/`k` move, `g`/`G` jump to the ends, `l` opens, `h` or `q` go back), `n` opens the new branch flow,
`d` deletes the highlighted tree (same checks and y/n prompt as `st rm`, in a popup),
`m` marks trees so one `d` deletes them all after a single prompt (trees with unsaved work are skipped),
Escape returns to the tab, and Ctrl-R reloads by hand. `M-s` focuses the sidebar
and moves its cursor back to the tree you are in. `M-B` hides or shows it
everywhere; when it shows the sidebar it also focuses the one in the current
window.

One background refresher per tmux server checks agent states every two
seconds while a client is attached or an agent is running or waiting. When
all workspaces are detached and quiet, the interval grows to eight seconds.
Opening a workspace with `st` returns it to two seconds.
The refresher checks the tree list when sessions change or about every 30
seconds. It sends updates to attached sidebars over fzf's `--listen` sockets
under `~/.local/state/supertree/sidebar/`. Detached sidebars catch up on
reattach.

The worktree picker can reuse the refresher’s worktree paths and identities
for up to 40 seconds. It still reads current agent states and recent history
when it opens. A missing or stale snapshot triggers fresh discovery. The
picker checks the selected checkout before opening it, and the preview
reads its Git status on demand.

Visible pane borders share a Git check per working directory. The branch
and tracked changes refresh about every six seconds or on the next poll
after switching directories. The refresher also drives tab and status-line
states and the "needs you" notices with sidebars off. It stops when the
last managed session closes. It also closes a window whose only remaining pane is its
sidebar, for example after you `exit` the shell beside it; if that was the
tree's last window, you are moved to another session instead of being
disconnected. A sidebar closed by hand comes back within a few seconds; use
`M-B` to hide sidebars.

```sh
ST_SIDEBAR=0           # never add sidebars
ST_SIDEBAR_WIDTH=24    # columns
```

`st doctor` reports a sidebar width outside 12 to 80 columns.

The sidebar needs `curl` and an fzf recent enough for `--listen`, `--id-nth`
and `--gutter`. Sessions opened before upgrading get their tabs and sidebar the
first time you switch into them (`st go`, `M-j`/`M-k`, the sidebar or `M-w`);
their running programs are left as they are.

## Agent harnesses

The installer creates `~/.config/supertree/config`. Change `ST_HARNESS`, then
close and resume a tree to rebuild it cleanly with the new agent window:

```sh
ST_HARNESS=codex       # claude | codex | openrouter
```

| value | terminal program | continuation command |
|---|---|---|
| `claude` | Claude Code (`claude`) | `claude --continue` |
| `codex` | Codex CLI (`codex --no-daemon`) | `codex --no-daemon resume --last` |
| `openrouter` | OpenCode (`opencode`) connected to OpenRouter | `opencode --continue` |

For OpenRouter, launch OpenCode once, run `/connect`, and select OpenRouter. API
keys remain in OpenCode's own credential store; supertree does not read or copy
them.

Custom terminal agents work too:

```sh
ST_HARNESS=aider
ST_HARNESS_COMMAND='aider'
ST_HARNESS_RESUME_COMMAND='aider --resume'
```

The harness name becomes the tmux window name and must contain only letters,
digits, `_`, or `-`. The config is sourced as shell code, so only put commands
there that you trust. `ST_HARNESS` in the environment overrides the config for
one invocation.

## Creating a tree

`st new` does these things; all but the worktree are skipped with `--bare`:

1. **Pre-create** — for a new branch, runs `ST_PRE_CREATE` in the main checkout
   and picks the start point: `--from`, else `ST_BASE_BRANCH`, else current HEAD.
   If the hook fails, no worktree is created.
2. **Worktree** — `git worktree add` under `~/projects/.worktrees/<repo>-<id>/<branch>-<id>`.
3. **Deps** — symlinks each `ST_LINK_DIRS` entry from the main checkout, but only
   when the lockfile is byte-identical. If it differs, runs `ST_INSTALL_CMD`
   instead, so a branch that changed dependencies never silently runs main's
   `node_modules` or writes into it.
4. **Env** — copies each `ST_COPY_GLOBS` match from the main checkout. Copies,
   not symlinks, so a tree can diverge.
5. **Hook** — runs `ST_POST_CREATE`.

In a terminal, the install and the hook each show as one live line with the time
taken so far and their last three lines of output. If one fails, choose Enter to
open the tree anyway, `r` to run it again, or Escape to stop; the worktree is kept.

Build output (`.next`, `dist`) is never shared between trees.

### Per-repo config

Optional `.supertree` at the repo root, sourced by `st new` after you trust its
current contents:

```sh
cat .supertree    # review the commands it contains
st trust          # records this version for the repository
st new feat-otp
```

If `.supertree` changes, `st new` stops before creating a worktree. In a
terminal it shows what changed since you last trusted it (the whole file the
first time) and lets you press `t` to trust it, `v` to open it in your editor,
or Escape to stop; elsewhere it fails until you run `st trust` again.
`st trust --show` prints the same view. `st new --bare` does not execute it.

Example `.supertree`:

```sh
ST_LINK_DIRS=(node_modules)      # symlinked from main when the lockfile matches
ST_COPY_GLOBS=('.env*')          # copied from main
ST_INSTALL_CMD='npm ci'          # used when the lockfile differs (the default)
ST_LOCKFILES=(package-lock.json yarn.lock pnpm-lock.yaml bun.lockb)
ST_POST_CREATE='echo "PORT=$((3000 + ST_TREE_INDEX))" >> .env.local'
ST_BASE_BRANCH=dev               # new branches start from dev
ST_PRE_CREATE='git fetch origin dev:dev'   # fast-forward local dev first
```

`ST_PRE_CREATE` runs in the main checkout, only when the branch does not exist
yet, and gets `ST_TREE_BRANCH` and `ST_BASE_BRANCH`. `git fetch origin dev:dev`
updates `dev` without checking it out and refuses if `dev` has diverged or is
checked out somewhere; use `git -C <that checkout> pull --ff-only` in that case.

The hook gets `ST_TREE_DIR`, `ST_TREE_BRANCH` and `ST_TREE_INDEX`.
`ST_TREE_INDEX` is a stable small integer per tree — derive a dev server port
from it so two trees can run at once.

The file is sourced as a shell script, so it runs as you. Only trust its contents
after reviewing them. Global user config remains sourced on every invocation.
Trust covers only `.supertree` itself, not any script or file it sources or
runs; review those too.

The default `ST_INSTALL_CMD`, `npm ci`, runs the branch's own package install
scripts (such as `postinstall` and `prepare`) whenever its lockfile differs from
main's, so be careful creating trees from branches you do not trust.

## Output

In a terminal, messages are styled rows (`✓ removed …`, `! branch …`, `✗ …` with a
`try` hint). Set `NO_COLOR=1` to drop colour, or `ST_ASCII=1` for ASCII glyphs.
Some terminals can be set to draw symbols like `●` and `◆` two columns wide, which
shifts rows and tabs out of line; `ST_ASCII=1` fixes that.
Supertree uses explicit colours rather than your terminal's theme. Dark UI surfaces
use neutral charcoal (`#121212`) and matching RGB and 256-colour grays; accent
colours use approximations in 256-colour mode. Program panes use the workspace
surface by default; `ST_PROGRAM_THEME=native` keeps their terminal background.
Terminals limited to 16 colours use their own palette. Set
`ST_THEME=light` in the config for a light background, or `ST_THEME=ansi` to use
your terminal theme's own colours. `st _palette` prints every colour as your
terminal draws it. Any other `ST_THEME` value is drawn as dark, and `st doctor`
reports it. The pickers and the sidebar use the same colours and ignore
`FZF_DEFAULT_OPTS`, so your own fzf theme does not change them.
The Go controls and sharing messages use these same eight roles: cyan actions,
amber input/warnings, blue running, green verified success, red errors, muted
secondary text, and magenta repositories. Waiting questions receive bold
emphasis; a completed agent turn does not imply that the shared goal succeeded.
Existing tab/split/sidebar shortcuts remain unchanged. The local launcher forwards
theme and ASCII preferences into the controls, including popup launches. Terminal
fonts stay under your terminal's configuration.
When output is piped or redirected, `st` prints the plain `:: msg` and `st: msg`
lines it always has, so scripts keep working.
