# Native performance

[← SuperTree](../README.md)

Reproducible workloads, resource bounds and measured results for the opt-in native workspace. Run the commands below from the repository root.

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
Set `ST_NATIVE_PERF_MOTION=subtle` to run the same workload with pane cues enabled.
The report records the motion setting. The default is `off`.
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

## Creating and removing a worktree

The keyboard integration test logs three timings from the client's outer
PTY. It also holds creation and removal open while it checks that the current
shell still receives input. To measure a release build in a disposable sandbox,
run the following from the repository root.

```sh
bash scripts/test-local.sh -- bash -ec '
  export ST_TEST_NATIVE_BINARY="$TMPDIR/st-next"
  go build -o "$ST_TEST_NATIVE_BINARY" ./cmd/st-next
  go test -v -count=5 -run "^TestNativeKeyboardCreateAndGuardedRemoveUseTheShell$" ./cmd/st-next
'
```

Local sample on December 26, 2026, with an M3 Pro, macOS 27 and Go 1.25.0.
The table shows medians from five runs per build, alternating which build ran
first. Both builds used the same timing probes and their own shell modules.

| Action to observed result | 1821cff | 1fa72bb |
|---|---:|---:|
| Confirm creation to first shell output | 435 ms | 374 ms |
| Request removal to confirmation prompt | 228 ms | 207 ms |
| Confirm removal to previous worktree on screen | 12 ms | 11 ms |

The fixture uses a small local Git repository, one shell and a deliberately
unavailable second program. It polls the rendered screen at 10 ms intervals,
so the last row is near the measurement floor. Deletion continues after the
switch. Repository size, hooks, dependency installation and agent startup can
change these times considerably.

The separate 20-worktree workload above passed the performance checks on the
same Mac with 80 samples and 120 seconds idle. At p95, the output bounds were
1.02 ms for cached worktree switches, 1.30 ms for tabs and 1.46 ms for the
sidebar. Combined idle CPU was 0.375% of one core with zero outer-terminal
bytes written.

## Initial measurements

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

## Scale and soak measurements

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

## Latency and CPU acceptance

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

## Frame delivery

Navigation paints the first current screen as soon as it arrives. It keeps the
previous frame for up to 50 ms before showing a connecting placeholder, avoiding
an extra empty-pane repaint while a fast connection finishes. Output still
coalesces at 60 Hz, except that one frame following a typed key is shown
immediately. Pastes, wheel scrolling and focus reports stay coalesced. Distinct
worktree terminals can gain focus while the old terminals' ordered input queues
drain. A shared terminal replacement waits for
the old readers to finish; all retirement workers are joined at shutdown.
Recent-picker order writes run off the input loop with one pending update;
graceful detach flushes the latest order. A hard client kill can lose an unflushed
convenience-order update. The compositor clears or paints each cell once and
preserves wide-cell continuations, program colors and control filtering.
