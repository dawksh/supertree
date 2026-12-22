# shellcheck shell=bash
# supertree maintenance module

installed_tmux_conf() {
  local tmux_conf=${TMUX_CONF:-} manifest
  manifest="$(st_executable).install"
  [ -n "$tmux_conf" ] || [ ! -f "$manifest" ] || tmux_conf=$(sed -n '2p' "$manifest")
  printf '%s' "${tmux_conf:-$HOME/.tmux.conf}"
}

installed_fragment() {
  local confdir=${ST_CONFDIR:-} manifest
  manifest="$(st_executable).install"
  [ -n "$confdir" ] || [ ! -f "$manifest" ] || confdir=$(sed -n '1p' "$manifest")
  printf '%s/supertree.conf' "${confdir:-$HOME/.config/supertree}"
}

tmux_source_line() {
  local path=$1
  path=${path//\\/\\\\}
  path=${path//\"/\\\"}
  path=${path//\$/\\\$}
  printf 'source-file "%s"' "$path"
}

# Compare the live root key table with tmux's own parsing of the generated
# fragment on an isolated server. This catches later bindings, unbinds, and
# sourced files that replace Supertree keys without guessing tmux syntax.
audit_bindings() {
  local fragment=$1 mode=${2:-doctor} socket key expected actual duplicates=0 mismatches=0
  local keys
  [ -f "$fragment" ] || { printf '  MISS  bindings file missing: %s\n' "$fragment"; return 1; }
  keys=$(awk '$1 == "bind" && $2 == "-n" { print $3 }' "$fragment" | sort -u)
  [ -n "$keys" ] || { printf '  MISS  no Supertree keys in %s\n' "$fragment"; return 1; }
  while IFS= read -r key; do
    [ -n "$key" ] || continue
    if [ "$(awk -v key="$key" '$1 == "bind" && $2 == "-n" && $3 == key { n++ } END { print n+0 }' "$fragment")" -gt 1 ]; then
      printf '  WARN  %s is assigned more than once in %s; the last binding wins\n' "$key" "$fragment"
      duplicates=1
    fi
  done <<EOF
$keys
EOF
  [ "$duplicates" = 0 ] ||
    printf '  --    assign unique ST_KEY_* values in %s, then run st repair\n' "$ST_CONFIG"
  if ! tmux list-sessions >/dev/null 2>&1; then
    printf '  --    no live tmux server; key overrides cannot be checked\n'
    [ "$duplicates" = 0 ]; return $?
  fi
  socket="st-binding-audit-$$-$RANDOM"
  if ! tmux -L "$socket" -f /dev/null new-session -d -s audit 'sleep 30' >/dev/null 2>&1 ||
     ! tmux -L "$socket" source-file "$fragment" >/dev/null 2>&1; then
    tmux -L "$socket" kill-server >/dev/null 2>&1 || true
    printf '  MISS  tmux could not parse %s\n' "$fragment"
    return 1
  fi
  while IFS= read -r key; do
    [ -n "$key" ] || continue
    expected=$(tmux -L "$socket" list-keys -T root "$key" 2>/dev/null || true)
    actual=$(tmux list-keys -T root "$key" 2>/dev/null || true)
    [ "$expected" != "$actual" ] || continue
    mismatches=1
    if [ -n "$actual" ]; then
      printf '  WARN  %s is overridden by: %s\n' "$key" "$actual"
    else
      printf '  WARN  %s is unbound in the live tmux server\n' "$key"
    fi
    printf '        Supertree expects: %s\n' "$expected"
  done <<EOF
$keys
EOF
  tmux -L "$socket" kill-server >/dev/null 2>&1 || true
  if [ "$mismatches" = 1 ]; then
    if [ "$mode" = repair ]; then
      printf '  --    reloading Supertree keys; move its source line after conflicting bindings in %s\n' "$(installed_tmux_conf)"
    else
      printf '  --    run st repair, then check bindings after the Supertree source line in %s\n' "$(installed_tmux_conf)"
    fi
  fi
  [ "$duplicates" = 0 ] && [ "$mismatches" = 0 ]
}

# Minimums per decision 6 in the redesign plan, from the fzf CHANGELOG and tmux CHANGES:
# https://github.com/junegunn/fzf/blob/master/CHANGELOG.md  https://github.com/tmux/tmux/blob/master/CHANGES
doctor_versions() {
  local v
  if command -v fzf >/dev/null 2>&1; then
    v=$(fzf_version)
    if [ -z "$v" ]; then printf '  WARN  fzf version unreadable; the picker needs 0.45 or newer\n'
    elif version_at_least "$v" 0 45; then printf '  ok    fzf %s.%s (0.45 or newer)\n' "${v% *}" "${v#* }"
    else printf '  MISS  fzf %s.%s is too old; the picker needs 0.45 or newer\n' "${v% *}" "${v#* }"; return 1; fi
  fi
  command -v tmux >/dev/null 2>&1 || return 0
  v=$(tmux -V 2>/dev/null | awk '{ v = $2; sub(/^next-/, "", v); split(v, p, /[^0-9]+/); if (p[1] != "") print p[1] " " p[2] + 0 }')
  if [ -z "$v" ]; then printf '  WARN  tmux version unreadable; supertree needs 3.3 or newer\n'
  elif version_at_least "$v" 3 3; then printf '  ok    tmux %s.%s (3.3 or newer)\n' "${v% *}" "${v#* }"
  else printf '  MISS  tmux %s.%s is too old; supertree needs 3.3 or newer\n' "${v% *}" "${v#* }"; return 1; fi
}

dep_fix() {
  local pkg=$1
  case $1 in
    nvim) pkg=neovim;;
    claude|codex|opencode) printf '  fix   install %s, or pick another agent with st config\n' "$1"; return 0;;
  esac
  if command -v brew >/dev/null 2>&1; then printf '  fix   brew install %s\n' "$pkg"
  else printf '  fix   install %s with your package manager\n' "$pkg"; fi
}

# Piped output keeps the plain "ok / MISS / WARN / --" lines scripts and tests read.
cmd_doctor() {
  local out rc=0
  [ -t 1 ] || { doctor_checks; return; }
  out=$(doctor_checks) || rc=$?
  printf '%s\n' "$out" | awk -v okc="$UI_OK" -v errc="$UI_ERR" -v warnc="$UI_WARN" -v dim="$UI_DIM" \
    -v a="$UI_A" -v r="$UI_R" -v gok="$G_OK" -v gerr="$G_ERR" -v gwarn="$G_WARN" '
    /^  ok    / { print "  " okc gok r "  " substr($0, 9); next }
    /^  MISS  / { print "  " errc gerr r "  " substr($0, 9); problems++; next }
    /^  WARN  / { print "  " warnc gwarn r "  " substr($0, 9); problems++; next }
    /^  fix   / { print "     " dim "fix" r "  " a substr($0, 9) r; next }
    /^  --    / { if (!info++) print ""; print "  " dim substr($0, 9) r; next }
    { print "  " dim $0 r }
    END {
      if (problems) printf "\n  %s%d problem%s%s\n", errc, problems, (problems == 1 ? "" : "s"), r
      else printf "\n  %s%s%s  everything looks fine\n", okc, gok, r
    }'
  return "$rc"
}

doctor_checks() {
  local ok=0 b deps='tmux git fzf' agent_bin windows type tab tmux_conf
  local self fragment split_key width
  windows=$(configured_windows)
  window_enabled vim && deps="$deps nvim"
  if window_enabled agent; then agent_bin=$(harness_bin); deps="$deps $agent_bin"; fi
  for type in $windows; do
    case $type in agent|vim|shell) continue;; esac
    tab=$(tab_command "$type")
    deps="$deps ${tab%% *}"
  done
  [ "${ST_SIDEBAR:-1}" = 0 ] || deps="$deps curl"
  for b in $deps; do
    if command -v "$b" >/dev/null 2>&1; then printf '  ok    %s\n' "$b"
    else printf '  MISS  %s\n' "$b"; dep_fix "$b"; ok=1; fi
  done
  doctor_versions || ok=1
  self=$(command -v st 2>/dev/null) || self=""
  if [ -n "$self" ]; then printf '  ok    st on PATH (%s)\n' "$self"
  else printf '  MISS  st not on PATH\n'; printf '  fix   add ~/.local/bin to PATH in your shell profile\n'; ok=1; fi
  tmux_conf=$(installed_tmux_conf)
  fragment=$(installed_fragment)
  if [ -f "$ST_CONFIG" ] && ! bash -n "$ST_CONFIG" >/dev/null 2>&1; then
    printf '  MISS  %s has invalid shell syntax\n' "$ST_CONFIG"
    printf '  fix   bash -n %s  shows the line\n' "$ST_CONFIG"; ok=1
  fi
  if { [ "$ST_VERSION" = dev ] && grep -qF 'supertree.conf' "$tmux_conf" 2>/dev/null; } ||
     { grep -qxF "source-file $fragment" "$tmux_conf" 2>/dev/null || grep -qxF "$(tmux_source_line "$fragment")" "$tmux_conf" 2>/dev/null; }; then
    printf '  ok    %s sources supertree.conf\n' "$tmux_conf"
  else printf '  MISS  %s does not source supertree.conf\n' "$tmux_conf"; printf '  fix   st repair\n'; ok=1; fi
  if [ "$ST_VERSION" != dev ]; then
    split_key=${ST_KEY_SPLIT:-M-v}
    if [ -f "$fragment" ] && awk -v key="$split_key" '
      index($0, "bind -n " key " ") == 1 && / split"$/ { found=1 }
      END { exit !found }
    ' "$fragment"; then
      printf '  ok    %s binds %s to split\n' "$fragment" "$split_key"
    else
      printf '  MISS  %s does not bind %s to split\n' "$fragment" "$split_key"; printf '  fix   st repair\n'; ok=1
    fi
    audit_bindings "$fragment" doctor || ok=1
  fi
  case ${ST_THEME:-dark} in
    dark|light|ansi) ;;
    *) printf '  WARN  ST_THEME=%s is not a theme; colours fall back to dark\n' "$ST_THEME"
       printf '  fix   set ST_THEME to dark, light or ansi in %s\n' "$ST_CONFIG"; ok=1;;
  esac
  case $ST_SIDEBAR_WIDTH in
    *[!0-9]*|''|????*) width=0;;
    *) width=$((10#$ST_SIDEBAR_WIDTH));;
  esac
  if [ "$width" -lt 12 ] || [ "$width" -gt 80 ]; then
    printf '  WARN  ST_SIDEBAR_WIDTH=%s is outside 12 to 80 columns\n' "$ST_SIDEBAR_WIDTH"
    printf '  fix   set ST_SIDEBAR_WIDTH between 12 and 80 in %s\n' "$ST_CONFIG"; ok=1
  fi
  printf '  --    worktree root %s\n' "$ST_WORKTREE_ROOT"
  printf '  --    repos known   %s\n' "$( [ -f "$ST_REPOS" ] && wc -l < "$ST_REPOS" | tr -d ' ' || echo 0)"
  printf '  --    harness       %s (%s)\n' "$(harness_label)" "$ST_HARNESS"
  printf '  --    windows       %s\n' "$(printf '%s\n' "$windows" | while read -r type; do window_name "$type"; printf ' '; done | sed 's/ $//')"
  printf '  --    config        %s\n' "$ST_CONFIG"
  ui_depth
  [ -z "${NO_COLOR:-}" ] || UI_DEPTH=off
  printf '  --    colours       %s theme, %s, %s glyphs\n' "${ST_THEME:-dark}" "$UI_DEPTH" \
    "$([ -n "${ST_ASCII:-}" ] && printf ascii || printf unicode)"
  return $ok
}

installed_confdir() {
  local confdir=${ST_CONFDIR:-} manifest
  manifest="$(st_executable).install"
  [ -n "$confdir" ] || [ ! -f "$manifest" ] || confdir=$(sed -n '1p' "$manifest")
  printf '%s' "${confdir:-$HOME/.config/supertree}"
}

# Installs without a saved channel predate channels, so they follow stable.
saved_channel() {
  local channel=''
  [ ! -f "$1/channel" ] || channel=$(sed -n '1p' "$1/channel")
  case $channel in canary) printf canary;; *) printf stable;; esac
}

# Reads release tags on stdin and prints the newest vX.Y.Z one.
newest_release() {
  sed -n 's/^v\([0-9][0-9]*\)\.\([0-9][0-9]*\)\.\([0-9][0-9]*\)$/\1 \2 \3 &/p' |
    sort -n -k1,1 -k2,2 -k3,3 | tail -1 | awk '{ print $4 }'
}

cmd_update() {
  local channel='' current_channel
  while [ $# -gt 0 ]; do
    case $1 in
      --channel) [ $# -ge 2 ] || die "usage: st update [--channel stable|canary]"; channel=$2; shift 2;;
      --channel=*) channel=${1#--channel=}; shift;;
      *) die "usage: st update [--channel stable|canary]";;
    esac
  done
  case $channel in
    ''|stable|canary) ;;
    *) die "unknown release channel: $channel (use stable or canary)";;
  esac
  command -v curl >/dev/null 2>&1 || die "curl is required to update st"
  command -v tar >/dev/null 2>&1 || die "tar is required to update st"
  command -v sha256sum >/dev/null 2>&1 || command -v shasum >/dev/null 2>&1 ||
    die "sha256sum or shasum is required to update st"

  local release_root release_api latest_url latest releases self prefix confdir tmp cleanup expected_sum actual_sum
  release_root=${ST_RELEASE_ROOT:-https://github.com/dawksh/supertree}
  release_api=${ST_RELEASE_API:-https://api.github.com/repos/dawksh/supertree}
  confdir=$(installed_confdir)
  current_channel=$(saved_channel "$confdir")
  channel=${channel:-$current_channel}
  printf 'st: checking for updates...\n'
  if [ "$channel" = canary ]; then
    # Canary follows the newest release of either kind; GitHub hides drafts from this list.
    # https://docs.github.com/en/rest/releases/releases#list-releases
    releases=$(curl -fsS --connect-timeout 10 --max-time 30 -H 'Accept: application/vnd.github+json' \
      "$release_api/releases?per_page=30") || die "could not check for updates"
    latest=$(printf '%s\n' "$releases" | grep -o '"tag_name": *"[^"]*"' | sed 's/.*"\([^"]*\)"$/\1/' | newest_release)
  else
    latest_url=$(curl -fsS --connect-timeout 10 --max-time 30 -o /dev/null -w '%{redirect_url}' "$release_root/releases/latest") ||
      die "could not check for updates"
    latest=${latest_url##*/}
  fi
  case $latest in
    ''|*[!A-Za-z0-9._-]*) die "could not determine the latest $channel release";;
  esac

  [ "$ST_VERSION" != dev ] || die "development install detected — update it with git"
  if [ "$ST_VERSION" = "$latest" ]; then
    if [ "$channel" != "$current_channel" ]; then
      mkdir -p "$confdir" && printf '%s\n' "$channel" > "$confdir/channel" ||
        die "could not save the release channel in $confdir"
      printf 'st: switched to the %s channel; %s is already its latest version\n' "$channel" "$ST_VERSION"
      return 0
    fi
    if [ "$channel" = canary ]; then printf 'st: %s is already the latest canary version\n' "$ST_VERSION"
    else printf 'st: %s is already the latest version\n' "$ST_VERSION"; fi
    return 0
  fi
  if [ "$(printf '%s\n' "$ST_VERSION" "$latest" | newest_release)" = "$ST_VERSION" ]; then
    printf 'st: %s on the %s channel is older than the installed %s; installing it anyway\n' "$latest" "$channel" "$ST_VERSION"
  fi

  self=$(st_executable)
  [ ! -L "$self" ] || die "source install detected — update it with git"
  prefix=$(dirname "$self")
  [ -w "$prefix" ] || die "cannot update $self (directory is not writable)"
  tmp=$(mktemp -d)
  printf -v cleanup 'rm -rf %q' "$tmp"
  trap "$cleanup" EXIT
  printf 'st: downloading %s...\n' "$latest"
  curl -fsSL --connect-timeout 10 --max-time 60 "$release_root/releases/download/$latest/install.sh" -o "$tmp/install.sh" ||
    die "could not download installer for st $latest"
  curl -fsSL --connect-timeout 10 --max-time 60 "$release_root/releases/download/$latest/SHA256SUMS" -o "$tmp/SHA256SUMS" ||
    die "could not download checksums for st $latest"
  expected_sum=$(awk '$2 == "install.sh" { print $1 }' "$tmp/SHA256SUMS")
  if command -v sha256sum >/dev/null 2>&1; then actual_sum=$(sha256sum "$tmp/install.sh")
  else actual_sum=$(shasum -a 256 "$tmp/install.sh"); fi
  [ -n "$expected_sum" ] && [ "$expected_sum" = "${actual_sum%% *}" ] ||
    die "installer for st $latest does not match its published checksum; nothing was changed"
  bash -n "$tmp/install.sh" || die "downloaded installer is not valid bash"
  (
    unset ST_HARNESS ST_WINDOWS ST_CONFIG
    export ST_STATE ST_WORKTREE_ROOT
    # A historical installer cannot inventory native hosts. Retain the current
    # client before invoking it, and refuse a native downgrade it cannot manage.
    if native_install_has_state "$ST_STATE" ||
       { [ -f "$self.install" ] && [ "$(sed -n '4p' "$self.install")" = native ]; }; then
      grep -q 'ST_INSTALL_MODE' "$tmp/install.sh" ||
        die "target installer predates safe native packaging; use a retained matching client instead"
    fi
    if ! grep -q 'ST_INSTALL_MODE' "$tmp/install.sh"; then
      native_install_retain "$prefix" "$ST_VERSION" || die "could not retain the matching native client"
    fi
    ST_VERSION=$latest ST_CHANNEL=$channel ST_PREFIX=$prefix ST_CONFDIR=$confdir \
      TMUX_CONF="$(installed_tmux_conf)" ST_YES=1 ST_UPDATE=1 \
      bash "$tmp/install.sh"
  ) || die "could not install st $latest"
  # Installers released before channels do not save it themselves.
  printf '%s\n' "$channel" > "$confdir/channel" ||
    printf 'st: could not save the release channel in %s\n' "$confdir" >&2
  printf 'st: updated %s -> %s\n' "$ST_VERSION" "$latest"
}

cmd_version() {
  if [ "$ST_VERSION" = dev ]; then printf "st %s\n" "$ST_VERSION"; return; fi
  printf "st %s (%s)\n" "$ST_VERSION" "$(saved_channel "$(installed_confdir)")"
}

# Replaces KEY=… in the config, or appends it; an empty value removes the line.
config_set() { # key value
  local key=$1 value=$2 staged
  case $value in *"'"*) die "config values cannot contain a single quote";; esac
  mkdir -p "$(dirname "$ST_CONFIG")"
  [ -f "$ST_CONFIG" ] || : > "$ST_CONFIG"
  staged=$(mktemp "$ST_CONFIG.XXXXXX")
  awk -v key="$key" -v line="${value:+$key='$value'}" '
    index($0, key "=") == 1 { if (line != "" && !done) print line; done = 1; next }
    { print }
    END { if (line != "" && !done) print line }' "$ST_CONFIG" > "$staged"
  mv "$staged" "$ST_CONFIG"
}

config_rows() {
  local windows type
  windows=$(for type in $ST_WINDOWS; do printf '%s, ' "$(window_name "$type")"; done)
  windows=${windows%, }
  printf 'agent      %s%s%s\tagent\n' "$UI_B" "$(harness_label)" "$UI_R"
  printf 'windows    %s%s%s\twindows\n' "$UI_B" "$windows" "$UI_R"
  printf 'waiting    %s%s%s  %scount on the status line%s\tstatus\n' "$UI_B" \
    "$([ "${ST_STATUS_RIGHT:-0}" = 1 ] && printf on || printf off)" "$UI_R" "$UI_DIM" "$UI_R"
  printf 'notify     %s%s%s  %sdesktop notices%s\tnotify\n' "$UI_B" \
    "$([ "${ST_NOTIFY:-0}" = 1 ] && printf on || printf off)" "$UI_R" "$UI_DIM" "$UI_R"
  printf 'sidebar    %s%s%s\tsidebar\n' "$UI_B" \
    "$([ "${ST_SIDEBAR:-1}" = 0 ] && printf off || printf on)" "$UI_R"
}

config_pick_harness() {
  local pick
  pick=$(printf '%s\n' claude codex openrouter |
    awk -v cur="$ST_HARNESS" -v mark="$G_RUN" '{ print ($0 == cur ? mark " " : "  ") $0 }' |
    ui_fzf --height=100% --reverse --border=rounded --border-label=' Agent ' --prompt='Agent › ' \
        --header="$(ui_hints ⏎ choose esc back)" --bind='esc:abort' ${FZF_GUTTER[@]+"${FZF_GUTTER[@]}"}) || return 0
  pick=${pick#??}
  [ "$pick" != "$ST_HARNESS" ] || return 0
  config_set ST_HARNESS "$pick"
  ST_HARNESS=$pick
}

# Enter adds a window at the end or removes it, so the order is the order you add them.
config_pick_windows() {
  local types type pick list n
  types="agent vim shell $(compgen -v ST_TAB_ | sed 's/^ST_TAB_//' | tr '\n' ' ')"
  list=$ST_WINDOWS
  while :; do
    pick=$(for type in $types; do
      n=$(printf '%s\n' $list | grep -nxF -- "$type" | cut -d: -f1)
      printf '%s  %s%s\t%s\n' "${n:- }" "$type" "$([ "$type" != agent ] || printf ' (%s)' "$(harness_label)")" "$type"
    done | ui_fzf --delimiter=$'\t' --with-nth=1 --height=100% --reverse --border=rounded \
        --border-label=' Windows ' --prompt='Window › ' \
        --header="$(ui_hints ⏎ 'add at the end / remove' esc save)" --bind='esc:abort' ${FZF_GUTTER[@]+"${FZF_GUTTER[@]}"}) || break
    type=${pick##*$'\t'}
    if printf '%s\n' $list | grep -qxF -- "$type"; then
      list=$(printf '%s\n' $list | grep -vxF -- "$type" | tr '\n' ' ')
    else
      list="$list $type"
    fi
    list=$(printf '%s' "$list" | tr -s ' ' | sed 's/^ //; s/ $//')
  done
  [ -n "$list" ] || { ui_warn windows "at least one is needed; kept $ST_WINDOWS"; sleep 1.5; return 0; }
  [ "$list" != "$ST_WINDOWS" ] || return 0
  config_set ST_WINDOWS "$list"
  ST_WINDOWS=$list
}

cmd_config() {
  local pick changed=0 pid
  [ $# -eq 0 ] || die "usage: st config"
  if [ ! -t 0 ] || [ ! -t 1 ] || ! command -v fzf >/dev/null 2>&1; then
    printf 'agent\t%s\nwindows\t%s\nwaiting\t%s\nnotify\t%s\nsidebar\t%s\nconfig\t%s\n' "$ST_HARNESS" "$ST_WINDOWS" \
      "$([ "${ST_STATUS_RIGHT:-0}" = 1 ] && printf on || printf off)" \
      "$([ "${ST_NOTIFY:-0}" = 1 ] && printf on || printf off)" \
      "$([ "${ST_SIDEBAR:-1}" = 0 ] && printf off || printf on)" "$ST_CONFIG"
    return 0
  fi
  ui_colour_on
  if declare -F fzf_gutter_init >/dev/null; then fzf_gutter_init; fi
  while :; do
    pick=$(config_rows | ui_fzf --ansi --delimiter=$'\t' --with-nth=1 --height=100% --reverse --no-sort \
      --border=rounded --border-label=' Settings ' --border-label-pos=3 --prompt='Setting › ' \
      --header="$(ui_hints ⏎ change esc done)   $(ui_path "$ST_CONFIG")" --header-first \
      --bind='esc:abort' ${FZF_GUTTER[@]+"${FZF_GUTTER[@]}"}) || break
    case ${pick##*$'\t'} in
      agent) config_pick_harness;;
      windows) config_pick_windows;;
      status) if [ "${ST_STATUS_RIGHT:-0}" = 1 ]; then ST_STATUS_RIGHT=''; else ST_STATUS_RIGHT=1; fi
              config_set ST_STATUS_RIGHT "$ST_STATUS_RIGHT";;
      notify) if [ "${ST_NOTIFY:-0}" = 1 ]; then ST_NOTIFY=''; else ST_NOTIFY=1; fi
              config_set ST_NOTIFY "$ST_NOTIFY";;
      sidebar) if [ "${ST_SIDEBAR:-1}" = 0 ]; then ST_SIDEBAR=1; config_set ST_SIDEBAR ''
               else ST_SIDEBAR=0; config_set ST_SIDEBAR 0; fi;;
    esac
    changed=1
  done
  [ "$changed" = 1 ] || return 0
  ui_ok saved "$(ui_path "$ST_CONFIG")"
  # The refresher read the old config when it started; a fresh one picks up the status line.
  pid=$(cat "${ST_SIDEBAR_DIR:-/nonexistent}/poll.lock/pid" 2>/dev/null) || pid=''
  if [ -n "$pid" ] && declare -F sidebar_poll_start >/dev/null && kill "$pid" 2>/dev/null; then
    rm -rf "$ST_SIDEBAR_DIR/poll.lock"
    sidebar_poll_start
  fi
  ui_info "open worktrees" "pick up agent and window changes when reopened (st down, then st go)"
}

cmd_uninstall() {
  [ $# -eq 0 ] || die "usage: st uninstall"
  local self confdir tmux_conf fragment config staged sessions sess manifest key binding module_dir
  local fragment_keys=''
  local had_fragment=0 current_sess='' close_current=0
  self=$(st_executable)
  [ -L "$self" ] || [ "$ST_VERSION" != dev ] ||
    die "run the installed st command, not the development source file"
  [ "$(basename "$self")" = st ] || die "unexpected executable path: $self"
  manifest="$self.install"
  confdir=${ST_CONFDIR:-}
  [ -n "$confdir" ] || [ ! -f "$manifest" ] || confdir=$(sed -n '1p' "$manifest")
  confdir=${confdir:-$HOME/.config/supertree}
  tmux_conf=$(installed_tmux_conf)
  fragment="$confdir/supertree.conf"
  if [ -f "$fragment" ]; then
    had_fragment=1
    fragment_keys=$(awk '$1 == "bind" && $2 == "-n" { print $3 }' "$fragment")
  fi
  config=${ST_CONFIG_FROM_ENV:-$confdir/config}
  if [ -d "$ST_STATE" ]; then
    local state_real
    state_real=$(cd "$ST_STATE" && pwd -P)
    [ "$state_real" != / ] && [ "$state_real" != "$HOME" ] ||
      die "unsafe state directory: $ST_STATE"
  fi
  printf 'will uninstall:\n  command  %s\n  bindings %s\n  config   %s\n  state    %s\n' \
    "$self" "$fragment" "$config" "$ST_STATE" >&2
  [ -f "$tmux_conf" ] && printf '  tmux     %s (Supertree source line)\n' "$tmux_conf" >&2
  ui_ask 'proceed?' n || die "aborted"

  # The database must not be removed while a core still owns it. Source
  # uninstalls remove only the link; their binary remains in the checkout.
  local next_binary=$st_lib_dir/st-next
  [ "$ST_VERSION" != dev ] || next_binary=$st_bin_dir/st-next
  native_install_check "$next_binary" "$ST_STATE" --check-removal ||
    die "cannot uninstall while native hosts are running or uncertain; inspect st native installation"
  if [ "$ST_VERSION" != dev ]; then
    native_install_retain "$(dirname "$self")" "$ST_VERSION" || die "could not retain the matching native client"
  fi
  if [ -x "$next_binary" ] && [ -d "$ST_STATE/next" ]; then
    ( export ST_STATE ST_WORKTREE_ROOT; "$next_binary" daemon stop ) ||
      die "could not stop the workspace core; stop it before uninstalling"
  fi

  sessions=$(known_sessions)
  if home_is_open; then sessions=$(printf '%s\n%s' "$sessions" "$ST_HOME_SESSION"); fi
  [ -z "${TMUX:-}" ] || current_sess=$(current_session)
  while IFS= read -r sess; do
    [ -n "$sess" ] || continue
    evacuate_clients "$sess"
    if [ "$sess" = "$current_sess" ]; then close_current=1; continue; fi
    tmux kill-session -t "=$sess" 2>/dev/null || true
  done <<EOF
$sessions
EOF

  if [ -f "$tmux_conf" ] && { grep -qxF "source-file $fragment" "$tmux_conf" || grep -qxF "$(tmux_source_line "$fragment")" "$tmux_conf"; }; then
    staged=$(mktemp "${tmux_conf}.st.XXXXXX")
    cp -p "$tmux_conf" "$staged"
    # Remove only the line installed for this fragment and its marker.
    ST_SOURCE_LINE=$(tmux_source_line "$fragment") ST_SOURCE_LEGACY="source-file $fragment" awk '
      BEGIN { target=ENVIRON["ST_SOURCE_LEGACY"]; quoted=ENVIRON["ST_SOURCE_LINE"] }
      { if ($0 == target || $0 == quoted) { if (prev != "# supertree" && have) print prev; have=0; next }
        if (have) print prev; prev=$0; have=1 }
      END { if (have) print prev }
    ' "$tmux_conf" > "$staged"
    mv "$staged" "$tmux_conf"
  fi
  rm -f -- "$fragment" "$config" "$confdir/channel"
  [ ! -d "$confdir" ] || rmdir "$confdir" 2>/dev/null || true
  if command -v tmux >/dev/null 2>&1 && tmux list-sessions >/dev/null 2>&1; then
    for key in M-w M-e M-Tab M-r M-1 M-2 M-3 M-4 M-5 M-6 M-7 M-8 M-9 M-q M-s M-B M-j M-k M-v M-V M-/ $fragment_keys; do
      binding=$(tmux list-keys -T root "$key" 2>/dev/null || true)
      case $binding in *"$self"*) tmux unbind-key -n "$key" 2>/dev/null || true;; esac
    done
    if [ "$had_fragment" = 1 ]; then
      for key in M-q M-Q $fragment_keys; do
        binding=$(tmux list-keys -T root "$key" 2>/dev/null || true)
        case $binding in *'detach-client'*) tmux unbind-key -n "$key" 2>/dev/null || true;; esac
      done
      for key in M-n M-p M-h M-l M-x $fragment_keys; do
        binding=$(tmux list-keys -T root "$key" 2>/dev/null || true)
        case $binding in *'next-window'*|*'previous-window'*|*'select-pane -L'*|*'select-pane -R'*|*'kill-pane'*) tmux unbind-key -n "$key" 2>/dev/null || true;; esac
      done
    fi
    if [ "$(tmux show-options -gv status-left 2>/dev/null || true)" = \
      ' #{?@supertree_label,#{@supertree_label},#S} ' ]; then
      tmux set-option -gu status-left 2>/dev/null || true
      [ "$(tmux show-options -gv status-left-length 2>/dev/null || true)" != 60 ] ||
        tmux set-option -gu status-left-length 2>/dev/null || true
    fi
    tmux set-option -gu @st_need_text 2>/dev/null || true
    [ ! -f "$tmux_conf" ] || tmux source-file "$tmux_conf" 2>/dev/null || true
  fi
  if { [ "$ST_VERSION" != dev ] && [ -x "$next_binary" ]; } || native_install_has_state "$ST_STATE"; then
    printf 'st: preserved native state/registry at %s and matching clients in %s/st-native-clients\n' \
      "$ST_STATE" "$(dirname "$self")" >&2
  else
    rm -rf -- "$ST_STATE"
  fi
  if [ "$ST_VERSION" != dev ]; then
    for module_dir in "$(dirname "$self")"/st-lib-*; do
      [ -d "$module_dir" ] && [ ! -L "$module_dir" ] &&
        [ -f "$module_dir/00-core.sh" ] || continue
      rm -rf -- "$module_dir"
    done
  fi
  rm -f -- "$self" "$manifest"
  ui_ok uninstalled st
  if [ "$close_current" = 1 ]; then
    tmux kill-session -t "=$current_sess" 2>/dev/null || true
  fi
}


st_register_command 'update' cmd_update 'install the latest release ([--channel stable|canary])'
st_register_command 'uninstall' cmd_uninstall 'remove the command, config, bindings, and state'
st_register_command 'doctor' cmd_doctor 'check the installation'
st_register_command 'config' cmd_config 'change agent, windows, status line and sidebar'
cmd_binding_audit() { audit_bindings "$(installed_fragment)" "${1:-doctor}"; }
st_register_command '_binding-audit' cmd_binding_audit
st_register_command 'version' cmd_version 'show the installed version'

# Every colour role as this terminal draws it, for comparing machines.
cmd_palette() {
  local role tone glyphs=unicode
  [ -z "${ST_ASCII:-}" ] || glyphs=ascii
  ui_colour_on
  printf '  theme %s · colour %s · glyphs %s\n\n' "${ST_THEME:-dark}" "${UI_DEPTH:-off}" "$glyphs"
  for role in A:accent IN:input RUN:running OK:ok WARN:warn ERR:error DIM:dim REPO:repo; do
    tone="UI_${role%%:*}"
    printf '  %s%s %s%s\n' "${!tone}" "$G_RUN" "${role#*:}" "$UI_R"
  done
}
st_register_command '_palette' cmd_palette ''
