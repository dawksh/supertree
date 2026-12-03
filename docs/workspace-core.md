# Optional workspace core

[← SuperTree](../README.md)

The Go core and its controls are optional additions to the default shell/tmux workspace. See [Development](development.md) to build and test the checkout.

## Experimental workspace core

The worktree workspace remains the main interface. `st control` opens the Go
controls as a popup from its shell; closing them returns to that workspace.
`st next tui` also runs the controls directly for development or standalone use.

The Go core provides workspace inspection, a discoverable command registry, and
an opt-in local daemon with durable identity and change subscriptions. Build it
from this checkout with Go 1.25 or newer:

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

### Persistent local core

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

### Socket clients and change events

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

## Named terminal processes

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
Exited owned terminals retain the output tmux captured and the exit status until
stopped or restarted.
Linux tmux builds before 3.6 that use libutempter can report an exited pane without
its exit status. Upgrade to tmux 3.6 or later for the upstream child-exit fix.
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

## Capturing a live window layout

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
inspecting tmux before retrying. `layout.live` takes `workspace_id` and an anchor
`process_id`, and returns the saved `revision` and live `expected_layout` token.
Pass `workspace_id`, `expected_revision` and that `expected_layout` to
`layout.restore`. A stale revision or live token refuses the operation. Use
`st next commands --json` to inspect the current command schemas.

## Go workspace TUI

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
The [capture and restore limits](#capturing-a-live-window-layout) also apply here.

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

For shared requests, MCP tools and pairing, see [Agent collaboration](agent-collaboration.md). For the independent native terminal multiplexer, see [Native workspaces](native.md).
