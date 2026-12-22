#!/usr/bin/env bash
# supertree installer
#   curl -fsSL https://github.com/dawksh/supertree/releases/latest/download/install.sh | bash
#
# env overrides:
#   ST_VERSION=v0.1.0   install a specific release instead of latest
#   ST_CHANNEL=canary   follow canary (newest pre-release) instead of stable;
#                       remembered in $ST_CONFDIR/channel for st update
#   ST_PREFIX=~/bin     where the st binary goes        (default ~/.local/bin)
#   ST_CONFDIR=~/.conf  where the tmux fragment goes    (default ~/.config/supertree)
#   ST_NO_TMUX_CONF=1   skip touching ~/.tmux.conf
#   ST_YES=1            answer yes to every prompt (non-interactive installs)
#   ST_HARNESS=codex     choose claude, codex, or openrouter without a prompt
#   ST_WINDOWS='agent shell'  choose and order tmux windows
#   ST_WITH_NEXT=1      include the Go core (0 to omit; preserves existing choice in legacy mode)
#   ST_INSTALL_MODE=legacy  install the tmux/fzf workflow (fresh v1+ installs default to native)
# tmux keys are read from ST_KEY_* in the config (see README "Keys")
set -euo pipefail

INSTALL_CALLER_PATH=$PATH
PATH="$HOME/.local/bin:$HOME/.opencode/bin:$PATH"

REPO=dawksh/supertree
RELEASE_ROOT=${ST_RELEASE_ROOT:-https://github.com/$REPO}
VERSION=${ST_VERSION:-latest}
PREFIX=${ST_PREFIX:-$HOME/.local/bin}
CONFDIR=${ST_CONFDIR:-$HOME/.config/supertree}
TMUX_CONF=${TMUX_CONF:-$HOME/.tmux.conf}
CONFIG="$CONFDIR/config"
previous_version=''
[ ! -f "$PREFIX/st" ] ||
  previous_version=$(sed -n "s/^ST_VERSION='\([A-Za-z0-9._-]*\)'$/\1/p" "$PREFIX/st" | head -1)
CHANNEL=${ST_CHANNEL:-}
[ -n "$CHANNEL" ] || [ ! -f "$CONFDIR/channel" ] || CHANNEL=$(sed -n '1p' "$CONFDIR/channel")
CHANNEL=${CHANNEL:-stable}
case $CHANNEL in
  stable|canary) ;;
  *) printf 'st: unknown release channel: %s (use stable or canary)\n' "$CHANNEL" >&2; exit 1;;
esac
RELEASE_API=${ST_RELEASE_API:-https://api.github.com/repos/$REPO}
HARNESS_OVERRIDE=${ST_HARNESS:-}
WINDOWS_OVERRIDE_SET=${ST_WINDOWS+x}
WINDOWS_OVERRIDE=${ST_WINDOWS:-}

command -v curl >/dev/null 2>&1 || { printf 'st: curl is required\n' >&2; exit 1; }
command -v tar >/dev/null 2>&1 || { printf 'st: tar is required\n' >&2; exit 1; }
command -v sha256sum >/dev/null 2>&1 || command -v shasum >/dev/null 2>&1 ||
  { printf 'st: sha256sum or shasum is required\n' >&2; exit 1; }

# Canary follows the newest release of either kind; GitHub hides drafts from this list.
# https://docs.github.com/en/rest/releases/releases#list-releases
if [ "$VERSION" = latest ] && [ "$CHANNEL" = canary ]; then
  printf 'st: checking for the latest canary release...\n'
  releases=$(curl -fsS --connect-timeout 10 --max-time 30 -H 'Accept: application/vnd.github+json' \
    "$RELEASE_API/releases?per_page=30") || {
    printf 'st: could not list releases\n' >&2
    exit 1
  }
  VERSION=$(printf '%s\n' "$releases" | grep -o '"tag_name": *"[^"]*"' | sed 's/.*"\([^"]*\)"$/\1/' |
    sed -n 's/^v\([0-9][0-9]*\)\.\([0-9][0-9]*\)\.\([0-9][0-9]*\)$/\1 \2 \3 &/p' |
    sort -n -k1,1 -k2,2 -k3,3 | tail -1 | awk '{ print $4 }')
fi
if [ "$VERSION" = latest ]; then
  printf 'st: checking for the latest release...\n'
  latest_url=$(curl -fsS --connect-timeout 10 --max-time 30 -o /dev/null -w '%{redirect_url}' "$RELEASE_ROOT/releases/latest") || {
    printf 'st: could not determine the latest release\n' >&2
    exit 1
  }
  VERSION=${latest_url##*/}
fi
case $VERSION in
  ''|*[!A-Za-z0-9._-]*) printf 'st: invalid release version: %s\n' "$VERSION" >&2; exit 1;;
esac
BASE="$RELEASE_ROOT/releases/download/$VERSION"

# Select the default after resolving the release, so a pinned 0.x install
# keeps its legacy behavior even if this installer was fetched from v1.
NATIVE_LAUNCH=0
case $VERSION in v[1-9]*.[0-9]*.[0-9]*) NATIVE_LAUNCH=1;; esac
INSTALL_MODE=${ST_INSTALL_MODE:-auto}
if [ "$INSTALL_MODE" = auto ]; then
  INSTALL_MODE=legacy
  if [ "${ST_WITH_NEXT:-auto}" != 0 ]; then
    if { [ -f "$PREFIX/st.install" ] && [ "$(sed -n '4p' "$PREFIX/st.install")" = native ]; } ||
       { [ -n "$previous_version" ] && [ -f "$PREFIX/st-lib-$previous_version/.native-install" ]; }; then
      INSTALL_MODE=native
    elif [ "$NATIVE_LAUNCH" = 1 ] && [ ! -e "$PREFIX/st" ] && [ ! -L "$PREFIX/st" ] &&
         [ ! -e "$PREFIX/st.install" ] && [ ! -L "$PREFIX/st.install" ]; then
      INSTALL_MODE=native
    fi
  fi
fi
case $INSTALL_MODE in
  legacy) ;;
  native)
    [ "${ST_WITH_NEXT:-1}" != 0 ] || { printf 'st: native installation requires ST_WITH_NEXT=1\n' >&2; exit 1; }
    ST_WITH_NEXT=1
    ST_NO_TMUX_CONF=1;;
  *) printf 'st: ST_INSTALL_MODE must be legacy, native, or auto\n' >&2; exit 1;;
esac
CONFIG_BROKEN=0
if [ "$INSTALL_MODE" = legacy ] && [ "${ST_REPAIR:-0}" = 1 ] && [ -f "$CONFIG" ] && ! bash -n "$CONFIG"; then
  CONFIG_BROKEN=1
  printf 'st: config has invalid shell syntax; it will be backed up and replaced\n' >&2
fi

# ----------------------------------------------------------------- output

# This file runs alone from curl, so it carries a generated copy of the colours in
# bin/st-lib/05-ui.sh. scripts/release.sh rejects a release where a `tone` line differs.
B=""; D=""; R=""; GRN=""; RED=""; YLW=""; CYN=""
tone() { # name dark-hex dark-256 light-hex light-256 16-colour-index
  local hex=$2 index=$3 code
  if [ "${ST_THEME:-dark}" = light ]; then hex=$4 index=$5; fi
  case $DEPTH in
    rgb) printf -v code '38;2;%d;%d;%d' "0x${hex:0:2}" "0x${hex:2:2}" "0x${hex:4:2}";;
    256) code="38;5;$index";;
    *) code=3$6; [ "$6" -lt 8 ] || code=$((82 + $6));;
  esac
  printf -v "$1" '\033[%sm' "$code"
}
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
  DEPTH=16
  if [ "${ST_THEME:-dark}" != ansi ]; then
    case ${TERM:-} in *256color*|*-direct) DEPTH=256;; esac
    case ${COLORTERM:-} in truecolor|24bit) DEPTH=rgb;; esac
    [ -z "${TMUX:-}" ] || DEPTH=rgb
  fi
  B=$'\033[1m'; R=$'\033[0m'
  # palette:begin generated by scripts/gen-palette.go from internal/uitheme/theme.go
  tone CYN          5ccfe6 80  0b6680 24  6
  tone GRN          9fdc7c 150 126c34 22  2
  tone YLW          ffb454 215 9a4a08 94  3
  tone RED          ff7a7a 210 b91c1c 124 1
  tone D            949494 246 566170 59  8
  # palette:end
fi

WIDTH=56
UI_TTY=0
if [ -t 1 ] && [ "${TERM:-dumb}" != dumb ]; then UI_TTY=1; fi
if [ "$UI_TTY" = 1 ]; then
  WIDTH=$(tput cols 2>/dev/null || echo 80)
  [ "$WIDTH" -gt 100 ] && WIDTH=100
  [ "$WIDTH" -lt 40 ] && WIDTH=40
  WIDTH=$((WIDTH - 8))
  CLEAR='\033[2K\r'
else CLEAR='\n'; fi
rule() {
  local i=0
  printf '  %s' "$D"
  while [ "$i" -lt "$WIDTH" ]; do printf '-'; i=$((i + 1)); done
  printf '%s\n' "$R"
}
title() {
  local role=installer workspace=tmux
  [ "$UI_TTY" = 1 ] && return
  [ "${ST_UPDATE:-0}" != 1 ] || role=updater
  [ "$INSTALL_MODE" != native ] || workspace=native
  printf '\n%s%s' "$CYN" "$B"
  printf '%s\n' \
    '   ___  _   _  ___  ___  ___  _____  ___  ___  ___' \
    '  / __|| | | || _ \| __|| _ \|_   _|| _ \| __|| __|' \
    '  \__ \| |_| ||  _/| _| |   /  | |  |   /| _| | _|' \
    '  |___/ \___/ |_|  |___||_|_\  |_|  |_|_\|___||___|'
  printf '%s\n' "$R"
  printf '  %sworktrees × %s × coding agents%s   %s%s %s%s\n' "$D" "$workspace" "$R" "$D" "$role" "$VERSION" "$R"
  rule
}
screen() { # phase, heading, description
  local phase=$1 heading=$2 description=$3 lines cols total=4 progress='' i=1 workspace=TMUX
  [ "$UI_TTY" = 1 ] || return 0
  [ "$INSTALL_MODE" != native ] || workspace=NATIVE
  [ "${ST_UPDATE:-0}" != 1 ] || total=3
  cols=$(tput cols 2>/dev/null || echo 80)
  lines=$(tput lines 2>/dev/null || echo 24)
  printf '\033[H\033[2J'
  printf '\n  %s+%s+%s\n' "$D" "$(printf '%*s' "$WIDTH" '' | tr ' ' '-')" "$R"
  if [ "$cols" -ge 68 ]; then
    printf '  %s|%s  %s%s  ___ _   _ ___ ___ ___ _____ ___ ___ ___%s\n' "$D" "$R" "$CYN" "$B" "$R"
    printf '  %s|%s      / __| | | | _ \ __| _ \_   _| _ \ __| __|\n' "$D" "$R"
    printf '  %s|%s      \__ \ |_| |  _/ _||   / | | |   / _|| _|\n' "$D" "$R"
    printf '  %s|%s      |___/\___/|_| |___|_|_\ |_| |_|_\___|___|\n' "$D" "$R"
  else
    printf '  %s|%s  %s%sSUPERTREE%s\n' "$D" "$R" "$CYN" "$B" "$R"
  fi
  printf '  %s|%s  %sWORKTREES / %s / AGENTS%s\n' "$D" "$R" "$D" "$workspace" "$R"
  rule
  while [ "$i" -le "$total" ]; do
    if [ "$i" -le "$phase" ]; then progress="${progress}==="
    else progress="${progress}---"; fi
    i=$((i + 1))
  done
  printf '  %s%s%s\n' "$CYN" "$progress" "$R"
  printf '  %s%02d / %02d%s   %s%s%s\n' "$CYN" "$phase" "$total" "$R" "$B" "$heading" "$R"
  printf '  %s%s%s\n' "$D" "$description" "$R"
  rule
  if [ "$lines" -ge 30 ]; then
    printf '\033[s\033[%d;1H  %ssupertree %s  /  %s  /  %s%s\033[u' \
      "$((lines - 1))" "$D" "$VERSION" "${ST_UPDATE:+UPDATE}${ST_UPDATE:-INSTALL}" \
      "github.com/dawksh/supertree" "$R"
  fi
  printf '\n'
}
step() { # number, title, description
  if [ "$UI_TTY" = 1 ]; then screen "$((10#$1))" "$2" "$3"; return; fi
  printf '\n  %s%s%s  %s%s%s\n' "$CYN" "$1" "$R" "$B" "$2" "$R"
  [ -z "${3:-}" ] || printf '      %s%s%s\n' "$D" "$3" "$R"
  printf '\n'
}
ok()   { printf '      %s✔%s  %s\n' "$GRN" "$R" "$1"; }
bad()  { printf '      %s✘%s  %s\n' "$RED" "$R" "$1"; }
warn() { printf '      %s!%s  %s\n' "$YLW" "$R" "$1"; }
die()  { printf '\n      %s✘ %s%s\n\n' "$RED" "$1" "$R" >&2; exit 1; }

row() { # name, status glyph+color, detail
  printf '      %s  %-10s %s%s%s\n' "$2" "$1" "$D" "$3" "$R"
}

# A small branching tree grows while a command runs. Only animate on a terminal;
# redirected installs remain a readable, stable log.
activity() { # label, command...
  local label=$1 pid frame=0 status
  shift
  if [ "$UI_TTY" != 1 ]; then "$@"; return; fi
  "$@" & pid=$!
  while kill -0 "$pid" 2>/dev/null; do
    case $frame in
      0) printf '\r\033[2K      %s[o]       %s%s' "$CYN" "$label" "$R";;
      1) printf '\r\033[2K      %s[o--+]    %s%s' "$CYN" "$label" "$R";;
      2) printf '\r\033[2K      %s[o--+--o] %s%s' "$CYN" "$label" "$R";;
      3) printf '\r\033[2K      %s[o--+--o--+] %s%s' "$CYN" "$label" "$R";;
    esac
    frame=$(((frame + 1) % 4))
    sleep 0.14
  done
  status=0; wait "$pid" || status=$?
  printf '\r\033[2K'
  return "$status"
}

ask() { # question -> 0 yes, 1 no
  [ "${ST_YES:-0}" = 1 ] && return 0
  [ -r /dev/tty ] || { warn "no terminal to ask on; skipping"; return 1; }
  local a
  printf '\n      %s %s[Y/n]%s ' "$1" "$D" "$R"
  # a failed read means no one is there to answer — never take that as consent
  if ! { read -r a < /dev/tty; } 2>/dev/null; then
    printf '\n'; warn "no terminal to ask on; skipping"; return 1
  fi
  case ${a:-y} in y|Y|yes|YES) return 0;; *) return 1;; esac
}

# --------------------------------------------------------------- harness

harness_valid() {
  case $1 in *[!A-Za-z0-9_-]*|'') return 1;; *) return 0;; esac
}

harness_bin() {
  case $1 in
    claude) echo claude;;
    codex) echo codex;;
    openrouter) echo opencode;;
    *) echo "";;
  esac
}

harness_label() {
  case $1 in
    claude) echo "Claude Code";;
    codex) echo "Codex";;
    openrouter) echo "OpenRouter via OpenCode";;
    *) echo "$1 (custom)";;
  esac
}

select_harness() {
  local configured="" choice=""
  CONFIG_HARNESS_NEEDS_WRITE=0
  if [ -n "$HARNESS_OVERRIDE" ]; then
    harness_valid "$HARNESS_OVERRIDE" || die "invalid ST_HARNESS: $HARNESS_OVERRIDE"
    HARNESS=$HARNESS_OVERRIDE
    CONFIG_HARNESS_NEEDS_WRITE=1
    return
  fi
  if [ -f "$CONFIG" ] && [ "$CONFIG_BROKEN" = 0 ]; then
    configured=$( ( unset ST_HARNESS; . "$CONFIG"; printf '%s' "${ST_HARNESS:-}" ) )
    if harness_valid "$configured"; then
      HARNESS=$configured
      return
    fi
  fi
  if [ -r /dev/tty ] && [ "${ST_YES:-0}" != 1 ]; then
    printf '      1  Claude Code %s(default)%s\n' "$D" "$R"
    printf '      2  Codex\n'
    printf '      3  OpenRouter %s(via OpenCode)%s\n' "$D" "$R"
    printf '\n      choose harness %s[1]%s ' "$D" "$R"
    read -r choice < /dev/tty || choice=""
  fi
  case ${choice:-1} in
    1|claude) HARNESS=claude;;
    2|codex) HARNESS=codex;;
    3|openrouter) HARNESS=openrouter;;
    *) die "unknown harness choice: $choice";;
  esac
  CONFIG_HARNESS_NEEDS_WRITE=1
}

windows_valid() {
  local type seen=' ' LC_ALL=C
  [ -n "$1" ] || return 1
  for type in $1; do
    # Custom tab names need ST_TAB_<name>; st checks that when it reads the config.
    case $type in *[!A-Za-z0-9_]*) return 1;; esac
    case $seen in *" $type "*) return 1;; esac
    seen="$seen$type "
  done
}

windows_include() {
  case " $WINDOWS " in *" $1 "*) return 0;; *) return 1;; esac
}

select_windows() {
  local configured=""
  CONFIG_WINDOWS_NEEDS_WRITE=0
  if [ "$WINDOWS_OVERRIDE_SET" = x ]; then
    windows_valid "$WINDOWS_OVERRIDE" || die "invalid ST_WINDOWS: $WINDOWS_OVERRIDE"
    WINDOWS=$WINDOWS_OVERRIDE
    CONFIG_WINDOWS_NEEDS_WRITE=1
    return
  fi
  if [ -f "$CONFIG" ] && [ "$CONFIG_BROKEN" = 0 ]; then
    configured=$( ( unset ST_WINDOWS; . "$CONFIG"; printf '%s' "${ST_WINDOWS-__ST_UNSET__}" ) )
    if [ "$configured" != __ST_UNSET__ ]; then
      if ! windows_valid "$configured"; then
        if [ "${ST_REPAIR:-0}" != 1 ]; then
          die "invalid ST_WINDOWS in $CONFIG: $configured"
        fi
        printf 'st: invalid ST_WINDOWS in %s; it will be backed up and replaced\n' "$CONFIG" >&2
        CONFIG_BROKEN=1
        WINDOWS='agent vim shell'
        CONFIG_WINDOWS_NEEDS_WRITE=1
        return
      fi
      WINDOWS=$configured
      return
    fi
  fi
  WINDOWS='agent vim shell'
  [ -f "$CONFIG" ] || CONFIG_WINDOWS_NEEDS_WRITE=1
}

write_config() {
  local staged="$tmpdir/config"
  if [ -f "$CONFIG" ] && { [ "$CONFIG_HARNESS_NEEDS_WRITE" = 1 ] || [ "$CONFIG_WINDOWS_NEEDS_WRITE" = 1 ]; }; then
    awk -v harness="$HARNESS" -v windows="$WINDOWS" \
        -v write_harness="$CONFIG_HARNESS_NEEDS_WRITE" -v write_windows="$CONFIG_WINDOWS_NEEDS_WRITE" '
      BEGIN { harness_written=0; windows_written=0 }
      /^ST_HARNESS=/ && write_harness { if (!harness_written) print "ST_HARNESS=" harness; harness_written=1; next }
      /^ST_WINDOWS=/ && write_windows { if (!windows_written) print "ST_WINDOWS=\047" windows "\047"; windows_written=1; next }
      { print }
      END {
        if (write_harness && !harness_written) print "ST_HARNESS=" harness
        if (write_windows && !windows_written) print "ST_WINDOWS=\047" windows "\047"
      }
    ' "$CONFIG" > "$staged"
    install -m 0644 "$staged" "$CONFIG"
  elif [ ! -f "$CONFIG" ]; then
    printf '%s\n' \
      '# supertree user config — sourced as shell by st' \
      '# built-ins: claude, codex, openrouter (OpenCode connected to OpenRouter)' \
      "ST_HARNESS=$HARNESS" \
      "ST_WINDOWS='$WINDOWS'" \
      '' \
      '# Custom harness example:' \
      '# ST_HARNESS=aider' \
      "# ST_HARNESS_COMMAND='aider'" \
      "# ST_HARNESS_RESUME_COMMAND='aider --resume'" > "$CONFIG"
  fi
}

# ---------------------------------------------------------------- bindings

# The path passes through tmux's double-quote parsing, format expansion, and
# /bin/sh -c, so quote for sh first, then escape for tmux.
tmux_shell_word() {
  local q="'" escaped_q="'\\''" word
  word="'${1//$q/$escaped_q}'"
  word=${word//\\/\\\\}
  word=${word//\"/\\\"}
  word=${word//\$/\\\$}
  printf '%s' "${word//#/##}"
}

tmux_source_line() {
  local path=$1
  path=${path//\\/\\\\}
  path=${path//\"/\\\"}
  path=${path//\$/\\\$}
  printf 'source-file "%s"' "$path"
}

render_bindings() {
  local keys key pair st_word script split_vertical_key
  case $PREFIX in *$'\n'*) die "ST_PREFIX must not contain a newline";; esac
  keys=$( ( [ ! -f "$CONFIG" ] || . "$CONFIG"
    split_vertical_key=${ST_KEY_SPLIT_VERTICAL:-M-V}
    # An older config may already use M-V for the original split key.
    if [ -z "${ST_KEY_SPLIT_VERTICAL:-}" ] && [ "${ST_KEY_SPLIT:-M-v}" = M-V ]; then
      split_vertical_key=M-U
    fi
    for pair in "M-w=${ST_KEY_PICKER:-M-w}" "M-e=${ST_KEY_TOGGLE:-M-e}" \
      "M-Tab=${ST_KEY_LAST:-M-Tab}" "M-r=${ST_KEY_ROOTS:-M-r}" \
      "M-1=${ST_KEY_WINDOW_1:-M-1}" "M-2=${ST_KEY_WINDOW_2:-M-2}" "M-3=${ST_KEY_WINDOW_3:-M-3}" \
      "M-4=${ST_KEY_WINDOW_4:-M-4}" "M-5=${ST_KEY_WINDOW_5:-M-5}" "M-6=${ST_KEY_WINDOW_6:-M-6}" \
      "M-7=${ST_KEY_WINDOW_7:-M-7}" "M-8=${ST_KEY_WINDOW_8:-M-8}" "M-9=${ST_KEY_WINDOW_9:-M-9}" \
      "M-n=${ST_KEY_NEXT_TAB:-M-n}" "M-p=${ST_KEY_PREV_TAB:-M-p}" \
      "M-s=${ST_KEY_SIDEBAR:-M-s}" "M-B=${ST_KEY_SIDEBAR_TOGGLE:-M-B}" \
      "M-h=${ST_KEY_PANE_LEFT:-M-h}" "M-l=${ST_KEY_PANE_RIGHT:-M-l}" \
      "M-x=${ST_KEY_CLOSE_PANE:-M-x}" "M-v=${ST_KEY_SPLIT:-M-v}" \
      "M-V=$split_vertical_key" \
      "M-j=${ST_KEY_NEXT_TREE:-M-j}" "M-k=${ST_KEY_PREV_TREE:-M-k}" "M-/=${ST_KEY_HELP:-M-/}" \
      "M-q=${ST_KEY_LEAVE:-M-q}" "M-Q=${ST_KEY_DETACH:-M-Q}"; do
      key=${pair#*=}
      case $key in (''|*[!A-Za-z0-9_/-]*) die "invalid key binding in $CONFIG: $key";; esac
      printf '%s ' "$pair"
    done ) ) || return 1
  st_word=$(tmux_shell_word "$PREFIX/st" | sed 's/[\\&|]/\\&/g')
  script="s|~/.local/bin/st|$st_word|g"
  for pair in $keys; do
    key=${pair#*=}
    # Mark rewritten lines so swapped keys are not rewritten twice.
    script="$script
s|^bind -n ${pair%%=*} |bind -n @st@$key |"
  done
  sed "$script
s|^bind -n @st@|bind -n |" "$tmpdir/supertree.conf" > "$CONFDIR/supertree.conf"
}

verify_asset() { # downloaded file name
  local expected actual
  expected=$(awk -v name="$1" '$2 == name { print $1 }' "$tmpdir/SHA256SUMS")
  if command -v sha256sum >/dev/null 2>&1; then actual=$(sha256sum "$tmpdir/$1")
  else actual=$(shasum -a 256 "$tmpdir/$1"); fi
  [ -n "$expected" ] && [ "$expected" = "${actual%% *}" ] ||
    die "$1 from $VERSION does not match its published checksum; nothing was changed"
}

next_asset() {
  local platform machine
  case $(uname -s) in
    Darwin) platform=darwin;;
    Linux) platform=linux;;
    *) die "no workspace core binary for this operating system; use ST_WITH_NEXT=0 for shell-only installation";;
  esac
  case $(uname -m) in
    x86_64|amd64) machine=amd64;;
    arm64|aarch64) machine=arm64;;
    *) die "no workspace core binary for this architecture; use ST_WITH_NEXT=0 for shell-only installation";;
  esac
  printf 'st-next-%s-%s' "$platform" "$machine"
}

# ------------------------------------------------------------ dependencies

DEPS="tmux git fzf"
[ "$INSTALL_MODE" != native ] || DEPS=git

dep_why() {
  case $1 in
    tmux)   echo "required for sessions and windows";;
    git)    echo "required for worktrees";;
    fzf)    echo "tree picker (M-w)";;
    nvim)   echo "editor for the vim window";;
    claude) echo "selected agent harness (agent window)";;
    codex) echo "selected agent harness (agent window)";;
    opencode) echo "OpenRouter agent harness (agent window)";;
  esac
}

dep_version() {
  local v
  case $1 in
    tmux) v=$(tmux -V 2>/dev/null);;                    # tmux has no --version
    nvim) v=$(nvim --version 2>/dev/null | head -1);;
    *)    v=$("$1" --version 2>/dev/null | head -1) || v="";;
  esac
  printf '%s' "$v" | grep -oE '[0-9]+\.[0-9]+(\.[0-9]+)?' | head -1 || true
}

# Keep the install gate in sync with st doctor and the picker. Unreadable
# versions remain warnings, as they are in doctor; known old versions cannot
# install a command whose picker or tmux UI will fail at runtime.
minimum_tool_version() {
  case $1 in
    fzf) printf '0.45';;
    tmux) printf '3.3';;
  esac
}

version_at_least() { # actual required
  local actual_major actual_minor required_major required_minor
  actual_major=${1%%.*}
  actual_minor=${1#*.}; actual_minor=${actual_minor%%.*}
  required_major=${2%%.*}
  required_minor=${2#*.}
  [ "$actual_major" -gt "$required_major" ] ||
    { [ "$actual_major" -eq "$required_major" ] && [ "$actual_minor" -ge "$required_minor" ]; }
}

check_minimum_versions() {
  local tool minimum actual
  [ "$INSTALL_MODE" != native ] || return 0
  for tool in tmux fzf; do
    command -v "$tool" >/dev/null 2>&1 || continue
    minimum=$(minimum_tool_version "$tool")
    actual=$(dep_version "$tool")
    if [ -z "$actual" ]; then
      warn "$tool version could not be read; $minimum or newer is required"
    elif ! version_at_least "$actual" "$minimum"; then
      die "$tool $actual is too old; install $minimum or newer before installing supertree"
    fi
  done
}

detect_pm() {
  if command -v brew >/dev/null 2>&1; then echo brew
  elif command -v apt-get >/dev/null 2>&1; then echo apt
  elif command -v dnf >/dev/null 2>&1; then echo dnf
  elif command -v pacman >/dev/null 2>&1; then echo pacman
  elif command -v apk >/dev/null 2>&1; then echo apk
  else echo none; fi
}

pkg_name() { # cmd, pm
  case $1 in
    nvim) echo neovim;;
    *)    echo "$1";;
  esac
}

sudo_if_needed() {
  [ "$(id -u)" = 0 ] && { echo ""; return; }
  command -v sudo >/dev/null 2>&1 && echo sudo || echo ""
}

install_one() { # cmd, pm, logfile
  local cmd=$1 pm=$2 log=$3 pkg S
  pkg=$(pkg_name "$cmd"); S=$(sudo_if_needed)

  # Agent harnesses ship their own installers.
  if [ "$cmd" = claude ]; then
    if [ "$pm" = brew ]; then brew install --cask claude-code >>"$log" 2>&1
    else curl -fsSL https://claude.ai/install.sh | bash >>"$log" 2>&1; fi
    return
  fi
  if [ "$cmd" = codex ]; then
    curl -fsSL https://chatgpt.com/codex/install.sh | sh >>"$log" 2>&1
    return
  fi
  if [ "$cmd" = opencode ]; then
    curl -fsSL https://opencode.ai/install | bash >>"$log" 2>&1
    return
  fi

  case $pm in
    brew)   brew install "$pkg" >>"$log" 2>&1;;
    apt)    $S apt-get update -qq >>"$log" 2>&1 && $S apt-get install -y "$pkg" >>"$log" 2>&1;;
    dnf)    $S dnf install -y "$pkg" >>"$log" 2>&1;;
    pacman) $S pacman -S --noconfirm "$pkg" >>"$log" 2>&1;;
    apk)    $S apk add "$pkg" >>"$log" 2>&1;;
    *)      return 1;;
  esac
}

# ------------------------------------------------------------------ main

tmpdir=$(mktemp -d)
staged_command='' staged_modules='' previous_modules='' backup_directory=''
modules_destination="$PREFIX/st-lib-$VERSION"
cleanup_install() {
  # If the command was never activated, put its previous modules back.
  # Keeping the staged paths lets this also cover signals between renames.
  if [ -n "$staged_command" ] && [ -f "$staged_command" ]; then
    if [ -n "$staged_modules" ] && [ ! -e "$staged_modules" ]; then
      rm -rf -- "$modules_destination" || warn "could not remove incomplete modules at $modules_destination"
    fi
    if [ -n "$previous_modules" ] && { [ -e "$previous_modules" ] || [ -L "$previous_modules" ]; }; then
      if [ -e "$modules_destination" ] || [ -L "$modules_destination" ] ||
         ! mv -- "$previous_modules" "$modules_destination"; then
        warn "could not restore previous modules; they are saved at $previous_modules"
      fi
    fi
  elif [ -n "$previous_modules" ]; then
    rm -rf -- "$previous_modules"
  fi
  [ -z "$backup_directory" ] || rmdir "$backup_directory" 2>/dev/null || true
  rm -rf "$tmpdir"
  [ -z "$staged_command" ] || rm -f -- "$staged_command"
  [ -z "$staged_modules" ] || rm -rf -- "$staged_modules"
}
trap cleanup_install EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
LOG="$tmpdir/install.log"

title
if [ "$INSTALL_MODE" = native ]; then
  step "01" "Native workspace" "Use your terminal with optional agent, editor and shell recipes."
  HARNESS=codex WINDOWS='agent vim shell'
  CONFIG_HARNESS_NEEDS_WRITE=0 CONFIG_WINDOWS_NEEDS_WRITE=0
else
  step "01" "Workspace" "Choose what every new tree opens."
  select_harness
  select_windows
  row "harness" "${GRN}✔${R}" "$(harness_label "$HARNESS")"
  row "windows" "${GRN}✔${R}" "${WINDOWS// / · }"
fi
harness_cmd=$(harness_bin "$HARNESS")
if [ "$INSTALL_MODE" != native ]; then
  windows_include vim && DEPS="$DEPS nvim"
  windows_include agent && [ -n "$harness_cmd" ] && DEPS="$DEPS $harness_cmd"
fi

if [ "${ST_UPDATE:-0}" != 1 ]; then
step "02" "Dependencies" "Checking the tools this workspace needs."

missing=""
for d in $DEPS; do
  if command -v "$d" >/dev/null 2>&1; then
    version=$(dep_version "$d")
    minimum=$(minimum_tool_version "$d")
    if [ -n "$minimum" ] && [ -n "$version" ] && ! version_at_least "$version" "$minimum"; then
      row "$d" "${RED}✘${R}" "$version — needs $minimum or newer"
    else
      row "$d" "${GRN}✔${R}" "$version"
    fi
  else
    row "$d" "${RED}✘${R}" "not found — $(dep_why "$d")"
    missing="$missing $d"
  fi
done

if [ -n "$missing" ]; then
  pm=$(detect_pm)
  n=$(printf '%s' "$missing" | wc -w | tr -d ' ')
  if [ "$pm" = none ]; then
    printf '\n'
    warn "$n missing, and no supported package manager found"
    warn "install them yourself, then re-run this installer"
    [ "$(uname -s)" = Darwin ] && warn "on macOS: https://brew.sh"
  elif ask "install $n missing package(s) with $B$pm$R?"; then
    printf '\n'
    for d in $missing; do
      printf '      %s…%s installing %-8s' "$D" "$R" "$d"
      if activity "installing $d" install_one "$d" "$pm" "$LOG"; then printf "$CLEAR"; ok "installed $d"
      else printf "$CLEAR"; bad "failed $d — see log below"; fi
    done
    hash -r 2>/dev/null || true
    still=""
    for d in $missing; do command -v "$d" >/dev/null 2>&1 || still="$still $d"; done
    if [ -n "$still" ]; then
      printf '\n'; warn "still missing:$still"
      if [ -s "$LOG" ]; then
        printf '\n%s' "$D"; tail -12 "$LOG" | sed 's/^/    /'; printf '%s\n' "$R"
      fi
    fi
  else
    printf '\n'; warn "skipped — supertree installs anyway, some features stay dark"
  fi
fi
fi

check_minimum_versions

# ------------------------------------------------------------- supertree

if [ "${ST_UPDATE:-0}" = 1 ]; then
  step "02" "Update" "Downloading and verifying the latest release."
else
  step "03" "Install" "Putting supertree in the right places."
fi

WITH_NEXT=${ST_WITH_NEXT:-auto}
HAD_NEXT=0
if { [ -f "$PREFIX/st.install" ] && [ "$(sed -n '3p' "$PREFIX/st.install")" = 1 ]; } ||
   { [ -n "$previous_version" ] && { [ -f "$PREFIX/st-lib-$previous_version/.with-next" ] || [ -x "$PREFIX/st-lib-$previous_version/st-next" ]; }; }; then
  HAD_NEXT=1
fi
case $WITH_NEXT in
  auto)
    WITH_NEXT=$HAD_NEXT;;
  0|1) ;;
  *) die "ST_WITH_NEXT must be 0, 1, or auto";;
esac
NEXT_ASSET=''
if [ "$WITH_NEXT" = 1 ]; then NEXT_ASSET=$(next_asset); fi

activity "fetching command + modules" curl -fsSL --connect-timeout 10 --max-time 60 "$BASE/st.tar.gz" -o "$tmpdir/st.tar.gz" || die "could not download st from $BASE"
activity "fetching tmux bindings" curl -fsSL --connect-timeout 10 --max-time 60 "$BASE/supertree.conf" -o "$tmpdir/supertree.conf" || die "could not download supertree.conf from $BASE"
activity "fetching checksums" curl -fsSL --connect-timeout 10 --max-time 60 "$BASE/SHA256SUMS" -o "$tmpdir/SHA256SUMS" || die "could not download checksums from $BASE"
verify_asset st.tar.gz
verify_asset supertree.conf
if [ "$WITH_NEXT" = 1 ]; then
  awk -v name="$NEXT_ASSET" '$2 == name { found=1 } END { exit !found }' "$tmpdir/SHA256SUMS" ||
    die "$VERSION does not provide $NEXT_ASSET; use ST_WITH_NEXT=0 for shell-only installation"
  activity "fetching workspace core" curl -fsSL --connect-timeout 10 --max-time 60 "$BASE/$NEXT_ASSET" -o "$tmpdir/$NEXT_ASSET" ||
    die "could not download $NEXT_ASSET from $BASE"
  verify_asset "$NEXT_ASSET"
  chmod 0755 "$tmpdir/$NEXT_ASSET"
  next_version=$("$tmpdir/$NEXT_ASSET" --version) || die "downloaded workspace core cannot run on this system"
  case $next_version in
    "st-next $VERSION ("*")") ;;
    *) die "workspace core version does not match $VERSION; nothing was changed";;
  esac
fi
tar -tzf "$tmpdir/st.tar.gz" | awk '
  $0 == "st" || $0 == "st-lib/" || $0 == "st-lib/editor.lua" || $0 == "st-lib/program-theme.lua" || $0 ~ /^st-lib\/[A-Za-z0-9_.-]+\.sh$/ { next }
  { exit 1 }
' || die "downloaded st archive has unexpected paths"
mkdir "$tmpdir/package"
tar --no-same-owner -xzf "$tmpdir/st.tar.gz" -C "$tmpdir/package" || die "could not unpack st from $BASE"
head -1 "$tmpdir/package/st" | grep -q '^#!/usr/bin/env bash$' ||
  die "downloaded st does not look like a script"
[ -f "$tmpdir/package/st-lib/00-core.sh" ] || die "downloaded st is missing its modules"
for file in "$tmpdir/package"/st-lib/*.sh; do
  bash -n "$file" || die "downloaded st module has invalid shell syntax: $file"
done
bash -n "$tmpdir/package/st" || die "downloaded st has invalid shell syntax"

# Release assets keep a development placeholder so the same file can be tagged
# without a source edit. Record the resolved release in the installed command.
sed "s|^ST_VERSION='dev'$|ST_VERSION='$VERSION'|" "$tmpdir/package/st" > "$tmpdir/stamped"
grep -qx "ST_VERSION='$VERSION'" "$tmpdir/stamped" || die "downloaded st has invalid version metadata"

# mv treats an existing directory (including a symlink to one) as a destination
# container, so reject these before changing any installed files or state.
for destination in "$PREFIX/st" "$PREFIX/st.install" "$CONFDIR/channel"; do
  [ ! -d "$destination" ] || die "install file path is a directory: $destination"
done

# The helper comes from the verified archive, so repair works with damaged modules.
install_state=${ST_STATE:-$HOME/.local/state/supertree}
if [ -f "$tmpdir/package/st-lib/85-native-install.sh" ]; then
  . "$tmpdir/package/st-lib/85-native-install.sh"
else
  # Historical shell archives predate native lifecycle handling. Never use them
  # to replace an installation which could own native programs or replay state.
  [ "$HAD_NEXT" = 0 ] && [ ! -e "$install_state-native" ] &&
    [ ! -e "$install_state/native-roots" ] && [ -z "${ST_NATIVE_STATE:-}" ] ||
    die "this release predates safe native packaging; use a retained matching client instead"
  native_install_check() { return 0; }
  native_install_retain() { return 0; }
fi
inventory_binary="$PREFIX/st-lib-$previous_version/st-next"
[ "$WITH_NEXT" != 1 ] || inventory_binary="$tmpdir/$NEXT_ASSET"
if [ "$WITH_NEXT" = 0 ]; then
  native_install_check "$inventory_binary" "$install_state" --check-removal ||
    die "cannot omit the native core while native hosts are running or uncertain"
else
  native_install_check "$inventory_binary" "$install_state" ||
    warn "native inventory unavailable; retaining the previous client and all native state"
fi
native_install_retain "$PREFIX" "$previous_version" || die "could not retain the matching native client; nothing was replaced"

if [ "$WITH_NEXT" = 0 ] && [ "$HAD_NEXT" = 1 ] && [ -x "$PREFIX/st-lib-$previous_version/st-next" ]; then
  activity "stopping workspace core" "$PREFIX/st" next daemon stop ||
    die "could not stop the workspace core before removing it; stop it before opting out"
fi

mkdir -p "$PREFIX" "$CONFDIR"
staged_command=$(mktemp "$PREFIX/.st.install.XXXXXX")
staged_modules=$(mktemp -d "$PREFIX/.st-lib.install.XXXXXX")
install -m 0755 "$tmpdir/stamped" "$staged_command"
cp "$tmpdir/package"/st-lib/*.sh "$staged_modules/"
if [ -f "$tmpdir/package/st-lib/editor.lua" ]; then cp "$tmpdir/package/st-lib/editor.lua" "$staged_modules/"; fi
if [ -f "$tmpdir/package/st-lib/program-theme.lua" ]; then cp "$tmpdir/package/st-lib/program-theme.lua" "$staged_modules/"; fi
if [ "$WITH_NEXT" = 1 ]; then
  install -m 0755 "$tmpdir/$NEXT_ASSET" "$staged_modules/st-next"
  : > "$staged_modules/.with-next"
  [ "$INSTALL_MODE" != native ] || : > "$staged_modules/.native-install"
fi
if [ "$INSTALL_MODE" = native ] && [ "$NATIVE_LAUNCH" = 1 ]; then
  native_config=$(ST_NATIVE_CONFIG= "$tmpdir/$NEXT_ASSET" native config init) ||
    die "could not set up native configuration"
  row "config" "${GRN}✔${R}" "$native_config"
fi
if [ -e "$modules_destination" ] || [ -L "$modules_destination" ]; then
  backup_directory=$(mktemp -d "$PREFIX/.st-lib.previous.XXXXXX")
  previous_modules="$backup_directory/modules"
  mv -- "$modules_destination" "$previous_modules"
fi
if ! mv -- "$staged_modules" "$modules_destination"; then
  die "could not install st modules"
fi
if ! mv -f "$staged_command" "$PREFIX/st"; then
  die "could not install st command"
fi
if [ -n "$previous_version" ] && [ "$previous_version" != "$VERSION" ] &&
  [ -d "$PREFIX/st-lib-$previous_version" ] && [ ! -L "$PREFIX/st-lib-$previous_version" ]; then
  rm -rf -- "$PREFIX/st-lib-$previous_version"
fi
# Keep custom install paths for st uninstall.
printf '%s\n%s\n%s\n%s\n' "$CONFDIR" "$TMUX_CONF" "$WITH_NEXT" "$INSTALL_MODE" > "$PREFIX/st.install"
printf '%s\n' "$CHANNEL" > "$CONFDIR/channel"
row "command" "${GRN}✔${R}" "$PREFIX/st"
if [ "$WITH_NEXT" = 1 ]; then
  row "core" "${GRN}✔${R}" "$PREFIX/st-lib-$VERSION/st-next"
fi

if [ "$CONFIG_BROKEN" = 1 ]; then
  broken_backup=$(mktemp "$CONFIG.broken.XXXXXX")
  mv "$CONFIG" "$broken_backup"
  printf 'st: saved damaged config to %s\n' "$broken_backup" >&2
fi
if [ "$INSTALL_MODE" = native ]; then
  row "native" "${GRN}✔${R}" "installed native workspace"
elif [ "${ST_REPAIR:-0}" = 1 ] && [ "$CONFIG_BROKEN" = 0 ]; then
  if ! render_bindings 2>"$tmpdir/render-error"; then
    cat "$tmpdir/render-error" >&2
    grep -q 'invalid key binding in' "$tmpdir/render-error" ||
      die "could not render tmux bindings"
    broken_backup=$(mktemp "$CONFIG.broken.XXXXXX")
    mv "$CONFIG" "$broken_backup"
    printf 'st: saved invalid key config to %s\n' "$broken_backup" >&2
    render_bindings
  fi
else
  render_bindings
fi
[ "$INSTALL_MODE" = native ] || row "bindings" "${GRN}✔${R}" "$CONFDIR/supertree.conf"

if [ "$INSTALL_MODE" != native ]; then
  write_config
  row "harness" "${GRN}✔${R}" "$(harness_label "$HARNESS") · $CONFIG"
  row "windows" "${GRN}✔${R}" "${WINDOWS// / · }"
fi

if [ "${ST_NO_TMUX_CONF:-0}" != 1 ]; then
  source_line=$(tmux_source_line "$CONFDIR/supertree.conf")
  if [ -f "$TMUX_CONF" ] && { grep -qxF "$source_line" "$TMUX_CONF" || grep -qxF "source-file $CONFDIR/supertree.conf" "$TMUX_CONF"; }; then
    ok "tmux config  already wired up"
  else
    [ -f "$TMUX_CONF" ] && cp "$TMUX_CONF" "$TMUX_CONF.pre-supertree"
    printf '\n# supertree\n%s\n' "$source_line" >> "$TMUX_CONF"
    ok "tmux config  $TMUX_CONF (backup: .pre-supertree)"
  fi
  if command -v tmux >/dev/null 2>&1 && tmux list-sessions >/dev/null 2>&1; then
    if tmux source-file "$TMUX_CONF" >/dev/null 2>&1; then
      ok "tmux         reloaded"
      # A pinned archive can predate this command.
      if grep -q 'cmd_refresh_pane_borders' "$PREFIX/st-lib-$VERSION/50-tmux.sh" 2>/dev/null; then
        "$PREFIX/st" _refresh-pane-borders || warn "tmux could not refresh existing pane borders"
      fi
    else
      warn "tmux could not reload $TMUX_CONF"
    fi
    if [ "${ST_REPAIR:-0}" = 1 ]; then
      "$PREFIX/st" _binding-audit repair || true
      tmux source-file "$CONFDIR/supertree.conf" >/dev/null 2>&1 ||
        die "tmux could not load repaired bindings from $CONFDIR/supertree.conf"
    fi
  elif [ "${ST_REPAIR:-0}" = 1 ]; then
    "$PREFIX/st" _binding-audit repair || true
  fi
fi

case ":$INSTALL_CALLER_PATH:" in
  *":$PREFIX:"*) ;;
  *) printf '\n'; warn "$PREFIX is not on your PATH"
     printf '         %sexport PATH=%q:"$PATH"%s\n' "$D" "$PREFIX" "$R";;
esac

rule
if [ "${ST_UPDATE:-0}" = 1 ]; then
  step "03" "Updated" "supertree $VERSION is ready."
else
  step "04" "Ready" "supertree $VERSION is installed."
fi
if [ "$INSTALL_MODE" = native ]; then
  if [ "$NATIVE_LAUNCH" = 1 ]; then
    printf '      %sst%s                 open from a Git checkout\n' "$B" "$R"
  else
    printf '      %sst native%s          open from a Git checkout\n' "$B" "$R"
  fi
  printf '      %sst native installation%s  inventory native hosts before maintenance\n' "$B" "$R"
  printf '      Install your preferred editor/agent separately; missing recipes can be added later.\n'
else
  printf '      %sst doctor%s          verify the install\n' "$B" "$R"
  printf '      %sst new <branch>%s    start from any git repo\n' "$B" "$R"
  if [ "$NATIVE_LAUNCH" = 1 ]; then
    printf '      %sST_INSTALL_MODE=native st repair%s  switch bare st to the native workspace\n' "$B" "$R"
  fi
fi
if [ "$WITH_NEXT" = 1 ] && [ "$INSTALL_MODE" = legacy ]; then
  printf '      %sst next --version%s  inspect the optional workspace core\n' "$B" "$R"
  printf '      Restart a running core after updating: st next daemon stop; st next daemon start\n'
fi
if [ "$HARNESS" = openrouter ]; then
  printf '      %sopencode%s           run /connect and select OpenRouter once\n' "$B" "$R"
fi
if [ "$INSTALL_MODE" = native ]; then
  printf '\n      Option-w picker   Option-/ keys   Option-q detach (programs keep running)\n\n'
else
  printf '\n      %sM-w%s picker   %sM-e%s toggle   %sM-q%s / %sM-Q%s leave tmux\n\n' "$B" "$R" "$B" "$R" "$B" "$R" "$B" "$R"
fi
rule
printf '\n'
