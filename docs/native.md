# Native workspaces

[← SuperTree](../README.md)

Native mode is a terminal multiplexer with its own persistent PTY host. It uses
your existing terminal without tmux or fzf. Start with
[native installation](installation.md#native-installation), or run `./dev native`
from a source checkout.

Run `st` inside a Git checkout on a native install. To select native mode
explicitly, use:

```sh
st native
# Stop control only; programs remain in the independent terminal host:
st native daemon stop
```

For an agent that can create worktrees, launch configured programs, and leave
a handoff, see [native agent workflows](native-agent-workflows.md).

`st native` opens your last available worktree and returns to the tab and pane
you left on detach. With no available history it opens the current checkout.
Use `st native open` to target the current checkout directly, or
`st native open --workspace <id>` for a specific worktree.

The first open starts one tab per configured program in order and saves the
layout. When you reopen or switch to a saved worktree, native mode reattaches
to running programs, restarts stopped shell and editor tabs, and asks the
first configured resumable agent to continue if it stopped. It skips the
agent if another instance of that recipe is running in the same worktree.
Only original tabs are restored automatically. Extra splits, custom jobs and
borrowed panes stay as you left them. Programs that exit while you stay in
the worktree keep their final screen until you restart them or return.

An interrupted first open resumes with the
programs it originally recorded. If some tabs start and others fail (for
example at the host's terminal limit), the started tabs are saved and opened,
and the reason is printed after you detach; start the missing ones with
Option-v. `--read-only` attaches without starting anything.

Native state lives in `$ST_STATE-native` (default
`~/.local/state/supertree-native`), beside rather than inside the legacy state;
override it with `--native-state` or `ST_NATIVE_STATE`. Legacy and unmarked
nonempty roots are rejected. Native mode ignores the legacy socket override and
never starts, closes or attaches tmux sessions or runs fzf; removal only checks,
read-only, whether the worktree still has a tmux session. The explicit commands
`st open`, `st go` and `st new` use the tmux runtime.
Lower-level commands remain available: send JSON arguments on stdin
to `st native invoke --method <command>`; `command.list` supplies the schemas.

## Switch from tmux

Run `st native` without flags. If there is no native history yet, Supertree
matches recent tmux worktrees with registered repositories, skips stale
entries, and opens the latest available worktree. Subsequent launches follow
your native visits. Option-w shows the other recent worktrees.

- Enter on a recent worktree opens its configured tabs and uses the first
  agent with a `resume_argv` on its first native open. Other worktrees start
  fresh. Ctrl-R in Option-w requests resume for an unopened worktree.
- To refresh the order from tmux, detach native views with Option-q and run
  `st native import`. It preserves other native visits within the history
  limit and starts no tabs. To copy window settings, see [configuration](#configuration).
- `--last` requires an available recent worktree. `--resume` requests agent
  continuation on first open even for a checkout outside your recent list.
- To resume alongside running programs, use Option-v, highlight the agent,
  press Ctrl-R and confirm. Option-o → Restart offers manual recovery.

Resume asks the harness for its conversation in that directory. Check which
session it selects before sending work, especially if another agent is still
active. Live processes, unsaved editor buffers and shell history stay in tmux.

## Create and remove worktrees

`st native new <branch> [--from <base>] [--repo <path>]` creates a worktree
through the same steps as `st new` (trust check, pre-create hook, dependency
setup and post-create hook) without tmux, then opens it natively. It never
prompts: an untrusted or changed `.supertree` creates nothing until `st trust`.
If a setup step fails, the worktree is kept and its path is reported; run
`st native open` there to open it.

Inside the workspace, Option-r (or `+` in the sidebar, or "New worktree..." in
the buffer picker) walks through repository → branch name → base → starting
tabs → review. Use the arrows and Enter to choose, and type to filter or enter
a branch. Escape goes back. Ctrl-G closes the wizard and keeps the draft.
Choose Cancel at review to discard it. At the base step, Enter uses what you
typed unless you arrow to a listed branch.
Choose an unused branch name for a new worktree. Nothing touches Git until
Create, which runs the same `_create` as `st native new` and opens the new
buffer. The bottom bar shows progress and elapsed seconds during creation
and removal. By default, the new worktree takes focus as soon as it opens.
If you keep typing, paste, click, scroll or navigate during setup, you stay
where you are. Look for **Ready** and use Option-w to switch when you want.
One creation runs at a time per client. Macro recording and playback keep
their steps in order and wait for creation to finish.

If setup fails, choose to open the kept worktree anyway or leave it closed.
If opening fails after creation, retry opening without creating again.
If you kept working, Option-r brings up these choices without interrupting
your current task. Setup failures include a log file with the full output.
Detaching during creation or confirmed removal asks for a second press.
A shell command already in progress can finish after you detach. You may
need to open a new checkout with `st native open` or forget a removed
checkout’s saved layout when you return.

"Remove this worktree" in the action palette (Option-Space) is guarded across both
runtimes. It refuses the main checkout and any buffer with a borrowed or lent
terminal, then runs `st rm --check` (uncommitted, unpushed and mid-rebase
guards). A locked worktree or a failed Git status or history check stops
removal before programs are asked to exit. The confirmation lists the
programs it will stop. Unsaved work requires typing the branch name.

After confirmation, removal runs in the background. The workspace switches
to the most recently used available saved buffer, if any. You can keep
typing or switch worktrees while the bottom status bar shows progress and
the result. The worktree being removed stays out of the picker until the
task finishes. Only one removal runs at a time in each client.

Removal repeats the guards and re-reads the running programs before
stopping anything. If the worktree still has an open tmux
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

Bare `st` uses the installed runtime. Set `ST_RUNTIME=native` or
`ST_RUNTIME=legacy` to override it in the shell config
(`~/.config/supertree/config`). From a source checkout, `./dev native` runs this checkout
natively in its own namespace (`.dev/native`, `.dev/native.toml`), separate
from your installed release. To use your regular worktrees and native state
with the source build, run `./dev build` followed by `./bin/st native`.
The first sandbox run writes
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
| Option-w | Worktree picker. Enter switches to the highlighted worktree. Up then Enter creates one |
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
| Option-o | Pane actions, including merge, return, hide, restore, restart, move, and confirmed close |
| Option-x | Confirm stopping the focused program and removing its pane |
| Option-v | Start or borrow a program beside the current pane. Ctrl-R offers resume for configured agents with a resume command |
| Option-m | Merge a program from another tab or worktree beside the focused pane |
| Option-Shift-v | Pick a program from another worktree directly |
| Option-u / Enter on a source holder | Return a merged or borrowed terminal |
| Option-/ / Option-Space | Current key bindings and actions / searchable action palette |
| Option-q | Detach |

In a split, left-click a pane or its heading to focus it. Your next keystroke
goes to that pane. [Opening a link](#links-and-file-references),
dragging to copy and scrolling with the wheel keep
keyboard focus where it was.

Option-v lists configured programs, then any additional Codex, Claude and
OpenCode executables on your PATH. For example, type `claude` and press Enter
to start Claude alongside Codex. These extra choices start fresh in the
current worktree root and leave startup tabs unchanged. Configure a recipe
to supply custom arguments, enable resume or record the launch in a workflow.

The merge picker lists tabs in the current worktree first, followed by programs
from other open worktrees. Search by program, worktree, or branch. Use Option-u
to return a program to its source tab.

Scroll with the wheel or trackpad to see earlier output inside the pane under
the pointer. Other panes stay live and keyboard focus stays put. Scroll to the
bottom, type or paste into that pane, or press Escape to return to live output.
Programs that request mouse input handle scrolling themselves. Option-c opens
the full-screen copy and search view. Older terminal hosts may require Option-c
for history until the host is upgraded.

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

## Configuration

The client reads your trusted program recipes at startup from
`$XDG_CONFIG_HOME/supertree/config.toml` (default `~/.config/supertree/config.toml`).
The v1 installer creates a starter file with theme settings.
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
new worktree outside your recents starts with `fresh_argv`. When a program has
exited or was lost (for example after a reboot), Option-o → Restart offers the
recipe's `resume_argv` (continue its conversation), the current `fresh_argv`,
or the previous command unchanged. The restart keeps the terminal's identity,
worktree and directory as the next generation. The recipe is remembered for
each configured program started by an open or by Option-v, even after its pane moves. A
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
name = "ansi"      # Follow your terminal palette; dark, light, green-soul or plain override it.
motion = "off"     # Set to "subtle" for short pane move, split, merge and return cues.
[sidebar]
visible = true
width = 27         # 16-60 columns
[footer]
activity = false   # Show agent activity counts in the idle footer.
```

`st native config` (or `show`) prints the effective config with its source file
and the keys that came from built-in defaults. `st native config path` prints
the file in use. `st native config init` creates the starter config if the file
is missing. `st native config import` converts the resolved legacy shell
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

## Navigation and appearance

The sidebar groups worktrees by repository in a stable order. Each worktree takes
two lines: its name, then its agent activity (`! Needs input`, `~ Running`,
`+ Turn done` or `? Unknown`, coloured by state) below the name, or a blank line
when there is none. When the whole list fits, the bottom of the sidebar shows its
focus and hide keys. Its arrows change the highlighted row. Enter switches, and Escape returns to the same program.
Option-w puts **New worktree…** at the top and selects the most recent other
worktree. Press Enter to switch, or Up then Enter to create a worktree.
Long branch names keep both ends visible when space allows. The picker
reserves a line for hints so moving between choices keeps the list steady.
The picker searches cached labels, branches and paths. Type or paste to
filter. Ctrl-u clears the filter. Escape or Ctrl-g cancels. Available managed
worktrees appear in both places before any terminals have started. Selecting
one in a writable view starts the configured tabs on its first open. Switching
between existing buffers works while the control daemon is offline and
remembers tab and pane focus for this client.
Chrome uses the shared Supertree theme and textual focus/status cues;
`ST_THEME=ansi`, `NO_COLOR` and `ST_ASCII` remain supported. Navigation switches
immediately. Optional pane motion briefly highlights a pane outline, shared
divider or heading after its screen is ready. Typing, another action or resizing
clears the cue.
Plain and `NO_COLOR` modes use immediate feedback.

### Terminal capacity

By default the host retains at most
24 terminal IDs, including stopped programs, and 4,096 historical launch receipts.
To change the terminal limit, add this section to your native TOML configuration.

```toml
[host]
max_terminals = 48
```

Choose an integer from 1 through 128. The next native open, new worktree
open or launch-capable agent grant that starts the host reserves 64 MiB per
terminal. This overrides the saved terminal and memory limits for that run.
The saved receipt and disk quotas still apply. Removing the key restores the
saved namespace settings on the next start, or the defaults on a fresh host.
Low-level `terminal host start` uses the saved settings directly.

Reload reports a pending change. Reopening, reloading and restarting the
control daemon leave a running terminal host and its programs alone. To apply
a change, finish your programs, explicitly stop the [terminal host](native-runtime.md#capacity-and-dependencies)
and reopen natively:

```sh
st next terminal host stop --state ~/.local/state/supertree-native/native-host
st native
```

With `--native-state`, use that root followed by `/native-host`. The stop is
refused while any program is still running. Adding `--force` ends those
programs, and unsaved work in them is lost. `st native daemon stop` stops only
the control daemon and leaves the terminal host and its limit unchanged.

A limit below the retained inventory blocks startup.
Restore a sufficient limit, then release unused stopped terminals before
lowering it. Remove the key before using a client that predates this option.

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

The worktree breadcrumb and right-aligned tabs share a row when they fit. Roomy
terminals add a line above and below the bar. Long labels and large tab sets give
the tabs a row of their own. The first nine tabs show their shortcut slots before
their labels (`1 Codex`). On narrow screens, arrows mark hidden tabs and
the active tab stays visible. A tab with a program open
elsewhere shows an arrow. The idle footer shows the configured shortcuts for
switching worktrees and opening help. Writable views also show New, Split and
Merge when space permits. Narrow layouts drop whole shortcuts to keep help
visible. With `[footer]` → `activity = true`, the idle footer also counts
worktrees whose agent needs input, is running or finished its turn. Status
messages replace the counts.
Terminal counts, branding and decorative text stay out of the working view.
Zoom, narrow layouts, read-only mode and errors remain visible.
Tabs show a single label (Codex, Nvim, Shell, or a custom tab name), and the
sidebar shows each worktree on two lines, its name above its activity. Roomy panes use outlines in every theme.
The focused pane has a violet edge in the dark and light themes and a green
edge in green-soul. Compact
layouts use a shared divider and a focus marker. Borrowed and merged panes show
their source beside the configured return key when focused. Process state
appears when it needs attention. Compact panes use their full width for
terminal content. When only one pane fits, the footer shows how to focus its
neighbor in the saved split.
Programs that exit on their own keep their final output. Option-x confirms a
stop and removes the pane after its jobs exit; if graceful stop fails, the pane
stays and force close is a separate confirmation in Option-o. A merged or
borrowed pane returns stopped to its source, preserving terminal ownership.
Closing the last pane selects another populated tab; the empty tab remains
available for Option-v. Closed terminals remain available through Restore hidden
terminal and Restart, and retain their host slot and launch history.
On short terminals the header collapses. The sidebar stays out of the content
when there is insufficient room for it beside two panes. Focus it with Option-s
to open it over the workspace. Empty tabs offer the keys to start or restore a
program.

Pickers open near the top of the workspace with a fixed query position. Split,
merge and borrow pickers show the selected program’s source when space permits.
Routine availability labels and choice counts are omitted; multiple repositories
remain distinguishable and unavailable choices keep their reason. Tab opens the
complete selected label/path/action details;
arrows or Page Up/Down scroll, and Tab/Escape returns to the same query and
selection. Enter never executes an action while inspecting details. Ctrl-G
cancels the picker. When a confirmation opens on Cancel, move the selection
with the arrow keys and press Enter to proceed. Typing or pasting into these
confirmations cannot filter out Cancel. Long queries keep the insertion end
visible. The action palette shows human-readable names and effective bindings.
Stable action IDs remain searchable and appear in details.

Native mode follows your terminal's palette by default: foreground, background,
and ANSI focus/status colours come from your terminal profile. An explicit
`theme.name` takes precedence over `ST_THEME`; with neither set, it uses `ansi`.
Set `[theme]` → `name = "dark"` or `name = "light"` in the native config to
choose a fixed workspace palette. These themes use neutral surfaces and a muted
violet focus accent. `name = "green-soul"` is a fixed dark palette with
near-black surfaces and a green accent. ANSI/plain modes inherit the terminal background and use
inverse selection. Plain mode and `NO_COLOR` preserve the text focus markers.
The active tab's label and shortcut share a highlight in every theme; the dark,
light and green-soul themes draw it as a solid accent block.
The workspace theme applies to Supertree's chrome. Each program controls its
own colours, and the terminal controls the font and line spacing. Agent panes use
a steady caret for the default cursor. Supertree presents pane output together
with the current cursor position.

Native and noninteractive commands do not query the outer terminal's colours
at startup. The legacy control UI performs its existing probe only when opened.

## Scratchpads

Open the action palette with Option-Space, search for **Scratchpads** and press
Enter. Option-/ also opens the searchable shortcut list. Choose a note or
**New scratchpad…** with the arrow keys and Enter. Bind `scratchpad.pick` in
`[bindings]` to open the picker directly.

Each worktree can hold several plain-text notes. Supertree opens the selected
note in the configured editor while the workspace's programs keep running.
Write the file and exit the editor normally to save the note and return to the
same pane. Saved notes and working drafts live in private local state outside
Git. If a save conflicts with another edit or the editor is interrupted after
writing the file, use **Recover** in the picker to save the draft as a new note.

## Links and file references

Left-click a web address or a linked label in Claude, Codex, a shell or
another native pane. This works in live output, scrolled panes and Option-c.
Dragging across a link still copies its text. HTTP and HTTPS links open in
the default browser. Supertree also recognizes `www.example.org` and local
servers such as `localhost:3000`. Over SSH, use your local terminal's
hyperlink shortcut, such as Cmd-click, to open web links.

In a writable view, click a file reference such as `src/main.go:42`,
`src/main.go:42:7` or `README.md#L12`. Supertree uses the first editor in
tab order, falling back to the first configured editor by name. Quit the
editor to return to the same session. Relative paths are resolved
from the program's launch directory and then its owning worktree, even for
a borrowed pane. This directory stays the same after a shell `cd`. Absolute
paths, `~/`, quoted paths with spaces and local `file://` URLs also work.
Neovim and Vim support line and column jumps. Custom editor commands
receive `+LINE` before the path when a line is present.

An updated client can find visible URLs and file paths on older hosts.
Labels whose targets are hidden in terminal hyperlinks need an updated
terminal host. If Claude's session name reappears in the prompt, a host
started before v1.0.10 may still be running. Finish your programs, then
[stop the terminal host and reopen](#terminal-capacity) to load the new
code. Detaching or restarting the control daemon leaves that host running.

## Scrollback and copy

Drag with the left mouse button in an agent, shell or editor. Hold at the
top edge of the pane to scroll up through retained history. Move back inside
to pause, or hold at the bottom to scroll back toward where you started.
Release to copy the selected text and restore the original view. Paste with
your terminal's usual shortcut (Cmd-V on macOS).

The selection stays inside the pane where you started, even if the program
prints more output. Other panes keep updating and keyboard focus stays put.
This also works in scrolled panes and the Option-c view.

For [Kitty's own selection](https://sw.kovidgoyal.net/kitty/conf/#mouse-actions),
hold Shift while dragging, then press Cmd-C on macOS or Ctrl-Shift-C on Linux.
This also works when the terminal blocks clipboard requests.

Option-c opens a frozen view of the focused terminal's retained output.
Wheel scrolling and Option-c preserve program colours, including prompt
backgrounds. Copied text stays plain. Older running hosts provide plain
history until they next start with the updated binary.

Programs keep running and draining output. Arrows (or h/j/k/l) move by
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

Drag and keyboard copy send an OSC 52 clipboard-write request, limited to 64 KiB, to
the outer terminal. It works over SSH when that terminal permits clipboard writes;
it never reads the clipboard. Terminal policy can ignore the request, so the
status reports that it was sent, rather than claiming the clipboard changed.
Child OSC 52 remains blocked. The action is `pane.copy` in effective help and
reloadable bindings; older loaded hosts report an unavailable capability without
being restarted or losing their existing input/attachment features.

Continue with [Workflow macros](native-workflows.md), [Host recovery and protocol limits](native-runtime.md), or [Performance measurements](native-performance.md).
