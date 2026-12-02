<h1 align="center">SuperTree</h1>

<p align="center">Your agent, editor and shell. One workspace per branch.</p>

SuperTree (`st`) brings Git worktrees and terminal tools together. Switch projects
from the keyboard, keep branches separate, and return to running programs—all in
the terminal you already use.

## Why SuperTree?

- **Work in parallel.** Give each branch its own checkout, agent, editor and shell.
- **Keep your place.** Detach and return without stopping your programs.
- **Use your tools.** Choose Codex, Claude Code, OpenCode or a custom agent.

## Install

```sh
curl -fsSL https://github.com/dawksh/supertree/releases/latest/download/install.sh | bash
```

The default workspace uses Git, tmux (3.3+) and fzf (0.45+). The installer asks
which agent to use and offers to install missing tools. macOS and Linux are
supported. Run `st doctor` to check your setup.

**Current stable:** [v0.4.38](https://github.com/dawksh/supertree/releases/tag/v0.4.38)
uses tmux + fzf. The Go native multiplexer is in development and will launch
with a **major version bump**. To try the tmux/fzf version and keep that version
when the Go release arrives, pin it:

```sh
curl -fsSL https://github.com/dawksh/supertree/releases/download/v0.4.38/install.sh | ST_VERSION=v0.4.38 bash
```

[Install options, updates and repair →](docs/installation.md)

## Everyday commands

```sh
cd /path/to/your/repo
st new my-feature       # create a worktree and open its workspace
st                      # reopen your most recent workspace
st go                   # pick a worktree
st ls                   # list your worktrees
st rm my-feature        # remove a finished worktree, after confirmation
st update               # update the installed command
```

Each workspace opens your configured agent, editor and shell. Their order and
commands are yours to change. Run `st help` for commands.

## Move around

Use Option/Alt for these shortcuts (`M` in the full reference):

| Key | Action |
| --- | --- |
| Option-w | Pick a worktree with arrows and Enter |
| Option-1…9 | Select a tab |
| Option-e | Switch between the first two tabs |
| Option-v | Split beside the current program |
| Option-q | Detach; programs keep running |
| Option-/ | Show all shortcuts |

On macOS, set your terminal's Option key to send Meta/Alt.
[All commands, shortcuts and troubleshooting →](docs/commands.md)

## Make it yours

Run `st config` or edit `~/.config/supertree/config` to choose your agent, tabs,
key bindings and appearance. Repository hooks can prepare dependencies and env
files for new worktrees.

- [Customization and repository hooks](docs/customization.md)
- [Upcoming Go native workspace](docs/native.md) — try the development version without tmux/fzf
- [Development and optional integrations](docs/development.md)
