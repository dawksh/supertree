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

starting with v1, fresh installs use the native workspace on macos and linux.
open a git checkout and run `st`. the installer includes the native core and
creates `~/.config/supertree/config.toml` with theme settings. codex, neovim and
your login shell are the default recipes. install your preferred agent and editor
separately.

updates keep the existing install mode. after updating to v1, run
`ST_INSTALL_MODE=native st repair` to make bare `st` open the native workspace.
for the pinned tmux/fzf release, use
[v0.4.38](https://github.com/dawksh/supertree/releases/tag/v0.4.38):

```sh
curl -fsSL https://github.com/dawksh/supertree/releases/download/v0.4.38/install.sh | ST_VERSION=v0.4.38 bash
```

[install options, updates and repair →](docs/installation.md)

## everyday commands

```sh
cd /path/to/your/repo
st                       # continue in your last native worktree
st native open           # open the current checkout
st native new my-feature # create and open a worktree
st native config         # show the effective settings
st update                # update the installed command
```

each workspace opens your configured agent, editor and shell. their order and
commands are yours to change. see the [tmux/fzf commands](docs/commands.md)
for the legacy workflow.

switching from tmux? run `st native`. on first use it brings over matching
recent worktrees and asks your configured agent to continue in the latest one.
[bring over recent worktrees and resume agents →](docs/native.md#switch-from-tmux)

to install the [workspace skill](docs/native-agent-workflows.md#install-the-skill)
for codex and claude code across projects, run `st native agent skill install`.

## move around

use option/alt for these shortcuts (`M` in the full reference):

| key | action |
| --- | --- |
| option-w | pick a worktree with arrows and enter |
| option-r | create a worktree |
| option-1…9 | select a tab |
| option-e | switch between the first two tabs |
| option-v | split the pane and choose an agent or another program |
| option-q | detach; programs keep running |
| option-/ | show all shortcuts |

click inside a split pane or on its heading to focus it. option-h and option-l
also move focus left and right. on macos, set your terminal's option key to
send meta/alt.
[click a web link or a file reference](docs/native.md#links-and-file-references)
like `src/main.go:42` to open it in your browser or configured editor.
[drag and release to copy](docs/native.md#scrollback-and-copy) in a native pane.
paste with your terminal's usual shortcut.
[all commands, shortcuts and troubleshooting →](docs/commands.md)

to run claude alongside codex, press option-v, type `claude` and press enter.
the split picker finds installed agents even with just one worktree open.
the new agent starts fresh and your default stays the same.

## make it yours

edit `~/.config/supertree/config.toml` to choose your native programs, tabs,
key bindings and appearance. `st native config` shows the effective settings.
for tmux/fzf, run `st config` or edit `~/.config/supertree/config`.

- [customization and repository hooks](docs/customization.md)
- [native workspace](docs/native.md) — use worktrees without tmux/fzf
- [native agent collaboration](docs/native-agent-workflows.md) — give an agent scoped access to create worktrees and hand off work
- [development and optional integrations](docs/development.md)
