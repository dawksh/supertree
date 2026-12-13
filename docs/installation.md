# Installation and updates

[← SuperTree](../README.md)

Starting with v1, the installer selects the native workspace on fresh installs.
Updating an existing installation keeps its runtime. The pinned
[v0.4.38](https://github.com/dawksh/supertree/releases/tag/v0.4.38) release
provides the shell/tmux/fzf workspace.

## Install

```sh
curl -fsSL https://github.com/dawksh/supertree/releases/latest/download/install.sh | bash
```

With a native install, run `st` from a Git checkout. The installer downloads
the matching core and creates `~/.config/supertree/config.toml` for recipes,
key bindings and theme settings. If set, `XDG_CONFIG_HOME` is used in place of
`~/.config`. An existing native config is kept. See [native installation](#native-installation)
for dependencies and shortcuts.

### Legacy installation

For the tmux/fzf workspace, set `ST_INSTALL_MODE=legacy` when running the
installer, or use the pinned command below.

The installer first asks which coding-agent harness to use: Claude Code, Codex,
or OpenRouter via OpenCode. It writes the choice and default window layout to
`~/.config/supertree/config`, checks the dependencies required by that layout,
and offers to install anything missing. Nothing is installed without a yes; if
there is no terminal to answer on, it skips and carries on.
In an interactive terminal, each stage fills the screen and downloads show a
branching ASCII animation. Redirected output remains a plain log.

Then it installs `st` and its versioned `st-lib-*` module directory to
`~/.local/bin`, the tmux fragment to
`~/.config/supertree/`, and adds one `source-file` line to `~/.tmux.conf`
(backing it up first).

To pin the tmux/fzf experience:

```sh
curl -fsSL https://github.com/dawksh/supertree/releases/download/v0.4.38/install.sh | ST_VERSION=v0.4.38 bash
```

This installs that version; `st update` still follows your selected release channel
when explicitly run. See the [Go native launch policy](releases.md#go-native-launch-policy).

Overrides:

```sh
ST_VERSION=v0.1.0 …     pin a release instead of latest
ST_CHANNEL=canary …     follow canary releases instead of stable (remembered)
ST_PREFIX=~/bin …       install st somewhere else
ST_CONFDIR=~/.tmux …    put the tmux fragment somewhere else
ST_NO_TMUX_CONF=1 …     do not touch ~/.tmux.conf
ST_YES=1 …              answer yes to every prompt (CI, dotfile bootstraps)
ST_HARNESS=codex …       choose claude, codex, or openrouter non-interactively
ST_WINDOWS='agent shell' … choose and order tmux windows
ST_WITH_NEXT=1 …        include the Go core in a legacy install
ST_INSTALL_MODE=legacy … select the tmux/fzf runtime explicitly
ST_INSTALL_MODE=native … select the native runtime explicitly
```

For a release that includes Go core assets, the opt-in download is:

```sh
curl -fsSL https://github.com/dawksh/supertree/releases/latest/download/install.sh |
  ST_INSTALL_MODE=legacy ST_WITH_NEXT=1 bash
```

Prebuilt core binaries support macOS and Linux on Intel/AMD 64-bit and ARM64.
Updates and repairs preserve your choice. `ST_WITH_NEXT=1 st repair` adds or restores
the core for the installed release; `ST_WITH_NEXT=0 st repair` removes it after
checking native hosts, while keeping its workspace database and a matching client.
Shell-only installation works on other
platforms and with releases that predate the Go assets.

## Native installation

If you updated a tmux/fzf install to v1 and want bare `st` to open the native
workspace, run `ST_INSTALL_MODE=native st repair`. This selects native mode for
your installed version and leaves running tmux programs in their sessions.
If your installation already includes the core, `st native` opens a native
workspace directly.

To try native mode from a checkout with Go installed:

```sh
./dev native
```

Native releases provide four prebuilt binaries. To install a specific candidate,
choose a tag from the
[releases page](https://github.com/dawksh/supertree/releases) and use its installer:

```sh
tag=v1.0.0  # Example. Set this to the candidate you want to install.
curl -fsSL "https://github.com/dawksh/supertree/releases/download/$tag/install.sh" |
  ST_VERSION="$tag" ST_CHANNEL=canary ST_INSTALL_MODE=native bash
cd /path/to/your/repository
st
```

Installation needs Bash, curl, tar, SHA-256 (`shasum` or `sha256sum`) and Git.
The downloaded core needs no Go compiler, C runtime toolchain, tmux, fzf, browser,
new terminal app or system service. Install your preferred editor and coding agent
separately; unavailable recipes are reported without preventing other tabs from
opening. Native mode uses its own TOML configuration and built-in Codex, Neovim
and login-shell recipes. `st native config path` shows the config file.
`st native config import` prints your existing legacy choices as native TOML
so you can add them to the generated config.

The install mode is remembered for update and repair. Bare `st` opens the
installed runtime unless you set `ST_RUNTIME=native` or `ST_RUNTIME=legacy`.
`st open` remains the explicit legacy entrypoint; it requires tmux/fzf and leaves
native programs running in their separate host.
If the install directory is missing from your shell's PATH, follow the printed
`export PATH=...` instruction; no shell profile is edited automatically.

For a first keyboard walkthrough, open `st` inside a Git checkout on a native install.
Option-1/2/3 select recipe tabs, Option-w opens the worktree picker, Option-r creates
a worktree, Option-v adds a split, Option-m merges a tab, and Option-Shift-v
borrows a terminal from another buffer. Option-u returns it. Option-x confirms
stopping and removing a pane; Option-q detaches while programs keep running.
Run `st native` again to reconnect. Option-/ shows effective keys and
Option-Space opens the searchable action palette. See [terminal key settings](commands.md#keys)
and [native configuration](native.md#configuration) for customization.

### Trying native mode alongside v0.4.38

Keep the pinned v0.4.38 install available while evaluating a native candidate.
Use a separate `ST_PREFIX` and `ST_CONFDIR` for the candidate so each install
has its own update channel. Set a dedicated `ST_NATIVE_STATE` and
`ST_NATIVE_CONFIG` when running the candidate. Invoke `st` by its full path
when switching between installations. Open the same Git checkout in each
runtime to access the same files. Running tmux programs stay in tmux, and a
native workspace starts its own programs.

For a native-to-native update, check `st native installation` for running
hosts and keep the retained client path printed by the installer. Reconnect
using that client if the updated client reports an incompatible host. A host
crash or reboot loses its PTYs. Reopen affected programs explicitly and use
the application's own recovery, such as editor swap files or agent resume.
If the retained client predates pane motion, give its `native --native-config`
command a copy of your configuration with `theme.motion` omitted. The retained
client validates the configuration before it attaches.

## From source

For a persistent installation from source:

```sh
git clone https://github.com/dawksh/supertree ~/projects/supertree
ln -sf ~/projects/supertree/bin/st ~/.local/bin/st
echo 'source-file ~/projects/supertree/tmux/supertree.conf' >> ~/.tmux.conf
tmux source-file ~/.tmux.conf      # or prefix + r
```

Needs `tmux`, `git`, `fzf`, the programs used by the configured windows, and
`~/.local/bin` on `PATH`. `st doctor` checks the active layout, generated split
binding, and live tmux binding. If files or bindings are damaged, run `st repair`.
It downloads and verifies the installer for the **installed release**, reinstalls
its command and modules, regenerates bindings from your config, and reloads tmux.
A config with invalid shell syntax is saved as `config.broken.*` before defaults
are restored. Repair reports live keys overridden by other tmux bindings and
duplicate `ST_KEY_*` assignments, naming each affected key and the active tmux
action. Move the Supertree `source-file` line after conflicting bindings or
choose a different `ST_KEY_*` value, then run repair again. Run `st update`
separately to move to a newer release. Source installs should restore their
checkout with Git and reload their tmux config.

## Update

```sh
st update
st update --channel canary   # switch to canary releases
st update --channel stable   # switch back to stable
```

`st update` checks GitHub for the latest release on your channel and installs it
immediately when a newer version is available. Switching from canary to an
older stable release installs it anyway and says it is a downgrade. It verifies the release installer, then uses it to
refresh the command, modules, and tmux bindings together while keeping your
chosen harness, window layout, and optional core choice. Core downloads are
verified before replacement and stay paired with their shell release. A running
daemon keeps its loaded code; after upgrading the core, run `st next daemon stop`
then `st next daemon start` to load the new version without closing terminal programs.
Release assets are checked before the current
executable is replaced. The update reports its network steps immediately and
times out if a release request stalls. Run `st --version` to see the installed version.

Older single-file installations migrate on the first command after `st update`.
The compatibility entrypoint installs the module bundle and then runs that command.

Source installs made with the symlink instructions above are not overwritten;
update those with `git pull` instead.

For release assets, channels and publishing, see [Releases](releases.md). Native host retention and recovery are covered in [Native runtime](native-runtime.md#recovery).
