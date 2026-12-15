# Native agent workflows

[← Native workspaces](native.md)

Give a harness access to one checkout and the worktrees it creates. The agent
can prepare a branch, start a configured program in a tab, and leave a handoff
you can read from the terminal. A grant applies only to the native tools
connection. The harness controls any separate shell permissions, subagents,
conversation, and approvals.

## Give a harness access

Run this from the initiating checkout. Choose a new credential path in a
private directory. The command creates it with owner-only permissions and
prints the grant ID for revocation.

```sh
mkdir -p ~/.config/supertree/grants
st native agent grant \
  --grant-file ~/.config/supertree/grants/feature \
  --allow inspect,create,launch,handoff,cancel \
  --recipes agent
st native agent harness --grant-file ~/.config/supertree/grants/feature -- codex
```

The launch adds `supertree_native` to this Codex session. Use `claude` in the
same command for Claude Code. For another MCP client, add a stdio server that
runs `st native mcp --grant-file /absolute/path/to/grant`. Use the same
`--native-state` across commands if you run a separate native namespace.
For testing from source, replace `st native` with `./dev native`.

Grants default to `inspect`. Choose `create` for Git worktrees, `launch`
plus a list of named recipes for independent terminals, `handoff` for writing
handoffs, and `cancel` for gracefully stopping owned independent terminals.
Add `output` only if you want the model to receive recent terminal text.
It can include sensitive output. Coordinate recipe changes via your
[trusted user configuration](native.md#configuration). A native daemon
uses the config it was started with for agent launches. Edits to that same
file apply to the next launch.

Run `st native agent revoke --id <id>` to revoke the grant and dismiss the
credential file when finished. Running programs and saved handoffs remain
available to the human. Ordinary workspace launches leave the tools disabled.

## Share scratchpad context

Include `scratchpad-read` in `--allow` to give the harness read-only access to
saved notes in the initiating checkout and the worktrees created by that grant.
The default grant keeps notes private. The harness can use
`agent_scratchpad_list` to get IDs, titles and revisions, and
`agent_scratchpad_read` to fetch a saved revision by ID. Unsaved drafts stay in
the human's Scratchpads picker.

Ask the harness to read a note by title in the relevant worktree. To give it an
exact reference, select the note in the [Scratchpads picker](native.md#scratchpads)
and press Tab to see its ID. Revoke the grant when you want the harness to stop
reading notes.

## See which worktree needs you

Add `activity` to the grant's `--allow` list. In native mode, recent reports
appear on the worktree's sidebar row. If the label would crowd the branch name,
the sidebar shows a short marker, such as `!` for **Needs input**. Open
**Worktree activity** from the action palette to see input requests first, then
press Enter to switch to a worktree. A stopped turn shows **Turn done**. Reports
expire after 30 minutes or when the control daemon restarts. Saved handoffs are
durable.
Bind `agent.activity` or `handoff.review` in native `[bindings]` for direct
keyboard access.

For automatic reports, run `st native agent hook-config codex` or
`st native agent hook-config claude` to print the provider's hook JSON.
Append the generated handlers to the existing event arrays in your
[Codex hook settings](https://developers.openai.com/codex/hooks) or
[Claude Code hook settings](https://code.claude.com/docs/en/hooks). In Codex,
review the new handlers in `/hooks` before trusting them. Start the harness
with `--status-hooks` after `harness` and before `--`.

```sh
st native agent harness --status-hooks --grant-file ~/.config/supertree/grants/feature -- codex
```

Each hook sends a worktree-scoped status update locally. Provider approvals
still happen in the harness. Without a usable signal, the activity tool returns
`unknown`. If your harness lacks hooks, an `activity` grant also exposes
`agent_activity_report` and `agent_activity_inspect` for explicit status updates.

## Install the skill

Install `supertree-workspace` for your user across projects. The command
prints the installed paths and leaves existing edits intact.

```sh
st native agent skill                 # preview
st native agent skill install         # Codex and Claude Code
st native agent skill install codex   # Codex only
st native agent skill install claude  # Claude Code only
```

The skill goes under `~/.codex/skills` and `~/.claude/skills` respectively.
Set `CODEX_HOME` or `CLAUDE_CONFIG_DIR` to an absolute path to change the
corresponding home. Repeating the install accepts identical files. If an
existing file differs, review it and move it aside before installing again.

Start a new session and try “Use Supertree to give two agents separate
worktrees from main for the parser and its documentation. Report each branch,
changes and test results.” The harness controls delegation and approvals.

Installing the skill grants no permissions. With authorized shell access alone,
an agent can use `st new --bare` to create checkouts without launching a
terminal or running Supertree setup hooks. For managed setup, independent tabs
and saved handoffs, [grant the relevant tools](#give-a-harness-access).

## Open the work

Find the new worktree with Option-w even if the agent has yet to start a tab, or run
`st native open --workspace <id> --tab <tab-id>`. If the agent started the
first tab, the workspace opens with the saved programs. Add others with
Option-v. Use **Read agent handoff** in the action palette (Option-Space) for
the task, changes, checks, blockers, run mode and continuation. The same
handoff is available from a shell.

```sh
printf '{"workspace_id":"%s"}\n' "$workspace_id" |
  st native invoke --method agent.handoff.inspect
```

To continue a saved handoff with a fresh grant, issue that grant from the
delegated checkout with `--allow inspect,handoff`. Use the revision from
`agent.handoff.inspect` and the ID returned when you made the new grant.

```sh
st native agent transfer-handoff --workspace "$workspace_id" \
  --to "$new_grant_id" --expected-revision "$handoff_revision"
```

Use **Review agent work** in the action palette to browse saved handoffs across
worktrees. In a handoff, press Tab to return to the field list, then choose
**Read context scratchpad** when the agent supplied a saved note reference.
The reader shows when the note has changed since the handoff. Choose **Open
worktree** to go to the checkout you're reviewing.

The new grant can update the handoff. Ownership of any terminal in that handoff
stays with its original launch.

The first create call returns a receipt. Check the same request ID until setup
finishes. The resolved commit is recorded after the trusted pre-create hook.
An interrupted request can report a kept checkout with failed or
unknown setup. Review that checkout before continuing. Pre-create and setup
hooks run through the same trust check as the human worktree wizard. Already
issued setup can finish after disconnect. Only an owned program generation
can be cancelled, and a human writer or writable workspace view takes priority.

For a script using the same grant, `st native agent tools --grant-file <path>`
lists the commands and schemas. Send a JSON object on stdin to
`st native agent call --grant-file <path> --method <command>`. Dotted command
names become underscores in MCP. Use the original request ID on replay and the
inspected revision on edits.

If you upgraded an existing native preview, restart the control daemon to use
these commands. Agent cancellation without blocking other writers requires a
terminal host from this release. A host already running older code keeps its
programs and continues to support human controls.
