# Native runtime and recovery

[← SuperTree](../README.md)

Reference for terminal hosts, private state, recovery and compatibility. For everyday controls, see [Native workspaces](native.md). Run command examples from the repository root when they use `./dev` or `bin/st-next`.

## Host and workspace model

The native metadata foundation is internal: `core.OpenNative` and `rpc.ServeNative`
select Git-only discovery and versioned `buffer.inspect`/`buffer.save` commands.
`buffer.edit` applies revision-checked placement, hide, move, split-ratio and
split-order changes to one saved tab. Hidden terminals retain their identity;
placing an existing terminal twice or hiding an active loan is rejected. These
commands change saved arrangements only; the [native workspace client](native.md)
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

## Terminal protocol

Screen updates use bounded, complete snapshots with geometry revisions; slow
viewers coalesce updates while the host continues reading every PTY. Input has
per-attachment leases, sequence numbers and acknowledgements. Unacknowledged
input is never automatically replayed. Paste is limited to 64 KiB; an oversized
bracketed paste is drained and rejected before sending it to the program.
Outer incomplete controls are bounded to 4 KiB and oversized controls are drained
to their terminator before detaching. Child control-string storage is capped at
4 MiB; unknown mode numbers are ignored without retaining state. Mouse
forwarding and advanced graphics are not implemented. Use the workspace
client for multi-pane composition. Child clipboard and title escapes are
discarded. The host parses OSC 8 links and drops child parameters. Only
validated web targets can become new hyperlinks in the outer terminal.
Local file links are handled by [Supertree's editor](native.md#links-and-file-references).

Clients negotiate `hyperlinks-v1` for optional screen and history spans.
Writable attachments also receive the program's launch directory to resolve
relative paths. The host keeps up to 512 distinct link targets per terminal,
each at most 4 KiB, with a 64 KiB metadata budget per snapshot. When these
limits are reached the label remains readable and copyable. Older clients
receive the original frames without the extra fields.

The native child profile is independent of the outer terminal:

| Surface | Contract |
|---|---|
| Environment | `TERM=xterm-256color`, `COLORTERM=truecolor`, `TERM_PROGRAM=supertree-native`; outer tmux/WezTerm/Kitty/iTerm session markers are removed. |
| Terminfo | Standard OS `xterm-256color`; no Supertree entry or `tic` installation is required. Applications that consult terminfo still need the OS's standard entry. A missing/unknown outer entry uses the built-in key decoder; it never changes the child profile. |
| Screen | UTF-8 graphemes (including wide, combining and ZWJ), 256-byte grapheme bound, wrapping, scrolling regions, main/alternate screens, resize without logical-line reflow, SGR ANSI/256/RGB colour, cursor visibility/shape and bounded synchronized updates. |
| Input | Legacy xterm press events, application cursor/keypad modes, Shift-Tab, xterm modifier parameters for navigation/F1–F12, Ctrl-c/Ctrl-z job control and mode-aware bracketed paste. Ctrl-j is the portable Codex newline binding; Shift-Enter is not guaranteed by legacy terminals. |
| Focus | Child-requested mode 1004 follows the focused writable pane, outer focus, and overlays; detaching/disconnecting blurs the previous writer. Older loaded hosts simply omit focus events. |
| Queries | Cursor position, device/status/mode reports are answered by the host, including while detached. Unknown modes report unrecognized and are not retained. |
| Unsupported | Kitty/CSI-u/modifyOtherKeys negotiation and release events, mouse forwarding, graphics, raw child OSC passthrough. An outer decoder recognizing an enhanced key does not advertise that protocol to the child. |

## Terminal acceptance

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

## Low-level terminal commands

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

## Recovery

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

New hosts also advertise `compact-hello-v1`, `attach-size-v1`, `screen-runs-v1`,
`stream-hello-v1` and `styled-cells-v1`.
Clients learn those features through the original full-inventory hello. Compact
handshakes then avoid transferring every terminal's status for each attachment;
ordinary hello and inventory still return the complete inventory. A writer can
request its first snapshot at the pane's size, after host admission and ownership
checks. Sparse screen chunks encode repeated cells as bounded runs, preserving
the complete current screen, colors and Unicode; dense chunks retain individual
cells. Older clients receive the original fields, and older loaded hosts use
the original attach/resize sequence. No feature requires restarting live programs.
With `styled-cells-v1`, clients can request ANSI palette references in the
live grid and colour spans alongside plain history. Up to 8,192 spans are
saved per snapshot, newest rows first. Rows that exceed the style budget
retain their text. A scrollback counter keeps drag selection aligned with
the original screen while the host continues receiving output.
An already-observed host epoch can negotiate a view or attachment in its first
request when `stream-hello-v1` is advertised; namespace, epoch and writer/binding
checks still run before granting it. Launch, stop, input and placement retain
their original handshake. A refused stream renegotiates before input; a lost
welcome never causes input replay. Explicit takeover also retains full negotiation.

## Capacity and dependencies

Default host capacity is 24 retained terminal identities, 4,096 launch/restart
receipts, 1,536 MiB of emulator reservations and a 128 MiB receipt database.
Capacity is frozen at host startup. Configuration accepts 1–128 identities,
64–8,192 MiB of reservations, 128–4,096 receipts and an 8–512 MiB database quota;
existing inventory/history must fit. Quota exhaustion refuses new starts before
spawning and never evicts replay guards or kills running programs. Reads, input,
attachment and stopping remain available. Growing the quota requires an explicit
host stop/start; config reload does not resize a loaded host.

The optional [native TOML setting](native.md#terminal-capacity) takes priority
over the saved terminal and memory limits when the native client starts the
host. Omit it to use the saved values in the example below. The host allows
two concurrent streams per configured terminal across the namespace, with a
minimum pool of 32 streams, plus eight connections for control requests.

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
reservation rather than a process-RSS or child-memory cap. New hosts support
2–480 columns × 2–100 rows per pane, with up to 256 history lines and 256 UTF-8
bytes per grapheme. Panes wider than 240 columns trade history depth for width
to keep the history cell budget bounded. Both clients cap the outer renderer
at 961×202 cells.
Clients keep the 240-column limit with an older loaded host. The workspace
shows the limit when it affects the focused pane. The host gains wide pane
support when it is next started with the updated binary.
Inspection returns at most 16 screen rows per request. The maintained emulator
under `third_party/x-vt` is exactly the pinned upstream source plus the verified
Unicode, legacy modifier-key, bounded mode-table, alternate-history,
scrollback counter and scroll-margin changes. Its MIT notice is retained.
`experiments/terminal-stack/trial verify-source` checks that provenance.
The core requires Go 1.25 or newer. Its legacy Bubble Tea UI retains v1.3.10,
with cellbuf v0.0.14 for ANSI compatibility.
`third_party/bubbletea` contains that release's production source, module files
and MIT license; only `tea_init.go` differs, moving its colour probe to
`internal/tui.Run` before the legacy program acquires input.
