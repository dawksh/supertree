<h1 align="center">supertree</h1>

<p align="center">your agent, editor and shell. one workspace per branch.</p>

supertree (`st`) brings git worktrees and terminal tools together. switch projects
from the keyboard, keep branches separate, and return to running programs—all in
the terminal you already use.

## why supertree?

- **work in parallel.** give each branch its own checkout, agent, editor and shell.
- **keep your place.** detach and return without stopping your programs.
- **use your tools.** choose codex, claude code, opencode or a custom agent.

## install

```sh
curl -fsSL https://github.com/dawksh/supertree/releases/latest/download/install.sh | bash
```

the default workspace uses git, tmux (3.3+) and fzf (0.45+). the installer asks
which agent to use and offers to install missing tools. macos and linux are
supported. run `st doctor` to check your setup.

**current stable:** [v0.4.38](https://github.com/dawksh/supertree/releases/tag/v0.4.38)
uses tmux + fzf. the go native multiplexer is in development and will launch
with a **major version bump**. to try the tmux/fzf version and keep that version
when the go release arrives, pin it:

```sh
curl -fsSL https://github.com/dawksh/supertree/releases/download/v0.4.38/install.sh | ST_VERSION=v0.4.38 bash
```

[install options, updates and repair →](docs/installation.md)

## everyday commands

```sh
cd /path/to/your/repo
st new my-feature       # create a worktree and open its workspace
st                      # reopen your most recent workspace
st go                   # pick a worktree
st ls                   # list your worktrees
st rm my-feature        # remove a finished worktree, after confirmation
st update               # update the installed command
```

each workspace opens your configured agent, editor and shell. their order and
commands are yours to change. run `st help` for commands.

## move around

use option/alt for these shortcuts (`M` in the full reference):

| key | action |
| --- | --- |
| option-w | pick a worktree with arrows and enter |
| option-1…9 | select a tab |
| option-e | switch between the first two tabs |
| option-v | split beside the current program |
| option-q | detach; programs keep running |
| option-/ | show all shortcuts |

on macos, set your terminal's option key to send meta/alt.
[all commands, shortcuts and troubleshooting →](docs/commands.md)

## make it yours

run `st config` or edit `~/.config/supertree/config` to choose your agent, tabs,
key bindings and appearance. repository hooks can prepare dependencies and env
files for new worktrees.

- [customization and repository hooks](docs/customization.md)
- [upcoming go native workspace](docs/native.md) — try the development version without tmux/fzf
- [native agent collaboration](docs/native-agent-workflows.md) — give an agent scoped access to create worktrees and hand off work
- [development and optional integrations](docs/development.md)
