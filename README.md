# supertree

Work on several branches of the same repo at once, each in its own git worktree
and configurable tmux session, with your chosen coding agent and terminal tools
already running.

Run `st` on its own to reopen your most recent tree. If that tree is unavailable,
Supertree opens the tree in your current checkout or focuses the tree list at home.
Open a tree to get your agent, editor
and shell as tabs. One key switches between trees,
one key flips between your primary windows, and two keys leave tmux while keeping
the tree running. Closing a tree with `st down` lets you reopen the agent in the
same conversation.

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

```
 Supertree                 1. codex ●   2. nvim   3. shell      webauth/feat-otp
 n new · d remove
 webauth                │
   · main               │  claude
 › ● feat-otp           │
   ◆ crypto-mon         │
 fe                     │
   ○ old-branch         │
```

---

## Install

```sh
curl -fsSL https://github.com/dawksh/supertree/releases/latest/download/install.sh | bash
```

The installer first asks which coding-agent harness to use: Claude Code, Codex,
or OpenRouter via OpenCode. It writes the choice and default window layout to
`~/.config/supertree/config`, checks the dependencies required by that layout,
and offers to install anything missing. Nothing is installed without a yes; if
there is no terminal to answer on, it skips and carries on.
In an interactive terminal, each stage fills the screen and downloads show a
branching ASCII animation. Redirected output remains a plain log.

Then it installs `st` and its versioned `st-lib-*` module directory to
`~/.local/bin`, the tmux fragment to
`~/.config/supertree/`, and adds one `source-file` line to `~/.tmux.conf`
(backing it up first).

Overrides:

```sh
ST_VERSION=v0.1.0 …     pin a release instead of latest
ST_CHANNEL=canary …     follow canary releases instead of stable (remembered)
ST_PREFIX=~/bin …       install st somewhere else
ST_CONFDIR=~/.tmux …    put the tmux fragment somewhere else
ST_NO_TMUX_CONF=1 …     do not touch ~/.tmux.conf
ST_YES=1 …              answer yes to every prompt (CI, dotfile bootstraps)
ST_HARNESS=codex …       choose claude, codex, or openrouter non-interactively
ST_WINDOWS='agent shell' … choose and order tmux windows
ST_WITH_NEXT=1 …        include the experimental Go core (default: shell-only)
ST_INSTALL_MODE=native … opt-in native beta; no tmux/fzf or dotfile changes
```

To include the workspace core without installing Go:

```sh
curl -fsSL https://github.com/dawksh/supertree/releases/latest/download/install.sh | ST_WITH_NEXT=1 bash
```

Prebuilt core binaries support macOS and Linux on Intel/AMD 64-bit and ARM64.
Updates and repairs preserve your choice. `ST_WITH_NEXT=1 st repair` adds or restores
the core for the installed release; `ST_WITH_NEXT=0 st repair` removes it after
checking native hosts, while keeping its workspace database and a matching client.
Shell-only installation works on other
platforms and with releases that predate the Go assets.

### Native opt-in installation

The native beta uses the same command and four prebuilt binaries. This checkout's
installer supports the following mode; a published release must contain these
changes before its download supports it:

```sh
curl -fsSL https://github.com/dawksh/supertree/releases/latest/download/install.sh | ST_INSTALL_MODE=native bash
cd /path/to/your/repository
st native
```

Installation needs Bash, curl, tar, SHA-256 (`shasum` or `sha256sum`) and Git.
The downloaded core needs no Go compiler, C runtime toolchain, tmux, fzf, browser,
new terminal app or system service. Install your preferred editor and coding agent
separately; unavailable recipes are reported without preventing other tabs from
opening. Native mode uses its own TOML configuration and built-in Codex, Neovim
and login-shell recipes. The installer leaves legacy config, tmux bindings and
terminal/shell dotfiles untouched. `st native config import --write` explicitly
imports existing legacy choices without replacing an existing native config.

The install mode is remembered for update and repair. Bare `st` still follows
the legacy workflow unless you explicitly configure `ST_RUNTIME=native`.
`st open` remains the explicit legacy entrypoint; it requires tmux/fzf and leaves
native programs running in their separate host.
If the install directory is missing from your shell's PATH, follow the printed
`export PATH=...` instruction; no shell profile is edited automatically.

For a first keyboard walkthrough: open `st native` inside a Git checkout;
Option-1/2/3 select recipe tabs, Option-w opens the buffer picker, Option-r creates
a worktree, Option-v adds a split, Option-m merges a tab, and Option-Shift-v
borrows a terminal from another buffer. Option-u returns it. Option-x confirms
stopping and removing a pane; Option-q detaches while programs keep running.
Run `st native` again to reconnect. Option-/ shows effective keys and
Option-Space opens the searchable action palette. Terminal Option/Alt mappings
and configuration examples are described below.

### From source

The separate [native terminal-stack experiment](experiments/terminal-stack/README.md)
tests the feasibility of a native Go terminal multiplexer.
It has its own Go module and explicit launcher; ordinary `st` and `./dev open`
continue using the released workflow below. Its dependency and terminal acceptance
gates remain separate from passing the existing product tests.

The native metadata foundation is internal: `core.OpenNative` and `rpc.ServeNative`
select Git-only discovery and versioned `buffer.inspect`/`buffer.save` commands.
`buffer.edit` applies revision-checked placement, hide, move, split-ratio and
split-order changes to one saved tab. Hidden terminals retain their identity;
placing an existing terminal twice or hiding an active loan is rejected. These
commands change saved arrangements only; the native workspace client below
provides live multi-pane composition, merge and borrow controls.
They preserve per-worktree tab order, split arrangements, terminal ownership and
loan placeholders across core restarts. Compound saves require every affected
revision and commit atomically; they never launch, stop or resize programs.
Layouts use explicit node IDs, `columns`/`rows` axes and integer percentage ratios
from 5 to 95, bounded to 64 KiB, 255 nodes and 32 levels per tree buffer. Focus,
zoom and narrow-terminal fallback are computed without changing the saved layout.
The native terminal host is also opt-in. It owns PTYs, screens and bounded
history in its own process; closing a client or restarting the workspace core
does not stop its programs. Normal launches retain their existing runtime.

Build the checkout with `./dev build`, then explicitly manage a private host:

```sh
bin/st-next terminal host start --state "$PWD/.dev/native-host"
bin/st-next terminal inventory --state "$PWD/.dev/native-host"
bin/st-next terminal host stop --state "$PWD/.dev/native-host" --force
```

The final command explicitly stops that host's programs, including unsaved
editors. Attach to an existing terminal from any terminal emulator:

```sh
st native attach --state "$PWD/.dev/native-host" --terminal <id> --generation 1
```

Option-q detaches without stopping the program; Ctrl-a and Ctrl-c go directly
to the child. This explicit entrypoint uses neither tmux nor fzf. Reattach to
the same ID/generation to recover its current screen, including an unsaved
editor, at the new terminal size. Only one attachment owns input and geometry;
`--read-only` adds a viewer without resizing or typing. Exited programs retain
their last screen and exit status until an explicit restart. The client restores
terminal modes and the alternate screen on normal exit; after a forced client
kill the outer terminal may need `reset`.
The experimental workspace client composes native tabs and split panes. Run it
inside a checkout:

```sh
st native
# Stop control only; programs remain in the independent terminal host:
st native daemon stop
```

`st native` (or `st native open`) starts the native control daemon and terminal
host when they are not running, selects the worktree containing the current
directory (`--workspace <id>` chooses one explicitly), and attaches. The first
open of a worktree starts one tab per configured program, in the configured tab
order, and saves them as its buffer. Later opens reattach to the same programs
and never start a second set, even after detaching, closing the terminal or
restarting the control daemon. An interrupted first open resumes with the
programs it originally recorded. If some tabs start and others fail (for
example at the host's terminal limit), the started tabs are saved and opened,
and the reason is printed after you detach; start the missing ones with
Option-v. `--read-only` attaches without starting anything.

Native state lives in `$ST_STATE-native` (default
`~/.local/state/supertree-native`), beside rather than inside the legacy state;
override it with `--native-state` or `ST_NATIVE_STATE`. Legacy and unmarked
nonempty roots are rejected. Native mode ignores the legacy socket override and
never starts, closes or attaches tmux sessions or runs fzf; removal only checks,
read-only, whether the worktree still has a tmux session. Ordinary `st`, `st open`, `st go` and `st new` are
unchanged. Lower-level commands remain available: send JSON arguments on stdin
to `st native invoke --method <command>`; `command.list` supplies the schemas.

`st native new <branch> [--from <base>] [--repo <path>]` creates a worktree
through the same steps as `st new` (trust check, pre-create hook, dependency
setup and post-create hook) without tmux, then opens it natively. It never
prompts: an untrusted or changed `.supertree` creates nothing until `st trust`.
If a setup step fails, the worktree is kept and its path is reported; run
`st native` there to open it.

Inside the workspace, Option-r (or `+` in the sidebar, or "New worktree..." in
the buffer picker) walks through repository → branch name → base → starting
tabs → review. Arrows, typing and Enter work at every step; Escape goes back
with earlier answers kept; Ctrl-G cancels. At the base step, Enter uses what
you typed unless you arrow to a listed branch. Nothing touches Git until
Create, which runs the same `_create` as `st native new` and opens the new
buffer. If setup fails, choose to open the kept worktree anyway or leave it
closed; if opening fails after creation, you can retry opening without
creating again. Failure messages name a log file with the full setup output.
Detaching while a creation or removal runs asks for a second press; the shell
command then finishes in the background, but the new worktree is not opened
(run `st native` there) or the removed one's layout is not forgotten.

"Remove this worktree" in the action palette (Option-/) is guarded across both
runtimes. It refuses the main checkout and any buffer with a borrowed or lent
terminal, then runs `st rm --check` (uncommitted, unpushed and mid-rebase
guards). It lists the programs it will stop and asks to confirm; unsaved work
requires typing the branch name. After you confirm, it runs those guards again
and re-reads the running programs before stopping anything. If the worktree still has an open tmux
session, it refuses and asks you to close it with `st down` first, rather than
closing tmux programs it did not list. It stops the native programs, waits for
them to exit, runs `st rm --native`, then forgets the buffer and frees the
host's slots for its terminals; historical launch receipts remain replay guards.
`st rm` and `st remove all` refuse while native programs still run in that
worktree, and also refuse when they cannot check a native host
that exists but does not answer. It checks the default native state and any
root that `st native` was run with. For a worktree that no longer exists, the
same action offers to forget its saved layout. Creation and removal stop waiting for setup output
two seconds after the shell exits, so a hook that leaves a background job
(such as a dev server) does not block them.

To make bare `st` open native mode, set `ST_RUNTIME=native` in the shell config
(`~/.config/supertree/config`). Without it, `st` and every other command keep
their tmux behavior. From a source checkout, `./dev native` runs this checkout
natively in its own namespace (`.dev/native`, `.dev/native.toml`), separate
from the tmux sandbox and any installed release. Its first run writes
`.dev/native.toml` by importing `.dev/config`, so it opens the same agent,
editor and shell tabs as `./dev`. A worktree's tabs are chosen on its first
open; to start over, run `./dev native daemon stop` and
`bin/st-next terminal host stop --state .dev/native/native-host --force` (this
ends the sandbox's native programs), then delete `.dev/native` and
`.dev/native.toml`.

If a configured program is not installed, the first open still starts the
other tabs and names the missing one; add it later with Option-v.

| Workspace key | Action |
|---|---|
| Option-w | Buffer picker, most recently used first (Enter returns to the previous buffer); arrows, Enter, Escape |
| Option-1…9 | Ordered tab slots |
| Option-j/k / Option-Tab | Next/previous buffer / return to last buffer |
| Option-B / Option-s | Toggle sidebar / focus sidebar; Escape returns to the pane |
| Option-n/p / Option-e | Next/previous tab / toggle the first two slots |
| Option-h/l or Option-arrows | Focus a pane |
| Option-Shift-h/j/k/l | Move the focused pane |
| Option-z | Zoom the focused pane |
| Option-c | Frozen scrollback, keyboard selection and copy |
| Option-r | New worktree (repository → name → base → tabs → review) |
| Option-Shift-r | Resize: arrows adjust the nearest split, Enter saves, Escape cancels |
| Option-o | Restart a stopped program, hide, restore, move, tab reorder, and confirmed close/force close |
| Option-x | Confirm stopping the focused program and removing its pane |
| Option-v | Fresh recipe or existing terminal beside the current pane |
| Option-m | Merge another local tab into this tab |
| Option-Shift-v | Borrow a terminal from another buffer |
| Option-u / Enter on a source holder | Return a merged or borrowed terminal |
| Option-/ / Option-Space | Effective keys / searchable action palette |
| Option-q | Detach |

A buffer has one writable view; add `--read-only` for another viewer. Hidden
panes keep running at their last size. Narrow windows temporarily show one pane
without changing the saved arrangement. A merge or loan preserves the terminal's
owner, cwd, PID, generation and conversation; it leaves a source holder, rather
than copying a conversation. Detach retains loans. Conflicting views and stale
revisions fail explicitly. Background updates preserve selection and never
redirect input to a newly selected pane.

If another terminal still owns a buffer, ordinary attachment reports a conflict.
Use `st native open --takeover` (or `st native workspace --workspace <id>
--takeover`) to explicitly disconnect that buffer's old writer. The palette and
Option-o offer **Take over writable view**, with Cancel selected first. Takeover
revokes the old view/input tokens and waits for its already accepted writes to
finish before granting the replacement. It preserves program identities, saved
placements and PTY sizes; the new writable client's ordinary layout may then
resize the programs to fit its terminal. Read-only attachment cannot take over,
send input or resize programs. This control is optional and has no default key.

Managed buffers use `pane.edit`, `pane.split`, `tab.reorder`, `tab.merge`,
`terminal.borrow` and `terminal.return`; raw metadata saves cannot bypass their
input fences. Each operation needs a stable request ID and expected revisions
for every affected buffer. Repeating the same request reconciles its outcome;
a different payload conflicts. Transfers journal their intent, quiesce the old
writer, commit the compound layout and loan, then activate the new binding.
Control restarts reconcile pending phases; host loss never automatically
relaunches an old operation. Direct writable single-terminal attachment remains
available for unmanaged terminals; use workspace attachment for managed panes.

Fresh programs use trusted user recipes, read when the client starts, from
`$XDG_CONFIG_HOME/supertree/config.toml` (default `~/.config/supertree/config.toml`).
`--native-config` wins over `ST_NATIVE_CONFIG`, which wins over that file; only
one file is read, and a missing default file means built-in defaults. Project
files never supply native config. The minimal format is:

```toml
version = 1
tabs = ["agent", "editor", "shell"]  # Optional: programs a new buffer opens, in order
[programs.agent]
role = "agent"
fresh_argv = ["codex", "--no-daemon"]
resume_argv = ["codex", "--no-daemon", "resume", "--last"]  # Optional
cwd = "."
env = { CODEX_HOME = "/path/to/codex-home" }  # Optional overrides
[programs.editor]
role = "editor"
fresh_argv = ["nvim"]
cwd = "."
[programs.shell]
role = "shell"
fresh_argv = ["/bin/zsh", "-l"]
cwd = "."
```

Arguments are literal argv; cwd must resolve inside the owning worktree. A
worktree's first native open always runs `fresh_argv`. When a program has
exited or was lost (for example after a reboot), Option-o → Restart offers the
recipe's `resume_argv` (continue its conversation), the current `fresh_argv`,
or the previous command unchanged; the restart keeps the terminal's identity,
worktree and directory as the next generation. The recipe is remembered for
each program started by an open or by Option-v, even after its pane moves; a
borrowed pane restarts in the worktree that owns it. Resuming runs the trusted
recipe's command: the built-in Codex `resume --last` and imported harness
continue commands select their most recent conversation for that directory.
They can select a conversation started through tmux or another terminal there;
they do not identify a particular previous native conversation. Configure an
explicit session ID in `resume_argv` when the harness supports it. Reattaching
to a program that is still running preserves its exact conversation.
Missing configuration uses the recipes above (with
`$SHELL`, falling back to `/bin/sh`). Without `tabs`, a new buffer opens agent,
editor and shell (those that are configured), then other programs by name.
`tabs` must name distinct configured programs; it affects only a worktree's
first open. Unknown fields, duplicate TOML keys and oversized files are rejected. Native key overrides and an optional prefix use
the same versioned file:

```toml
[bindings]
"buffer.pick" = "ctrl+b"
# An empty string unbinds an action. Help lists every stable action name.
[keyboard]
prefix = "ctrl+x"  # Optional; no prefix is enabled by default.
[theme]
name = "ansi"      # Follow your terminal palette; dark, light or plain override it.
[sidebar]
visible = true
width = 27         # 16-60 columns
```

`st native config` (or `show`) prints the effective config with its source file
and the keys that came from built-in defaults. `st native config path` prints
the file in use. `st native config import` converts the resolved legacy shell
settings (`ST_WINDOWS`, `ST_HARNESS`, `ST_HARNESS_COMMAND`,
`ST_HARNESS_RESUME_COMMAND`, `ST_SHELL`, `ST_TAB_<name>`) into native TOML and
prints it; `--write` saves it only when no file exists. Custom command strings
stay shell strings run the way tmux mode ran them: a custom harness through
bash (resuming falls back to a fresh start, as before) and custom tabs through
`/bin/sh -c`. The editor keeps Supertree's Neovim theme; the paired-agent editor
bridge is not imported. Unlike tmux mode, a native tab whose program exits
keeps its final screen for a restart instead of dropping into a shell.

After an explicitly configured prefix, press the usual Meta shortcut without
Meta (for example Ctrl-x then n for the next tab). Repeat the prefix to send it
once to the program; Escape cancels it. Unknown sequences pass
through to the same pane. Conflicting keys and unknown actions fail before raw
mode starts. Ctrl-a and Ctrl-c remain child input unless explicitly rebound.
"Reload config" in the action palette re-reads the file and validates all of it
before applying bindings, prefix, theme and sidebar together. Errors name the
file and the field or line, and the last good config stays active, so help and
detach stay reachable. Recipe changes affect only future starts and restarts;
running programs, their PIDs and conversations are untouched.
New execution also verifies the checkout's Git registration and administrative
backlink; recreating a deleted checkout's directory does not reauthorize it.
If a fresh split is definitively refused before admission, its new pane and
identity are removed together while its failed request outcome remains saved.
Use a fresh explicit split to try again. Uncertain launches retain their recovery
information and are never assumed safe to repeat from missing inventory alone.

The sidebar groups saved buffers by repository in a stable order. Its arrows
change the highlighted row; Enter switches, and Escape returns to the same
program. The buffer picker searches cached labels, branches and paths; ordinary
keys and pasted text filter it, while Escape/Ctrl-g cancel. Tab and pane focus
are remembered per buffer for this client. Navigation works while the control
daemon is offline and never runs Git or saves a layout.
Chrome uses the shared Supertree theme and textual focus/status cues;
`ST_THEME=ansi`, `NO_COLOR` and `ST_ASCII` remain supported. Navigation uses
instant changes, without animation timers. By default the host retains at most
24 terminal IDs, including stopped programs, and 4,096 historical launch receipts.
A stopped host can be configured for up to 128 retained terminals; admission also
requires sufficient memory reservation (see capacity below).
Removing a worktree frees its terminals' live slots and screens; receipts remain
to reject delayed duplicate launches. Exhausting the receipt bound fails closed
for new starts while existing programs remain usable. Placement
history retains 4,096 request outcomes; hiding a pane does not free a terminal or
history slot. The unbound palette action "Release a hidden stopped terminal slot"
releases an owned, unplaced, unloaned terminal and discards its retained screen,
with Cancel selected first. It refuses running sessions, including surviving
background jobs. The durable retired identity and launch replay guards remain.
Interrupted retirement metadata cleanup reconciles on the next native session;
it never stops a program implicitly.

The native workbench uses a two-row header with a worktree breadcrumb and
numbered tabs. The sidebar lists repositories and worktrees; the footer keeps
one help hint, with navigation instructions shown only while navigating.
Terminal counts, branding, decorative text and repeated shortcut lists stay out
of the working view. Zoom, narrow layouts, read-only mode and errors remain visible.
Tabs show a single label (Codex, Nvim, Shell, or a custom tab name), and the
sidebar lists each worktree on one row. Pane headers show the program and loan
origin, with process state shown when it needs attention; they reserve their own
row outside the PTY screen.
Programs that exit on their own keep their final output. Option-x confirms a
stop and removes the pane after its jobs exit; if graceful stop fails, the pane
stays and force close is a separate confirmation in Option-o. A merged or
borrowed pane returns stopped to its source, preserving terminal ownership.
Closing the last pane selects another populated tab; the empty tab remains
available for Option-v. Closed terminals remain available through Restore hidden
terminal and Restart, and retain their host slot and launch history.
On short terminals the header collapses; below 72 columns the sidebar stays
out of the content until you focus it with Option-s. Empty tabs offer the keys
to start or restore a program.

Pickers share a compact framed layout with the query, choices and one hint line.
Routine availability labels and choice counts are omitted; multiple repositories
remain distinguishable and unavailable choices keep their reason. Tab opens the
complete selected label/path/action details;
arrows or Page Up/Down scroll, and Tab/Escape returns to the same query and
selection. Enter never executes an action while inspecting details. Ctrl-G
cancels the picker. Long queries keep the insertion end visible. The action
palette shows human-readable names and effective bindings; stable action IDs
remain searchable and appear in details.

Native mode follows your terminal's palette by default: foreground, background,
and ANSI focus/status colours come from your terminal profile. An explicit
`theme.name` takes precedence over `ST_THEME`; with neither set, it uses `ansi`.
Optional dark and light themes use neutral workspace surfaces and one muted cyan
focus accent; repository headings and decorative marks stay neutral. Program cells retain
both their explicit colours and terminal-default inheritance. ANSI/plain modes
leave chrome backgrounds to the terminal; plain/`NO_COLOR` removes owned chrome colours
and retains text markers and inverse selection. The terminal application still
controls fonts and line spacing. These visual changes do not change the host,
saved layouts, program definitions or existing workspace shortcuts.

Native and noninteractive commands do not query the outer terminal's colours
at startup. The legacy control UI performs its existing probe only when opened.

Option-c opens a frozen, text-only view of the focused terminal's retained
output. Programs keep running and draining output. Arrows (or h/j/k/l) move by
whole graphemes; Page Up/Down scroll, g/G goes to the beginning/end, and
Home/End moves within a row. Space or v anchors/cancels a selection; y or Enter
copies the selection (the current row when no anchor is set). Escape, Ctrl-g
or q returns to live output. These keys and paste never reach the program while
browsing. The view includes up to 256 primary scrollback rows plus the visible
screen, with a 1 MiB text budget that drops whole oldest rows when exceeded.
Alternate-screen applications expose their visible screen without mixing in
shell history. Rows retain terminal wrapping without reconstructing logical
unwrapped lines. `/` searches literal text at whole-grapheme boundaries; Enter
keeps the match and n/N goes forward/backward with wrapping. Escape/Ctrl-g while
editing the query returns to its starting position; Escape again returns live.
Queries are bounded to 256 bytes and 4,096 matches, with pasted queries treated
as search text. The Terminals action lists visible, hidden, away and stopped
programs; Enter focuses a placed pane or explicitly restores a hidden one.

Native workflow macros are client-owned workspace actions, available in the
palette: Start recording, Stop recording, Replay last, Repeat last, Save last,
Run named workflow, Cancel, and Macro result. Recording includes acknowledged
layout changes, navigation, worktree creation/open and named program recipes.
It never stores terminal keystrokes, pasted prompts, clipboard contents, writer
tokens, argv/environment captures or approval responses. Starting a new program
records its recipe name. Stop recording waits for the current action's reply.
Unsupported operations stop recording instead of inventing a replay step.
Ctrl-C and Ctrl-G cancel workflow confirmations, including from their details.
Escape first closes details; another Escape or the Cancel row cancels the
confirmation. Ctrl-C in a live program remains child input.

Set `keyboard.profile = "emacs"` to opt into F3 (start) and F4 (end recording,
then replay on subsequent presses). Function keys remain child input by default.
Bindings can override the profile, including `macro.record`, `macro.stop`,
`macro.replay`, `macro.repeat`, `macro.run`, `macro.save`, `macro.cancel`,
`macro.result`, and `workflow.<name>` for a particular configured workflow.
Help and the action palette show the effective bindings.

Save last appends a new `[macros.<name>]` definition to the native TOML file,
preserving existing recipes, comments and formatting. Existing names are never
replaced. Edit steps/parameters or delete the table (and its binding) in that
same file, then Reload config. Invalid actions, arguments, selectors, recursive
macro calls and binding collisions keep the last good configuration. Save last refuses
symlinked configuration; edit its target manually and reload instead.

For an existing configuration with agent/editor/shell recipes, define a trusted
`tests` program recipe such as `fresh_argv = ["go", "test", "./..."]`, then add:

```toml
[macros.feature]
version = 1
[macros.feature.parameters.branch]
type = "branch"

[[macros.feature.steps]]
action = "workspace.create"
as = "tree"
[macros.feature.steps.args]
repository = "/absolute/path/to/repository"
branch = "${params.branch}"
base = "main"

[[macros.feature.steps]]
action = "workspace.open"
[macros.feature.steps.args]
workspace_id = "${steps.tree.workspace_id}"

[[macros.feature.steps]]
action = "pane.merge"
[macros.feature.steps.args]
program = "editor"

[[macros.feature.steps]]
action = "tab.3"
[[macros.feature.steps]]
action = "pane.hide"
[[macros.feature.steps]]
action = "tab.1"
[[macros.feature.steps]]
action = "program.start"
[macros.feature.steps.args]
program = "tests"
```

`workspace.open` optionally accepts an ordered `tabs = ["editor", "shell"]`
selection of configured program names. Omission keeps the configured starting tabs.
Recorded worktree creation saves the selection made in the wizard; replay does
not add programs that were deselected. Empty, duplicate or unknown selections
are rejected before effects.

Parameters have string, branch, repository, base, program or integer types, with
optional defaults. Selectors occupy a complete argument value and reference a
parameter or an earlier named step's declared result; they never evaluate shell
text. The run freezes its definition, recipes and answers before starting.
There are at most 32 named workflows, 64 steps each and 16 repeats. Each step
waits for acknowledgement; native mutations use run/step request IDs through
existing receipt paths. Repeat uses the same parameter answers each time;
creation still refuses an existing branch. Unknown delivery stops the run
without automatic replay.

Normal creation review, trust/setup and stop confirmations remain in force.
A new run colliding with an existing branch fails instead of adopting it.
While running, workspace keys belong to the workflow; Ctrl-g or Cancel stops
queued steps. Detach also cancels queued steps. Issued work may finish, and
created worktrees/programs remain; there is no rollback or background scheduler.
Macro result shows completed/failed steps, request IDs, parameters and returned
identities for recovery. These focus/navigation actions stay private to the
human client; optional agent collaboration remains a later milestone.

Copy explicitly sends an OSC 52 clipboard-write request, limited to 64 KiB, to
the outer terminal. It works over SSH when that terminal permits clipboard writes;
it never reads the clipboard. Terminal policy can ignore the request, so the
status reports that it was sent, rather than claiming the clipboard changed.
Child OSC 52 remains blocked. The action is `pane.copy` in effective help and
reloadable bindings; older loaded hosts report an unavailable capability without
being restarted or losing their existing input/attachment features.

Screen updates use bounded, complete snapshots with geometry revisions; slow
viewers coalesce updates while the host continues reading every PTY. Input has
per-attachment leases, sequence numbers and acknowledgements. Unacknowledged
input is never automatically replayed. Paste is limited to 64 KiB; an oversized
bracketed paste is drained and rejected before sending it to the program.
Outer incomplete controls are bounded to 4 KiB and oversized controls are drained
to their terminator before detaching. Child control-string storage is capped at
4 MiB; unknown mode numbers are ignored without retaining state. Mouse
forwarding and advanced graphics are not implemented. Use the workspace
client for multi-pane composition. Child clipboard, title and hyperlink escapes
cannot pass through to the outer terminal.

The native child profile is independent of the outer terminal:

| Surface | Contract |
|---|---|
| Environment | `TERM=xterm-256color`, `COLORTERM=truecolor`, `TERM_PROGRAM=supertree-native`; outer tmux/WezTerm/Kitty/iTerm session markers are removed. |
| Terminfo | Standard OS `xterm-256color`; no Supertree entry or `tic` installation is required. Applications that consult terminfo still need the OS's standard entry. A missing/unknown outer entry uses the built-in key decoder; it never changes the child profile. |
| Screen | UTF-8 graphemes (including wide, combining and ZWJ), 256-byte grapheme bound, wrapping, scrolling regions, main/alternate screens, resize without logical-line reflow, SGR ANSI/256/RGB colour and cursor visibility/shape. |
| Input | Legacy xterm press events, application cursor/keypad modes, Shift-Tab, xterm modifier parameters for navigation/F1–F12, Ctrl-c/Ctrl-z job control and mode-aware bracketed paste. Ctrl-j is the portable Codex newline binding; Shift-Enter is not guaranteed by legacy terminals. |
| Focus | Child-requested mode 1004 follows the focused writable pane, outer focus, and overlays; detaching/disconnecting blurs the previous writer. Older loaded hosts simply omit focus events. |
| Queries | Cursor position, device/status/mode reports are answered by the host, including while detached. Unknown modes report unrecognized and are not retained. |
| Unsupported | Kitty/CSI-u/modifyOtherKeys negotiation and release events, mouse forwarding, graphics, child clipboard/title/hyperlink passthrough. An outer decoder recognizing an enhanced key does not advertise that protocol to the child. |

Stage 10 verification (2026-12-01) is scoped to these checks:

| Environment | Verified | Remaining acceptance |
|---|---|---|
| macOS arm64, WezTerm `20240203-110809-5046fc22`, Codex `0.172.0` | Real multiline/Unicode paste, model submission, transcript paging, interruption, client death/reconnect with the same conversation, approval UI and declined write; isolated full vet/race/shell suite. | Broader daily use and other terminal profiles, including cmux. |
| macOS and Linux amd64, Nvim `0.11.3`, Vim `9.1`, Bash and Zsh `5.9` | Real unsaved editor text and resize, shell suspend/foreground/interrupt, host/UI tests, input-mode fixtures, terminal cleanup after detach and rejected oversized paste. Linux tests use a private binary/runtime without installing Go or a terminal app. | Other versions, distributions and personal editor/shell configuration. |
| Plain SSH to Linux, Codex `0.171.0`, `gpt-6-luna` | All eight authenticated harness checks: startup, multiline/Unicode paste, real model submission, transcript paging, same conversation/programs after client death, active-turn interruption, real approval UI and declined write. Frozen history/copy transport and exactly-once fixture input also passed. | Other SSH clients and latency profiles. |

Live acceptance requires a complete Codex installation with its matching helper
executables beside the CLI. The Linux run used a private complete bundle via
`--codex-bin`; a standalone CLI missing `codex-code-mode-host` could render and
chat but could not execute commands. The verifier observes an active turn and
checks it again immediately before sending an interrupt. If the observed turn
has completed, it refuses the key instead of sending Ctrl-c to an idle harness.

Low-level `terminal
ensure`, `inspect`, `screen`, `stop` and `restart` consume a single JSON request
on stdin, with the host's current `epoch` and a `launch` or `target` object.
`launch` contains `request_id`, `terminal_id`, `generation` and `definition`;
`target` contains `terminal_id` and `generation`. Definitions contain
`workspace_id`, an absolute `executable`, an `args` array, absolute `directory`,
the complete `environment` map, `columns` and `rows`. Launch payloads travel over
stdin/the socket and private state; inventory and host command lines omit argv
and environment values.
Repeat the same request ID/definition to reconcile a lost launch reply. A changed
request conflicts; restart explicitly uses a fresh request ID and the next
generation, after its old session has stopped. It keeps the terminal's worktree
and directory; `terminal.restart` may pass a replacement `definition` (for
example a resume command) for that same worktree and directory.

`core.OpenNative` exposes `terminal.launch`, `terminal.inspect`, `terminal.stop`
and `terminal.restart`, using `StateDir/native-host`. Launch/restart first persist
a controller intent, then reconcile the independent host's durable receipt.
New execution attempts refresh Git discovery and require the saved cwd to remain
inside the available owning worktree. Obsolete paths after a move/removal are
rejected; retries of executed requests can still reconcile their receipts.
Neither core startup nor these inspections automatically starts a host. A new
host epoch reports old active receipts as `lost` and never replays them; host
crash/reboot does not preserve PTYs. Stop inventories the owned job-control
session, including background groups; jobs that deliberately create another
session are outside that scope. Stubborn jobs require explicit force.

Native recovery uses the explicitly selected private host directory. For the
default native root that is `~/.local/state/supertree-native/native-host`; when
using `--native-state`, append `/native-host` to that root. These commands never
search for or stop a different host:

```sh
st next terminal host diagnose --state /absolute/private/native-host
st next terminal host drain    --state /absolute/private/native-host
st next terminal host resume   --state /absolute/private/native-host
st next terminal host repair   --state /absolute/private/native-host
st next terminal host stop     --state /absolute/private/native-host
```

`diagnose` reads the process-held lock, negotiated capabilities, inventory,
receipt health, writer terminal IDs, writable workspace IDs and pending placement
IDs. It works without the control daemon, including with an unavailable or older
host. It omits argv, environment values, view/input tokens, screens and raw logs.
The private receipt database retains current launch definitions needed for
restart, separately from indexed historical fingerprints and compact outcomes.
Historical definitions are removed when a generation advances or an identity is
retired. The first start with the indexed format migrates a copy of the version-1
journal and retains its byte-exact private `receipts-v1.json` backup. That backup
can contain old argv/environment values: keep the entire directory private and
review it before sharing. Host errors do not echo launch payloads or damaged state.
The version-2 `receipts.json` marker makes older stopped binaries refuse the
namespace rather than overlook replay guards; keep the matching new binary.
An already loaded older host is never migrated or restarted automatically.
Corrupt, unsafe or future-version state fails closed without speculative repair.

`drain` pauses new launches and restarts for the current host epoch. Existing
programs, attachment, input, resize, stop and same-request receipt reconciliation
continue working. `resume` explicitly reopens admission. Drain does not stop jobs,
wait for completion, persist across host restarts, or automatically replace a
binary. `host stop` refuses while owned jobs remain; stop selected programs first.
Adding `--force` explicitly terminates that namespace's owned sessions, including
unsaved editor/harness work. Stopping only `st native daemon` leaves programs up.

`repair` acquires both startup and host locks, verifies the receipt journal, and
removes only a socket proven abandoned by a refused connection. It refuses live
or starting hosts, responsive/uncertain endpoints, non-socket paths and damaged,
unsafe or unsupported receipt state. It never deletes replay guards, repairs a
database by guessing, changes an epoch, signals a recorded PID or starts a host.
Preserve corrupt/future state for investigation and choose a separate namespace
for new work. An ordinary explicit host start can also replace its stale socket.

| Failure or update | Recovery behavior |
|---|---|
| Client dies / outer terminal closes | Socket leases expire or close; reopen the same programs. Explicit takeover can revoke a still-connected writer. |
| Control dies during launch or a layout/loan phase | Durable intent and host receipts reconcile on retry/reconnect; committed metadata completes its transfer; uncommitted transfers abort. Existing PTY streams keep working. |
| Input reply is lost | Delivery is uncertain. The client closes that input stream; reconnect explicitly and inspect. It never replays unacknowledged input. Returning while an earlier stream is still draining can briefly report `writer_busy`. |
| Slow viewer | Bounded snapshots coalesce; a blocked writer connection times out independently. Other programs continue reading output. |
| Host crashes / machine reboots | Old active receipts become `lost`, historical PIDs are cleared, and no launch is replayed. PTYs and unsaved editor contents are not recovered. Restart/resume requires an explicit action. |
| Owning worktree moves or disappears | Existing programs are preserved; new managed execution/restart requires an available owning worktree and a valid directory inside it. Reconcile old receipts without launching. |
| CLI binary replaced while host is loaded | The loaded host keeps its own executable/process lifetime. Clients check wire version and operation capabilities before effects. Compatible v1 clients attach; mismatches explain keeping the host and using its matching client. |

The native wire version remains 1; additive operations require advertised
capabilities and preserve existing hello/attachment fields. The private receipt
storage migration is versioned separately from the wire protocol. A new
client checks the control schema and required host features before opening new
programs. An older loaded host can lack takeover, drain and extended diagnostics;
that does not prevent its existing attachment features from working. A restart
is never forced to obtain a capability. Keep a matching client binary available
before replacing an experimental installation. The installer now retains the
previous command and its complete versioned modules under
`<prefix>/st-native-clients/<version>-<id>/`, including same-version repairs.
It prints the retained `st` path. These copies are never automatically pruned.
Use that command with the original `--native-state` to reconnect with a matching
client; the colocated `st-lib-<version>/st-next` also provides low-level
`native attach` and `terminal host diagnose` when control versions differ.

`st native installation` inventories the default native root, `ST_NATIVE_STATE`
or `--native-state`, and every root registered under the selected `ST_STATE`.
It reports control/startup locks, host compatibility, writers, views, and pending
placements without starting a service or printing argv, secrets or screens.
`--check-removal` exits unsuccessfully for running, starting, damaged or uncertain
namespaces. Updates/repairs preserve programs and state even if inspection is
unavailable. Core opt-out and uninstall refuse an unsafe inventory; they never
force-stop native programs. Stop selected programs, stop the host, then stop the
native control daemon explicitly before trying again. Explicit `host stop
--force` remains available when you intend to terminate unsaved work.

Uninstall retains native state, the registry and saved matching clients; it
does not erase receipts or native TOML. Custom native roots inside `ST_STATE`
are protected as well. Review retained clients/state manually before removing
them. Older installers without native lifecycle support are refused by update
when native state exists. A retained client is the rollback/attachment path;
rollback never downgrades private receipt databases, replaces a loaded host,
replays launches or restores PTYs after a host crash.

New hosts also advertise `compact-hello-v1`, `attach-size-v1`, `screen-runs-v1`
and `stream-hello-v1`.
Clients learn those features through the original full-inventory hello. Compact
handshakes then avoid transferring every terminal's status for each attachment;
ordinary hello and inventory still return the complete inventory. A writer can
request its first snapshot at the pane's size, after host admission and ownership
checks. Sparse screen chunks encode repeated cells as bounded runs, preserving
the complete current screen, colors and Unicode; dense chunks retain individual
cells. Older clients receive the original fields, and older loaded hosts use
the original attach/resize sequence. No feature requires restarting live programs.
An already-observed host epoch can negotiate a view or attachment in its first
request when `stream-hello-v1` is advertised; namespace, epoch and writer/binding
checks still run before granting it. Launch, stop, input and placement retain
their original handshake. A refused stream renegotiates before input; a lost
welcome never causes input replay. Explicit takeover also retains full negotiation.

Navigation paints the first current screen as soon as it arrives. It keeps the
previous frame for up to 50 ms before showing a connecting placeholder, avoiding
an extra empty-pane repaint while a fast connection finishes. Output still
coalesces at 60 Hz. Distinct worktree terminals can gain focus while the old
terminals' ordered input queues drain. A shared terminal replacement waits for
the old readers to finish; all retirement workers are joined at shutdown.
Recent-picker order writes run off the input loop with one pending update;
graceful detach flushes the latest order. A hard client kill can lose an unflushed
convenience-order update. The compositor clears or paints each cell once and
preserves wide-cell continuations, program colors and control filtering.

Default host capacity is 24 retained terminal identities, 4,096 launch/restart
receipts, 1,536 MiB of emulator reservations and a 128 MiB receipt database.
Capacity is frozen at host startup. Configuration accepts 1–128 identities,
64–8,192 MiB of reservations, 128–4,096 receipts and an 8–512 MiB database quota;
existing inventory/history must fit. Quota exhaustion refuses new starts before
spawning and never evicts replay guards or kills running programs. Reads, input,
attachment and stopping remain available. Growing the quota requires an explicit
host stop/start; config reload does not resize a loaded host.

For a **fresh separate namespace**, initialize its native root before configuring
the host subdirectory. This example reserves enough capacity for 60 terminals
and four temporary jobs; it does not affect your existing native namespace:

```sh
st native daemon start --native-state /absolute/private/scale-native
printf '%s\n' '{"version":1,"terminals":64,"memory_mib":4096,"receipts":4096,"ledger_mib":128}' |
  st next terminal host configure --state /absolute/private/scale-native/native-host
st next terminal host capacity --state /absolute/private/scale-native/native-host
st native open --native-state /absolute/private/scale-native
```

For an existing namespace, drain admission and explicitly stop its programs and
host first; configuration refuses a live host. Admission reserves 64 MiB per
retained emulator, including lost/stopped definitions. This is a conservative
reservation, not a hard process-RSS or child-memory cap. Screen bounds remain
2–240 columns × 2–100 rows, 256 history lines, and 256 UTF-8 bytes per grapheme.
Both clients cap outer renderer allocation at 481×202 cells; larger terminal
windows clip the working surface.
Inspection returns at most 16 screen rows per request. The maintained emulator
under `third_party/x-vt` is exactly the pinned upstream source plus the verified
Unicode, legacy modifier-key, bounded mode-table, alternate-history and scroll-margin patch; its MIT notice is
retained. `experiments/terminal-stack/trial verify-source` checks that provenance. The core now requires Go 1.24.2+; its
legacy Bubble Tea UI retains v1.3.10, with cellbuf v0.0.14 for ANSI compatibility.
`third_party/bubbletea` contains that release's production source, module files
and MIT license; only `tea_init.go` differs, moving its colour probe to
`internal/tui.Run` before the legacy program acquires input.

Native performance has a separate opt-in workload:

```sh
bash scripts/benchmark-native.sh
# A longer idle sample and more latency samples, saved to an explicit directory:
ST_NATIVE_PERF_IDLE_SECONDS=10 ST_NATIVE_PERF_SAMPLES=80 \
  bash scripts/benchmark-native.sh .dev/native-performance/my-run
# Scale and exercise the same host for five minutes (model-free):
ST_NATIVE_PERF_TREES=20 ST_NATIVE_PERF_IDLE_SECONDS=10 ST_NATIVE_PERF_SOAK_SECONDS=300 \
  bash scripts/benchmark-native.sh .dev/native-performance/scale-soak
# Check every latency and idle budget for the named 20-tree reference workload:
ST_NATIVE_PERF_TREES=20 ST_NATIVE_PERF_IDLE_SECONDS=120 ST_NATIVE_PERF_SAMPLES=80 \
  bash scripts/benchmark-native.sh .dev/native-performance/targets
python3 scripts/check-native-performance.py \
  .dev/native-performance/targets/workload.json \
  .dev/native-performance/targets/composition.txt
```

It builds without the race detector, runs through the isolated test runner, and
creates six real worktrees with three raw `cat` terminals each plus one hidden
output producer. No model calls, user worktrees, installed release or normal
terminal/tmux state are used. The runner records raw latency samples and p50/p95,
idle CPU deltas, sampled client/control/host RSS, parsed background-output bytes,
outer-terminal bytes, SQLite receipt commits, bounded notification/coalescing
counters, scrollback rows and grid cells in `workload.json`; `composition.txt` records separate
in-process dispatch/composition benchmarks. `workload.log` retains verification
of original program identities through switches, merge, detach and reconnect.
The workload fails on functional errors rather than treating a skipped run as a
successful measurement. Reports omit terminal contents, argv and environment.

Keep terminal size, binary, machine and sample count comparable between runs.
`ST_NATIVE_PERF_TREES` accepts 1–20 (default 6), `ST_NATIVE_PERF_SAMPLES` accepts
10–200 (default 40), and idle sampling accepts 2–300 seconds (default 3). These
measure warm local Unix-socket paths at 120×36. Version-2 reports retain parsed
outer-PTY frame timings and add paired PTY-output arrival times. A marker-confirmed
read happens after the client has composed its cells and generated ANSI, so it
provides a conservative composition bound including local delivery and reader
scheduling. It excludes parsing that read and later polling; no estimated
observer time is subtracted. Neither endpoint measures physical terminal pixels
or SSH/network latency. CPU uses BSD `ps` hundredths or Linux process
ticks; very small deltas can be below that resolution. RSS samples exclude
fixture children and are neither a hard memory cap nor a peak measurement.
Worktree switching reports first visits, cached returns, and their combined
series separately. The 16.7 ms gate applies to the output-arrival bound for cached
returns, tab switches and sidebar toggles; observed echo/reconnect keep their
50/250 ms gates. Output and observed samples must pair with output arriving first.
Version-1 reports lack this endpoint and cannot satisfy the version-2 gate;
compare earlier parsed results only with the retained parsed series. Use 80 samples at
20 worktrees to retain at least 40 returns after the first visits. First visits
can resize a never-viewed PTY and remain visible in the report. The gate checks
raw samples, routing/composition microbenchmarks, aggregate idle CPU and idle
writes/receipt commits; it does not certify physical display, network, RSS or
indefinite stability. A report is complete only after fixture cleanup succeeds.
Incremental host RSS per retained terminal includes shared-host allocation;
it does not isolate emulator memory. `ST_NATIVE_PERF_SOAK_SECONDS` accepts 0–1,800
(default 0); a positive soak requires at least three worktrees. With 20 worktrees,
60 original programs and the hidden producer keep the same IDs, generations and
PIDs through echo, resize, loan/return, hide/restore and stale-revision checks.
The soak also runs real `git diff --check` jobs and a loopback HTTP server whose
leader exits while a background child survives, checks that retirement refuses
that live session, then stops/retires it explicitly. Real client detach/reattach,
config reload and control restart reuse the same host. Reports sample CPU/RSS
and check that idle, input, output and navigation do not commit receipt changes.
A finite soak measures growth over that interval; it does not establish indefinite
stability. Superseded screen notifications may coalesce; PTY bytes are still
parsed into the authoritative screen. No typing path invokes Git or SQLite.
Native background Git discovery backs off from one to ten seconds while unchanged;
explicit workspace requests refresh immediately. The UI polls inventory every
five seconds and observes view disconnection immediately.
Direct `native workspace` reconnect uses that cached worktree metadata from
`native.session`, so it can initially show the previously observed path, branch
or availability until discovery and the next inventory poll. `native open` and
explicit workspace inspection still refresh discovery. New execution and restart
always revalidate the owning Git worktree; cached sidebar metadata cannot
authorize a launch. Unchanged discovery skips identity updates and physical
workspace-row rewrites, and each refresh resolves a shared repository once.

Initial Stage 12A sample, December 1, 2026: Go 1.24.6, 40 samples per latency path,
eight reconnects, ten-second idle interval, six trees/19 terminals. The local
reference is an Apple M3 Pro (11 logical CPUs, Darwin 27 arm64); the Linux
reference is `u1` (two vCPUs, Xeon E5-2660 v2, Linux 6.8 amd64). Neither machine
has CPU isolation; this is a reproducible workload, not an OS speed comparison.
The separate in-process benchmarks use two cached buffers and two pane snapshots;
they exclude input decoding/event-queue delay, socket attachment and terminal display.

| Measurement | M3 Pro | Linux VM |
|---|---:|---:|
| In-process tab dispatch p95, 500 iterations | 0.002 ms | 0.032 ms |
| Compose/diff/write-to-discard p95, 500 iterations | 0.60 ms | 8.33 ms |
| Single-character echo to observed frame p95 | 18.9 ms | 49.7 ms |
| Same echo with hidden output producer p95 | 18.7 ms | 59.6 ms |
| Option-tab-slot switch to current frame p95 | 69.8 ms | 106.7 ms |
| Option-next-tree switch to current frame p95 | 88.5 ms | 123.3 ms |
| Reconnect to three existing screens p95 | 52.7 ms | 161.9 ms |
| Idle CPU: client / control / host, one-core percentages | 0.3 / 1.5 / 0.7% | 0.5 / 2.1 / 1.2% |
| Idle outer-terminal writes | 0 bytes | 0 bytes |

On this Mac the Stage 11 baseline's 20 ms per-leader status polling consumed
about 12% of one core with these 19 quiet terminals (three-second sample).
The host now observes shared child-exit notifications with a conservative
ten-second safety fallback, preserving unreaped session leaders while background
jobs remain. Explicit stop wakes that wait immediately; a surviving background
session is checked at 100 ms intervals. Reusing blank chrome cells also reduced measured composition allocation
from 1.42 MB/9,947 allocations to 0.75 MB/4,025 allocations per frame.
Those initial samples include the decoder's 50 ms wait for short Option
sequences. A subsequent input-reader change normalizes complete, unambiguous
ASCII Option packets to equivalent key events without that wait. Standalone
Escape, fragmented packets, ambiguous prefixes, controls, Unicode and literal
paste keep the original decoding path and timeout. No new terminal keyboard
mode is advertised and no terminal configuration is required.

With the same workload, tab-switch p95 became 18.8 ms on the Mac and 60.5 ms on
the Linux VM; worktree-switch p95 became 36.9 ms and 82.2 ms respectively. Quiet /
noisy echo p95 in that follow-up was 19.1 / 18.9 ms on the Mac and 52.0 / 77.6 ms
on the VM; reconnect p95 was 49.0 / 232.1 ms. CPU and scheduling vary on these
shared machines: follow-up client/control/host idle CPU was 0.3/2.4/0.9% and
0.4/2.2/1.2%, with zero idle terminal writes on both. The proposed one-frame
visible-switch, aggregate idle CPU below 1%, and noisy-input latency below 50 ms
on Linux were not yet met in those samples. These samples do not establish physical-display
latency or long-running stability.

Stage 12 scale/soak sample, December 2, 2026, on the same reference machines:
20 worktrees, 60 original terminals plus one hidden producer, 40 samples per
latency path, eight reconnects, ten-second idle interval and a 300-second soak.
Each run kept one host epoch and all original program IDs/generations/PIDs.
The Mac completed 150 cycles and Linux 144; each completed 15 controller
restarts, 15 config reloads, 15 finite Git jobs and 15 background-server lifecycles.

| Scale measurement | M3 Pro | Linux VM |
|---|---:|---:|
| Quiet / noisy single-character echo p95 | 19.6 / 19.7 ms | 56.6 / 91.4 ms |
| Tab / worktree switch to frame p95 | 20.2 / 38.8 ms | 70.9 / 102.8 ms |
| Reconnect to three screens p95 | 68.8 ms | 380.3 ms |
| Idle CPU: client / control / host, one-core percentages | 0.1 / 0.8 / 0.3% | 0.2 / 1.0 / 0.4% |
| Idle writes / idle receipt commits / input-output receipt commits | 0 / 0 / 0 | 0 / 0 / 0 |
| Initial incremental host RSS per retained terminal | 842 KiB | 804 KiB |
| Host RSS: start / final / maximum sampled during soak | 167 / 352 / 369 MiB | 213 / 363 / 363 MiB |
| Current definitions / compact outcomes after soak | 61 / 91 | 61 / 91 |
| Maximum observed notification queue per view / history per terminal | 1 / 256 rows | 1 / 256 rows |

RSS rose during warm-up, then fluctuated around 347–369 MiB in the Mac's last
seven samples and 363 MiB in Linux's last seven. The initial incremental figure
includes shared overhead and is not the steady-state cost of an isolated emulator.
The hidden producer contributed about 22 MB / 28 MB of parsed bytes, respectively.
Host counters observed 0 / 33 coalesced screen notifications; a focused slow-reader
test separately verifies superseded snapshots coalesce while all printed lines
remain in the authoritative screen. Storage migration, 140 restart generations,
quota refusal, large-history cleanup and interrupted retirement cleanup have
separate behavioral tests. Alternate screens retain only their live grid;
resource counters account for both grids, and out-of-range scroll margins are
clamped to the live grid before scroll operations.
These runs establish the measured five-minute interval only. Visible switching,
aggregate idle CPU, Linux echo and Linux reconnect missed proposed budgets at
that point. Hours-long real daily-use evidence remains necessary before a
stable performance claim.

Latency/CPU acceptance follow-up, December 2, 2026: version-2 release-mode
working-tree builds on the same M3 Pro and two-vCPU Linux reference machines,
20 worktrees/61 programs, 200 samples per interactive path, 181 cached worktree
returns, 19 first visits, eight reconnects and a 120-second idle sample. The
strict budget checker passes on both machines. Separate microbenchmarks use
500 iterations. Neither machine has CPU isolation.

| Measurement | Budget | M3 Pro | Linux VM |
|---|---|---:|---:|
| In-process routing p95 | < 5 ms | 0.00275 ms | 0.01659 ms |
| Compose/diff/write-to-discard p95 | < 16.7 ms | 0.328 ms | 2.630 ms |
| Tab switch bound / parsed p95 | < 16.7 ms bound | 1.12 / 1.35 ms | 11.46 / 12.73 ms |
| Cached worktree return bound / parsed p95 | < 16.7 ms bound | 1.05 / 1.33 ms | 13.20 / 13.69 ms |
| Sidebar toggle bound / parsed p95 | < 16.7 ms bound | 1.20 / 1.23 ms | 10.00 / 10.38 ms |
| First worktree visit bound / parsed p95 | recorded | 1.92 / 2.32 ms | 17.27 / 17.75 ms |
| Quiet / noisy echo, parsed p95 | < 50 ms each | 18.75 / 18.86 ms | 34.52 / 37.46 ms |
| Three-screen reconnect, parsed p95 | < 250 ms | 21.41 ms | 105.42 ms |
| Aggregate idle CPU, one-core percent | < 1% | 0.475% | 0.842% |
| Idle terminal bytes / idle receipt commits / input-output-navigation receipt commits | 0 / 0 / 0 | 0 / 0 / 0 | 0 / 0 / 0 |

“Bound” is the marker-confirmed PTY-output arrival upper bound on composition;
“parsed” retains the full VT parsing/polling endpoint. In this run even the
parsed cached switches fit 16.7 ms. Do not compare an older parsed number with
a new output-arrival bound. CPU includes the client, control daemon and host,
excludes fixture processes, and remains subject to clock-tick resolution.
The workload preserves original program identities and checks receipt writes;
its finite measurements do not establish physical-display, SSH or indefinite
stability guarantees. The native path remains opt-in.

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

The worktree is the workspace: its agent, Neovim, shell, and extra test/server
terminals share one tab strip. `st control` shows that workspace's processes,
shared context, and questions in an optional popup; it is not a separate desktop.
The base tab strip, pane borders, sidebar, and paired conversation use the same
palette as the controls. Old extra-terminal sessions stay open and are labelled
as extra terminals; opening the checkout returns to its normal worktree tabs.

The agent tab runs the actual selected harness: Codex, Claude Code, OpenCode, or
your configured command. Chat and answer its approvals there, edit in Option-2,
and run tests in Option-3. Supertree provides the surrounding workspace without
replacing the harness's own interface.

With the Go core installed and `ST_AGENT_TOOLS=1` explicitly enabled, Codex and
Claude Code receive a session-local Supertree MCP connection. Ask the agent to
inspect the shared workspace, read captured context, update a task, ask a shared
question, or start a named test
process. These are the same commands used by the controls, attributed to the
agent. Its normal conversation and approvals stay in the harness. Other MCP
servers and global agent settings are preserved. `ST_AGENT_TOOLS=0` is the
default: normal launches do not use the core. OpenCode and custom harnesses
retain their existing launch path; automatic MCP configuration is currently
implemented for Codex and Claude Code.

The stdio endpoint is also available as `st next mcp --harness <name>` for manual
MCP configuration. It defaults workspace arguments to the launching checkout.
Tools expose core schemas and errors, preserve revision checks, and never claim
to be human actions or publish the human TUI's input state. Disconnecting the
harness tools or restarting the core leaves terminal programs running.

Fresh dev config uses `ST_AGENT_MODE=terminal` and `ST_AGENT_TOOLS=0`.
In normal mode, `st share` and `:SupertreeAsk` save shared requests for the harness
to read through MCP. Ask it to check Supertree questions; saving a request does
not inject a prompt or interrupt a busy turn. The experimental paired console
supports direct delivery. Changing config does not replace running programs;
already open harnesses and editors pick up new launch options when you next
start them yourself. New worktrees get the current integration immediately.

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

For a persistent installation from source:

```sh
git clone https://github.com/dawksh/supertree ~/projects/supertree
ln -sf ~/projects/supertree/bin/st ~/.local/bin/st
echo 'source-file ~/projects/supertree/tmux/supertree.conf' >> ~/.tmux.conf
tmux source-file ~/.tmux.conf      # or prefix + r
```

Needs `tmux`, `git`, `fzf`, the programs used by the configured windows, and
`~/.local/bin` on `PATH`. `st doctor` checks the active layout, generated split
binding, and live tmux binding. If files or bindings are damaged, run `st repair`.
It downloads and verifies the installer for the **installed release**, reinstalls
its command and modules, regenerates bindings from your config, and reloads tmux.
A config with invalid shell syntax is saved as `config.broken.*` before defaults
are restored. Repair reports live keys overridden by other tmux bindings and
duplicate `ST_KEY_*` assignments, naming each affected key and the active tmux
action. Move the Supertree `source-file` line after conflicting bindings or
choose a different `ST_KEY_*` value, then run repair again. Run `st update`
separately to move to a newer release. Source installs should restore their
checkout with Git and reload their tmux config.

### Modules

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

### Experimental workspace core

The worktree workspace remains the main interface. `st control` opens the Go
controls as a popup from its shell; closing them returns to that workspace.
`st next tui` also runs the controls directly for development or standalone use.

The Go core provides workspace inspection, a discoverable command registry, and
an opt-in local daemon with durable identity and change subscriptions. Build it
from this checkout with Go 1.24 or newer:

```sh
go build -o bin/st-next ./cmd/st-next
bin/st next inspect
bin/st next inspect --json
bin/st next commands --json
```

For a source install, the existing `st` symlink finds the built binary beside
`bin/st`. Release installs opt in with `ST_WITH_NEXT=1` and place the verified
prebuilt binary inside `st-lib-<version>`, alongside its matching shell modules.
Normal Supertree commands do not require Go or this binary. `st next --version`
reports the core binary's release version and source commit.

Inspection reads registered repositories from `$ST_STATE/repos` and includes the
current Git checkout without registering it. It lists main, linked, detached, and
missing worktrees, including linked worktrees outside `ST_WORKTREE_ROOT`. The
`managed` field indicates a main checkout or linked tree under that root; it does
not adopt a worktree or authorize changes to it. Bare repositories are reported
with `kind: "bare"`.

JSON results contain `schema_version: 1`, `workspaces`, `sessions`, `tmux_status`,
and `warnings`. Missing repositories and individual scan failures produce warnings
so a partial result remains inspectable. `tmux_status` distinguishes `running`,
`stopped`, `unavailable`, and `error`. Session associations use the session's initial
working directory, choosing the deepest matching worktree. They do not establish
agent identity or infer agent activity.

Without a daemon, inspection remains read-only and IDs are hashes of canonical
checkout paths. They survive branch switches and symlink aliases. With a daemon,
SQLite preserves the initially imported IDs and tracks Git administrative-directory
identity across restarts and moves on the same filesystem, including `git worktree
move`. Copies or recreated Git administrative directories receive separate
identities. Cross-filesystem moves have no automatic identity transfer yet.
Offline inspection after a move uses its new path hash; use the daemon for durable IDs.

The CLI aliases and generic invocation use the same command registry:

```sh
bin/st next invoke command.list '{}'
bin/st next invoke workspace.inspect '{}'
bin/st next inspect --workspace <workspace-id> --json
bin/st next invoke workspace.inspect '{"workspace_id":"<workspace-id>"}'
```

`commands --json` exposes command versions, argument and result schemas, effects,
and recording, repetition, sensitivity, and undo metadata for future macro support.
`invoke` always returns JSON. Failed JSON requests exit nonzero with a structured
error on stderr and no result on stdout.

`st next` forwards the shell's resolved `ST_STATE` and `ST_WORKTREE_ROOT` settings.
Running `bin/st-next` directly reads these environment variables and uses their
normal home-directory defaults; it does not source shell config. Set
`ST_NEXT_TMUX_SOCKET` to inspect an explicit tmux socket, otherwise tmux uses its
normal environment. Direct discovery does not create state directories, execute
project hooks, or modify Git or tmux state. The daemon writes only its own metadata.

#### Persistent local core

```sh
./dev next daemon start
./dev next daemon status --json
./dev next inspect --json
./dev next commands --json
./dev next events --json
# In another terminal: change a branch or create a worktree using normal tools.
./dev next daemon stop          # leaves tmux and terminal programs running
```

`daemon start` detaches and waits until ready; starting it again returns the same
daemon. `daemon serve` runs in the foreground for debugging. The daemon stores
identities in `$ST_STATE/next/state.db` and logs in `$ST_STATE/next/daemon.log`.
It remembers repositories discovered by clients without rewriting `$ST_STATE/repos`.
Unavailable repositories and missing workspaces remain visible. A process-held
state lock prevents competing daemons, and a new daemon can reclaim a crashed
daemon's stale socket. Database schema versions newer than this binary are rejected.

CLI commands automatically use the daemon when its socket exists. Otherwise,
`inspect`, `commands`, and the original read commands use direct discovery.
`st next --offline inspect --json` explicitly bypasses a daemon. An existing but
unreachable socket produces an error; it does not silently switch identity models.
`ST_NEXT_SOCKET` selects an absolute socket path and requires an online daemon.
The dev launcher clears this override to keep the sandbox separate.

The default socket is `/tmp/supertree-next-<uid>/<state-path-hash>.sock`, inside an
owner-only directory. `daemon status --json` reports the exact path and capabilities.
Clients sharing `ST_STATE` share one daemon; conflicting worktree-root or explicit
tmux-socket settings are rejected. CLI requests include their current directory,
so a second client can discover another checkout in the same core.

#### Socket clients and change events

The socket accepts newline-delimited JSON-RPC 2.0 requests, including batches of
ordinary requests. Method names are the same commands exposed by `commands --json`:

```json
{"jsonrpc":"2.0","id":1,"method":"workspace.inspect","params":{},"meta":{"directory":"/absolute/checkout","actor":"agent:review","request_id":"review-42"}}
```

Responses retain the request ID. JSON-RPC errors include the structured command
error in `error.data`. Actor labels provide attribution, not authentication.
The CLI defaults to actor `human`; set `ST_NEXT_ACTOR` and `ST_NEXT_REQUEST_ID`
for scripts and agent clients. Frames are limited to 8 MiB, writes time out after
five seconds, and ordinary idle connections close after one minute.

`event.subscribe` uses a dedicated connection and requires a request ID:

```json
{"jsonrpc":"2.0","id":2,"method":"event.subscribe","params":{}}
```

Its acknowledgement contains `epoch`, `sequence`, `resnapshot_required`, and a
workspace snapshot. Subsequent notifications use method `event` with sequenced
`workspace.changed` events in `params`. Events invalidate workspace state; inspect
again to obtain current content. The daemon polls Git and tmux once a second,
also refreshing before inspection and subscriptions. These are observed changes,
not an audit of every intermediate external action.

`events --json` prints the acknowledgement followed by event params as JSON lines.
Canceling it closes only that subscription. Reconnect explicitly with a saved cursor:

```sh
./dev next events --epoch <previous-epoch> --after <last-sequence> --json
./dev next events --workspace <workspace-id> --json
```

The daemon retains the latest 256 events in memory. With a valid cursor, consume
the replay after your saved sequence before advancing to live events; the
acknowledgement's sequence is the current high-water mark. If `resnapshot_required`
is true, replace your state with the supplied snapshot and use its sequence.
A restart, expired cursor, or replay larger than the 32-event subscriber queue
requires a fresh snapshot. A live subscriber that falls behind receives a
`resnapshot_required` notification and disconnects; reconnect without a cursor.
Event history is not persisted across daemon restarts. CLI event streams report
disconnects and require an explicit reconnect.

Run `./dev test` for Go vet, race checks, and the shell suite. The runner uses a
temporary HOME and remaps tmux's default, named, and explicit sockets into its
own disposable directory. Test cleanup addresses only those private sockets.
For a focused check, use `bash scripts/test-local.sh -- go test -race ./internal/process`;
`bash scripts/test-local.sh --shell` runs only the shell suite. CI and release
checks use the same runner. Test commands should never run against your normal
tmux environment.

### Named terminal processes

Start the local core, then launch named programs in the current checkout:

```sh
./dev next daemon start
./dev next process start --name shell --kind shell -- /bin/bash --noprofile --norc
./dev next process start --name tests --kind tests -- go test ./...
./dev next process list
./dev next process attach <process-id>
./dev next process output <process-id> --lines 200
./dev next process stop <process-id>
./dev next process restart <process-id>
```

`start` uses an executable plus argument array; shell syntax runs only when you
explicitly launch a shell with `-c`. Use `--workspace <id>` to target another
checkout, `--cwd <relative-directory>` for a subdirectory, and repeated
`--env KEY=VALUE` flags for overrides. Environment values are stored in the private
launch definition; inspection exposes their names. Avoid putting secrets in argv.
Names are unique within a workspace; restart an existing definition explicitly.

Each process has a durable ID and a tagged tmux pane. Starts and moves happen in
the background. `attach` changes focus only as an explicit terminal action;
`attach --json` or `invoke process.attach` returns coordinates without focusing.
Exiting the core or UI leaves programs running. Restarting the daemon reconciles
existing tagged panes and never automatically relaunches missing programs.
Exited owned terminals retain their output and exit status until stopped/restarted.
If a launch is interrupted before its outcome is saved, reconciliation keeps the
terminal intact and reports `starting` with an uncertainty message. Inspect it
with `attach` or `output`; explicitly stop it before restarting a live terminal.
Retrying the same start request does not launch another copy. A failed tmux
inspection also prevents restart until the core can confirm the terminal's state.

```sh
./dev next process move --process <id> --target <other-id> --direction vertical
./dev next process move --process <id>   # detach into its own window
./dev next process register --name editor --workspace <id> --pane %3
```

Normal agent/editor/shell tabs appear automatically as `source: "observed"`
when the daemon discovers a Supertree session. Observing them changes no pane
options and enables attachment/output only. Stop and move require explicit
registration; restart requires a known launch definition. IDs track the tmux
server and pane process, so a reused pane number cannot target an older terminal.
The controls label these existing terminals as read-only.
Borrowed terminals retain their source workspace, tab name, and identity while
attachment and output follow their current location. Source placeholders are
navigation aids and do not appear as programs or accept process registration.

Registration explicitly enables management of an existing terminal. Its original
launch definition is unknown, so it cannot be restarted by the core.
Stopping a registered pane still closes that terminal. Process IDs survive moves;
reused pane IDs after a tmux restart cannot inherit another process's identity.
The core listens to tmux control-mode changes and also reconciles once a second.

All actions are discoverable through `commands --json` and available via
`invoke process.start`, `process.list`, `process.register`, `process.stop`,
`process.restart`, `process.move`, `process.attach`, and `process.output`.
Mutation arguments accept revision checks where advertised. Repeating a start
with the same actor/request ID returns the previous launch; changing its arguments
with that request ID is rejected. A different request ID never implicitly restarts
an existing named process.

### Capturing a live window layout

The daemon's `layout.capture` command saves **one tmux window** from the
worktree's existing workspace; it does not create another workspace, change
focus, resize panes, or stop or restart programs. Choose a managed or explicitly
registered process in the window as the anchor:

```sh
./dev next invoke layout.inspect '{"workspace_id":"<workspace-id>"}'
./dev next invoke layout.capture '{"workspace_id":"<workspace-id>","process_id":"<anchor-process-id>","expected_revision":0}'
```

All three capture arguments are required. `expected_revision` is the saved
layout revision from `layout.inspect` (0 when none exists); a stale revision
fails without saving. The result has `workspace_id`, `revision`, and `root`.
A root is either `{"type":"pane","resource_id":"<process-id>"}` or
`{"type":"split","direction":"horizontal|vertical","ratio":0.5,"children":[<node>,<node>]}`.
Horizontal means side-by-side; vertical means top-to-bottom. Ratios describe
the first child's share of pane cells, excluding its divider. Nested and
multi-pane slicing layouts are represented as binary splits.

Every pane in the selected window must already be managed or explicitly
registered to this workspace; observed-only, foreign, duplicate/ambiguous, or
missing panes are rejected rather than omitted. Captured process tags must be
unique across all windows on the tmux server, not only the selected window. Zoomed windows, layouts with
unsupported geometry or ratios outside 0.05–0.95, and layouts changing during
capture are rejected. Capture saves metadata only: it does not restore a layout,
and cannot capture multiple windows in one tree. Registering an existing pane is
an explicit management action with the consequences described above.

If capture reports a foreign or ambiguous pane, or restore reports other panes,
inspect the affected window in tmux before retrying. From that window,
`tmux list-panes -F '#{pane_id} #{pane_current_command} #{@st_next_process}'`
lists pane IDs, current commands, and process tags without changing them; use
the appropriate tmux socket if inspecting from outside that session. For
duplicate tags elsewhere on that server, add `-a` to list panes in all windows. Compare
with `./dev next process list --workspace <id>` and the saved layout. A blank
tag or duplicate tag is not proof of ownership; inspect the actual terminals
and do not register or close a pane merely to dismiss the error. Restore also
requires the window to contain exactly the panes in the saved layout, so
registering an extra pane alone cannot resolve that rejection. Registration's
checks and tagging are not atomic with concurrent tmux changes; inspecting
first does not guarantee that a later registration targets the same terminal.

Saved workspace layouts are desired metadata, and saving never changes tmux.
The explicit `layout.restore` registry/RPC action can apply a saved pane/split tree
in a single existing managed window after checking both the saved revision and a
caller-supplied live tmux layout token. It refuses unrelated panes, unsupported
pane order, zoomed windows, cross-window layouts and layouts that do not fit;
it never starts, stops or adopts terminals. Failures after application may require
inspecting tmux before retrying. See [layout status](WORKSPACE_LAYOUT_STATUS.md)
for arguments, concurrency limits and unsupported cases.

### Go workspace TUI

```sh
./dev next tui                  # starts the local core if needed
./dev next tui --workspace <id>
```

The control client opens in your current terminal. Tab switches between workspaces
and processes; arrows or `j`/`k` select. `s` starts a shell, `n` opens a named-process
form, Enter attaches, `x` stops after confirmation, `r` restarts, and `m` joins a
terminal beside another or detaches it into a separate window. `p` opens the
command palette; its entries and JSON argument models come from the core registry.
Use `?` for help and `q` to close the TUI. Closing it leaves the core and terminals
running. Detach from an attached tmux terminal to return to the control client.

Select a running managed or registered process as the window anchor. Uppercase
`S` inspects the saved revision and asks for confirmation before capturing that
window. Uppercase `R` inspects the current live token for an anchor included in
the saved layout and asks before restoring. Escape cancels before submission;
once restore has been submitted, Escape cannot cancel or hide its result, even
if the selected workspace changes. A restore partial failure remains visible until
Ctrl-E acknowledges it; inspect tmux before retrying. Stale revisions, live
tokens, and other errors are shown; review the state before retrying. Both
operations are limited to one existing window and do not adopt or stop terminals.
The daemon must provide `layout.capture`, `layout.live`, and `layout.restore`.
See [layout status](WORKSPACE_LAYOUT_STATUS.md) for safety limits.

The TUI subscribes to changes, reconnects with a fresh snapshot when required,
and never repeats a mutation on reconnect. Background process actions preserve
focus. If the terminal is too small, enlarge it to at least 60 columns × 16 rows.
After rebuilding core code, restart an already running daemon before opening the
new client so both use the latest registered commands.

Agent clients can inspect `view.list` (also included in workspace snapshots) to
see each TUI's workspace/process selection, panel, pending command/input, and
available command names. `view.select` accepts `view_id`, `workspace_id`, and
`process_id`, plus an optional `expected_revision`. It changes the visible
selection without selecting a tmux pane. Selection changes are rejected while
human input is active. Agents operate the same `process.*` commands directly;
no simulated keystrokes or screen-coordinate parsing is needed. Connected views
expire after 30 seconds without a heartbeat; closing a view stops no processes.

### Pairing through shared goals and context

The Go baseline now includes named processes, the control TUI, and one native
agent integration. Git worktree creation/removal still uses the existing shell
commands. Macros, registers, bookmarks, and the Lua extension runtime come later.

From a local worktree's shell, run `st control`. It opens controls for that checkout;
`q` returns to your editor and terminals. Direct `./dev next tui` remains available.

Press `c` for the pairing panel. `t` creates a shared goal; `a` selects this
worktree's paired agent when one is explicitly configured. With an ordinary
harness, `i` saves a request with the marked context; the actual harness reads it
through its MCP tools. `a` never replaces a running CLI or implicitly launches the
experimental native console. Requests labelled **For agent** do not count as
waiting for human input. Answered requests remain visible with the agent's reply.
`f` captures saved file lines, `d` captures the tracked Git diff, `o` captures the
selected process's output, and `N` adds a note. Use arrows to select a context item
and Space to mark it. `i` opens a message with the marked context IDs, which you
can inspect or edit before sending. Capturing context alone sends nothing.

Questions appear in the same panel. Select one and press Enter to answer;
provider approvals require an explicit `accept` or `decline`. `I` interrupts the
selected native agent after confirmation, checking that its turn has not changed.
Keep editing in your editor or shell
while the agent runs. `r` recaptures a selected context source; `u` marks the shared
goal done after confirmation. Agent turn completion does not mark a goal successful.

The same workflow is available through structured commands:

```sh
./dev next daemon start
./dev pair status             # native agent in the usual Codex tab
./dev pair send --message 'Investigate this failure'
./dev pair interrupt
./dev next task add --title 'Investigate the failing test' --notes 'Keep the interface stable'
./dev next context add --file internal/example.go --start-line 10 --end-line 30
./dev next context add --kind diff
./dev next agent start --name pair --task <task-id>
./dev next agent list
./dev next agent send <agent-id> --message 'Investigate this failure' --context <context-id>
./dev next question list
./dev next question answer <question-id> --revision 1 --answer 'decline'
./dev next agent interrupt <agent-id>
./dev next invoke delivery.list '{}'
./dev next invoke delivery.inspect '{"delivery_id":"<delivery-id>"}'
```

#### Pairing in the usual agent tab

Dev sandboxes default to `ST_AGENT_MODE=terminal`, showing the actual harness UI.
The native pairing console is experimental and opt-in: set `ST_AGENT_MODE=paired`
in `.dev/config` to try it with Codex. Opening a new worktree then starts native
pairing in its normal Codex tab beside the unchanged Neovim and shell tabs.
Type messages there as usual. `/interrupt` stops a turn; `/quit` returns to its
shell. `st pair status`, `st pair send --message '...'`, and `st pair interrupt`
target this worktree's agent without copying IDs or opening another agent.
The control popup answers approvals and questions while the other tabs stay usable.

Already running CLI sessions stay running. To migrate one, exit it normally and,
from the shell in that same agent tab, run:

```sh
st pair run --thread <exact-Codex-thread-id>
```

Omit `--thread` for a new conversation. Once paired, reopening the tree resumes
its checkpointed exact conversation and keeps its stable agent identity. The
core never scrapes a terminal or uses an implicit last conversation for migration.
`ST_AGENT_MODE=terminal` retains ordinary CLI launch; other harnesses keep their
existing behavior. Existing installations default to terminal mode until configured.
The native primary agent appears as `primary: true` and its terminal as
`source: "hosted"`. It is relaunched through the usual worktree/agent-tab flow;
generic restart is reserved for processes with a recorded launch definition.

#### Share from the editor or shell

Neovim tabs load the bridge when the Go core is present and `ST_AGENT_TOOLS=1`
is enabled, or when you explicitly choose paired mode. Your mappings and editor
configuration stay yours. Select saved lines and use `:SupertreeAsk <question>`;
without a question it prompts for one. `:SupertreePreview` captures a selection
into a temporary preview without delivery. `:SupertreeContext` captures only, and
`:SupertreeShareDiff <question>` shares the tracked working-tree diff. Modified
buffers must be saved explicitly before sharing; cancelling a question sends nothing.

From the usual shell tab:

```sh
st share --file internal/example.go --start-line 10 --end-line 30 --message 'Why does this fail?'
st share --diff --message 'Review this change'
st share --output --message 'Explain this test failure'
st share --file internal/example.go --preview
st share --context <reviewed-context-id> --message 'Investigate these lines'
```

Output sharing captures the current terminal's last 200 lines; `--process <id>`
selects another terminal explicitly. Preview creates a context ID and sends no
turn. Reusing that ID selects the reviewed snapshot and rejects it if the saved
source has changed. The latest open shared goal accompanies the request.

In normal harness mode, sharing returns `status: "requested"` and a shared
question with `recipient: "agent"` and `context_ids`. Say **“Check my Supertree
questions”** in Codex or Claude Code. The agent uses `question_list`,
`context_export`, and `question_answer` to read fresh context and save its reply.
The request and answer are also visible in the control popup. Saving a request
does not claim the agent has read it, push terminal input, or interrupt a turn.

Paired mode instead returns the native delivery receipt. `--target harness` or
`--target paired` selects explicitly. No sharing action starts another agent.
`--json` returns the structured result; structured clients invoke the same
`context.share` command with `target: "harness"` or `target: "paired"`, workspace
ID, and source. An omitted target retains the older paired behavior for existing
RPC clients. Actor/request IDs deduplicate requests and deliveries even when
capture and sharing are combined, including retries after a core restart.
The editor bridge ships with the modules for source and release installations.

`task`, `context`, `agent`, and `question` accept `help`; `commands --json` describes
all argument/result schemas. Human and agent clients invoke the same commands.
Named terminals inherit the core's workspace/socket settings, so an agent calling
the CLI reaches the same workspace interface. Task and question updates use
revision checks to preserve concurrent human decisions.

File captures record a hash of the saved source, path, and line range. Diff
captures disable external diff/textconv commands and hash the tracked diff.
Changed sources are marked stale and rejected during export/delivery unless a
caller explicitly allows stale context. `context refresh <id>` retains the
identity and records a new revision. Notes and output are captured snapshots,
not continuously updated inputs. Context text is bounded to 32 KiB per item;
truncation is visible, and deliveries include source revisions and capture times.
Files must be regular text files up to 1 MiB within the selected checkout.

The first native adapter uses the installed `codex app-server --stdio` protocol
and your Codex login/configuration. It starts a worker as a named tmux process,
so daemon or TUI disconnects leave its provider and conversation running. Native
thread and turn IDs are exposed explicitly. Restarting the named worker resumes
its saved exact thread; it never uses a provider's implicit “last conversation”.
Native mode uses workspace-write sandboxing and on-request approvals. Command,
file-change approvals, and provider user-input questions are supported; unknown
provider requests are rejected visibly. Provider approvals require a `human` or
`human:<name>` actor; agent-labeled clients cannot approve them. Actor labels
remain cooperative attribution, not an authentication boundary. A corrupt
checkpoint prevents startup; a checkpoint write failure disables new sends until
storage is restored and the worker is restarted. Generic agent CLIs remain available as
ordinary named terminal processes, with no invented native send/resume capabilities.

Each delivery has a durable receipt containing the exact text/context sent.
`sent` means the provider accepted a turn, not that its task succeeded. If an
acknowledgement is lost, the receipt remains `pending`/`unknown`; inspect it to
reconcile against the worker's receipt. Reusing an actor/request ID returns the
previous delivery rather than sending twice. The TUI never automatically retries
mutations. Recent receipt lists omit large text; inspect an ID for the full payload.
Native conversation previews retain the latest 32 bounded messages; complete
provider history remains with Codex. This is cooperative file access: arbitrary
editors and agents can both write files, and the harness does not lock them out.

For Neovim, explicitly load the optional selection bridge:

```lua
dofile('/path/to/supertree/editor/supertree.lua').setup({
  command = { '/path/to/supertree/dev', 'next' },
})
```

Select saved lines and run `:'<,'>SupertreeContext`. It uses the same CLI capture
command, reports the context ID, and leaves delivery to you. Unsaved buffers must
be saved first; the bridge never silently writes them. Other editors can invoke
the CLI with a file path and line range directly. No symlinks or plugin install
are required to test this bridge locally.

### Releases

Pull requests to `main` run Go and shell tests on Ubuntu and macOS, cross-build
the release matrix, and verify the native binary and asset checksums. A merge
to `main` triggers the release workflow, which checks each released commit with
the shell suite, Go vet, and Go race tests before building its assets. It
publishes `install.sh`, `st.tar.gz`, a legacy upgrade entrypoint named `st`,
`supertree.conf`, four standalone core binaries, and `SHA256SUMS` as a GitHub
Release. The core asset names are `st-next-darwin-amd64`, `st-next-darwin-arm64`,
`st-next-linux-amd64`, and `st-next-linux-arm64`. All binaries are built with
CGO disabled and include the release version and commit. The shell archive
contains no platform binaries and remains compatible with older upgraders.
Historical commits predating core packaging produce shell assets only.
`st update` sees the new release automatically.

Build the same assets locally without tagging or uploading:

```sh
./dev package                         # working tree; version dev; .dev/releases
bash scripts/package-release.sh /tmp/st-release v0.0.0-test
(cd /tmp/st-release && shasum -a 256 -c SHA256SUMS)
```

These commands require Go and overwrite generated assets in the selected output
directory. Release publication builds from the exact archived Git commit.

Each merged pull request gets a patch version by default. Add the
`release:minor` or `release:major` label before merging to request a larger
version bump. If both are present, major takes precedence. Use a single-commit
rebase merge, squash merge, or merge commit, so each pull request produces one
commit on the first-parent history of `main`. Rebasing a multi-commit pull request
can produce a separate release for each commit.

Add `release:skip` before merging to defer that commit's release; its changes
ship with the next non-skipped release. Consecutive skipped merges accumulate,
and a skipped latest commit remains unreleased on retries or manual workflow
runs. Any `release:minor` or `release:major` on a skipped merge carries forward
(with major taking precedence), but `release:skip` applies only to that merge.
Keep these labels on merged pull requests until their changes are released,
since the catch-up job reads them again on each run.

#### Stable and canary

Add `release:canary` before merging to publish that commit as a canary: a
GitHub pre-release with a normal version such as `v0.5.0`. The stable release
(GitHub's "Latest") does not move. While the newest release is a canary, every
later merge is also published as a canary, with or without the label.

To make a canary stable, run the Release workflow by hand with its tag:

```sh
gh workflow run release.yml -f promote=v0.5.0
```

Promotion marks that exact release as "Latest" without rebuilding it. It
refuses a tag that is not a published canary on `main`, or that is not newer
than the current stable release. Once the newest canary is promoted, unlabeled
merges are stable again; promoting an older canary leaves the newer ones as
canaries.

Installs follow stable by default. Pick canary with `ST_CHANNEL=canary` on the
install command, or with `st update --channel canary`. Canary installs the
newest release of either kind. The choice is saved in
`~/.config/supertree/channel` (under `ST_CONFDIR`), and `st version` shows it.
Releases before channels ignore `ST_CHANNEL`, so install the first canary with
the command above once a channel-aware installer is the stable release.

The release job catches up on any merges that happen while a prior release is
running. The first automated release includes changes since the last manual
release.

In GitHub repository settings, require pull requests and the `Shell tests
(ubuntu-latest)`, `Shell tests (macos-latest)`, `Go tests (ubuntu-latest)`, and
`Go tests (macos-latest)` checks for `main`. Disable
direct pushes and rebase merging to preserve one release per merged pull
request. Create the optional `release:minor`, `release:major`,
`release:skip`, and `release:canary` labels in the repository. The release workflow uses the
repository's `GITHUB_TOKEN`; no separate release token is needed.

### Update

```sh
st update
st update --channel canary   # switch to canary releases
st update --channel stable   # switch back to stable
```

`st update` checks GitHub for the latest release on your channel and installs it
immediately when a newer version is available. Switching from canary to an
older stable release installs it anyway and says it is a downgrade. It verifies the release installer, then uses it to
refresh the command, modules, and tmux bindings together while keeping your
chosen harness, window layout, and optional core choice. Core downloads are
verified before replacement and stay paired with their shell release. A running
daemon keeps its loaded code; after upgrading the core, run `st next daemon stop`
then `st next daemon start` to load the new version without closing terminal programs.
Release assets are checked before the current
executable is replaced. The update reports its network steps immediately and
times out if a release request stalls. Run `st --version` to see the installed version.

Older single-file installations migrate on the first command after `st update`.
The compatibility entrypoint installs the module bundle and then runs that command.

Source installs made with the symlink instructions above are not overwritten;
update those with `git pull` instead.

---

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
st rm feat-otp         # done with it: session, worktree and branch go away
```

---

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
| `st split [--horizontal\|--vertical]` | Split side by side or stacked (`M-v` / `M-V`). With other trees open, a picker asks for another copy of this tab, or one tab of another open tree. |
| `st down [branch]` | Close a tree's tmux session. Worktree, branch and agent history stay. No branch = the tree you are in. |
| `st down --all` | Close every tree session. Lists them and asks first. |
| `st down --subtrees` | Close linked worktree sessions and keep main sessions open. Lists them and asks first. |
| `st ls` | Every known tree grouped by repo: agent state, uncommitted (`±`) and unpushed (`↑`) counts, `⌂` for the main checkout. Trees waiting on you come first. Piped output is one tab-separated line per tree: `tree, session, agent, changes, type`. Use a tree name with `st go` to switch to it. |
| `st status [tree]` | Check one agent: `running`, `input`, `done`, or `closed`. Omit the tree name inside its tmux session. |
| `st rm <branch>` | Destructive: kills the session, removes the worktree, deletes the branch if merged. |
| `st remove all [--force]` | List and remove Git checkouts under `ST_WORKTREE_ROOT`, including standalone repositories. Asks before removal. |
| `st update [--channel stable\|canary]` | Check for the latest release on your channel (stable by default) and install it automatically when available. `--channel` switches channels and remembers the choice. |
| `st uninstall` | Remove the installed command, Supertree config, tmux source line, and state. |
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

---

## Keys

`M` is Meta — the Option/Alt key.

| key | does |
|---|---|
| `M-w` | tree picker: trees waiting on you first, then most recently opened, with a `+ new tree…` row |
| `M-e` | toggle between the first two configured windows |
| `M-Tab` | switch to the tree you were in before; press again to come back |
| `M-r` | new tree in any repo you have used `st new` in — pick the repo, then the branch; no `cd` needed |
| `M-1` … `M-9` | select a configured window (tab) by position |
| `M-n` / `M-p` | next / previous tab |
| `M-j` / `M-k` | next / previous open tree, in sidebar order |
| `M-h` / `M-l` | move to the pane on the left / right (the sidebar is leftmost) |
| `M-x` | close the focused pane after a y/n prompt (does nothing on the sidebar); a pane shown from another tree goes back to it instead |
| `M-v` | split side by side. With no other tree open, opens another copy of this tab's program (a fresh agent session in the agent tab). Otherwise a picker offers that copy first, then each open tree; picking a tree asks which of its tabs to show |
| `M-V` (Option-Shift-V) | same as `M-v`, above or below the current pane |
| `M-s` | focus the tree sidebar with the cursor on the tree you are in; Escape goes back to the tab |
| `M-B` (Option-Shift-B) | hide or show the sidebar in every tree window; showing it also focuses it |
| `M-q` | detach from tmux; keep the current tree running |
| `M-Q` (Option-Shift-Q) | leave tmux; keep the current tree session running |
| `M-/` | popup listing every key (`st keys` prints the same list) |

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

New trees (`M-r`, Ctrl-N in the picker, or its `+ new tree…` row) take two steps:
pick the repo (the one you are in comes first; skipped when there is only one), then
pick a local or remote branch or type a new name. Tab picks the branch to start
from, Ctrl-B toggles a bare tree (no deps, env, or agent). Names are checked with
`git check-ref-format`.

In the tree picker, press Enter to open a tree, Ctrl-N for a new tree, Ctrl-D to
delete the selected worktree without leaving the picker, Tab to mark several
trees for one Ctrl-D, Ctrl-R to pick a repo,
Ctrl-/ to show or hide the preview, or Escape to close. The preview shows the
tree's uncommitted files, unpushed commits, and the agent's last lines; it hides
itself in narrow terminals. The picker needs fzf 0.45 or newer. With fzf 0.73 or
newer it refreshes every two seconds while open and fills in the uncommitted
(`±`) and unpushed (`↑`) counts shortly after it opens.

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
config.colors.background = '#0f131b'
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

---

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

### Trees side by side

`M-v` (or `M-V`) with another tree open asks what to put beside the current pane:
another copy of this tab, or one tab of another open tree. The other tree's
program moves over as it is, so its agent keeps the same conversation; that tree
shows a holder pane in its place until it goes back. Move between the halves
with `M-h` / `M-l`. Press `M-x` on either the moved pane or its holder, or Enter
in the holder, to send it home. Closing either tree also sends its pane home
first. The sidebar and tree status keep following the moved agent.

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
  ○ old-branch    agent exited
```

Branches retain their full names. Long names are clipped at the sidebar edge;
the top bar and picker show the full repository and branch.

Double-click a tree to switch to it (a single click moves the highlight). The
agent's tab mirrors its state: `●` running, `◆` waiting for your input.

`M-j` / `M-k` step through open trees without touching the sidebar. Every switch
lands in the tab's program pane, never in the sidebar. In the sidebar, Enter
switches to the highlighted tree (`j`/`k` move, `g`/`G` jump to the ends, `l` opens, `h` or `q` go back), `n` opens the new branch flow,
`d` deletes the highlighted tree (same checks and y/n prompt as `st rm`, in a popup),
`m` marks trees so one `d` deletes them all after a single prompt (trees with unsaved work are skipped),
Escape returns to the tab, and Ctrl-R reloads by hand. `M-s` focuses the sidebar
and moves its cursor back to the tree you are in. `M-B` hides or shows it
everywhere; when it shows the sidebar it also focuses the one in the current
window.

One background refresher per tmux server keeps every sidebar current. It
re-reads agent states every 2 seconds and the tree list when sessions open or
close (or every 30 seconds), then pushes changes to each sidebar over fzf's
`--listen` socket under `~/.local/state/supertree/sidebar/`. The same refresher
drives the tab and status-line states and the "needs you" notices, so it also
runs with sidebars off; it stops once no sidebars and no tree sessions are left. It also closes a window whose only remaining pane is its
sidebar, for example after you `exit` the shell beside it; if that was the
tree's last window, you are moved to another session instead of being
disconnected. A sidebar closed by hand comes back within a few seconds; use
`M-B` to hide sidebars.

```sh
ST_SIDEBAR=0           # never add sidebars
ST_SIDEBAR_WIDTH=24    # columns
```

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

---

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

---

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
instead of `y`. In the `M-w` picker, highlight a tree and press Ctrl-D to run
the same guarded removal; the picker stays open afterwards. If the tree has
unsaved work, the picker lists it and offers Enter to open the tree, Ctrl-F to
force delete, or Escape to go back. The main checkout cannot be deleted.
Mark several trees with Tab and press Ctrl-D to delete them after one prompt;
trees with unsaved work are skipped and stay for a one-at-a-time delete.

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

---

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

---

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
terminal draws it. The pickers and the sidebar use the same colours and ignore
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
