# Native workflow macros

[← SuperTree](../README.md)

These workflows run inside the [native workspace](native.md). Configure them in the same trusted user TOML file as program recipes and bindings.

Native workflow macros are client-owned workspace actions, available in the
palette: Start recording, Stop recording, Replay last, Repeat last, Save last,
Run named workflow, Cancel, and Macro result. Recording includes acknowledged
layout changes, navigation, worktree creation/open and named program recipes.
If a picker keeps the current worktree active when creation finishes, replay
opens the new worktree and returns focus to the recorded worktree before the
next step. Recording never stores terminal keystrokes, pasted prompts, clipboard
contents, writer tokens, argv/environment captures or approval responses.
Starting a new program records its recipe name. Stop recording waits for the
current action's reply.
Unsupported operations stop recording instead of inventing a replay step.
Ctrl-C and Ctrl-G cancel workflow confirmations, including from their details.
Escape first closes details; another Escape or the Cancel row cancels the
confirmation. Ctrl-C in a live program remains child input.

## Recording shortcuts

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

## Named workflows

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

## Replay and cancellation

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
human client. Agent delegation uses the separate [native agent workflows](native-agent-workflows.md).
