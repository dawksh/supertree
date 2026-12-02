# Agent collaboration and pairing

[← SuperTree](../README.md)

The actual coding-agent harness owns its conversation and approvals. Supertree integrations are explicit additions; ordinary launches leave them disabled. Build/setup instructions are in [Workspace core](workspace-core.md) and [Development](development.md).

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

## Pairing through shared goals and context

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

### Pairing in the usual agent tab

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

### Share from the editor or shell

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
