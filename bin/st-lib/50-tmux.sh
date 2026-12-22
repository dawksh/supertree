# shellcheck shell=bash
# supertree tmux module

# The theme is part of it so open sessions restyle after ST_THEME changes.
ST_LAYOUT_VERSION=17-${ST_THEME:-dark}-${ST_PROGRAM_THEME:-workspace}

layout_signature() {
  printf '%s|%s|%s|%s' "$ST_HARNESS" "$ST_WINDOWS" "${ST_SHELL:-${SHELL:-/bin/zsh}}" "${ST_AGENT_MODE:-terminal}"
}

tree_shell() {
  local shell=${ST_SHELL:-${SHELL:-/bin/zsh}}
  [ -x "$shell" ] || die "shell is not executable: $shell"
  printf '%s' "$shell"
}

shell_command() {
  printf 'env -u NO_COLOR HOME=%q SHELL=%q %q -l' "$HOME" "$(tree_shell)" "$(tree_shell)"
}

# tmux starts panes from its server environment, which can differ from the
# command that created the session. Pin the resolved choices on this session.
session_environment() {
  local target="=$1" signature q="'" escaped="'\\''" i value saved resolved
  resolved=$(tree_shell) || return 1
  local names=(HOME SHELL ST_CONFIG ST_STATE ST_WORKTREE_ROOT ST_HARNESS ST_WINDOWS
    ST_AGENT_MODE ST_AGENT_TOOLS ST_THEME ST_PROGRAM_THEME ST_HARNESS_COMMAND ST_HARNESS_RESUME_COMMAND ST_SHELL)
  local values=("$HOME" "$resolved" "$ST_CONFIG" "$ST_STATE" "$ST_WORKTREE_ROOT" "$ST_HARNESS" "$ST_WINDOWS"
    "${ST_AGENT_MODE:-terminal}" "${ST_AGENT_TOOLS:-0}" "${ST_THEME:-dark}" "${ST_PROGRAM_THEME:-workspace}"
    "$ST_HARNESS_COMMAND" "$ST_HARNESS_RESUME_COMMAND" "${ST_SHELL:-}")
  # NUL separates values unambiguously. Neither harness command belongs in
  # a tmux user option or in the argument list of a tmux client.
  signature=$(printf '%s\0' "${names[@]}" "${values[@]}" -NO_COLOR | sha256_stream) || return 1
  if [ "$#" -ge 2 ]; then saved=$2
  else saved=$(tmux show-options -qv -t "$target:" @st_environment 2>/dev/null) || saved=''; fi
  [ "$saved" != "$signature" ] || return 0

  # Send one batch on stdin. tmux single quotes keep $, #, semicolons and
  # backslashes literal. Close the quote around each embedded apostrophe.
  target=${target//$q/$escaped}
  {
    for i in "${!names[@]}"; do
      value=${values[i]}
      printf "set-environment -t '%s' %s '%s'\n" "$target" "${names[i]}" "${value//$q/$escaped}"
    done
    printf "set-environment -t '%s' -r NO_COLOR\n" "$target"
    printf "set-option -t '%s:' @st_environment '%s'\n" "$target" "$signature"
  } | tmux source-file -
}

tab_command() {
  local var="ST_TAB_$1"
  printf '%s' "${!var:-}"
}

window_name() {
  # In UTF-8 locales A-Z can match accented letters, which are not valid in ST_TAB_<name>.
  local LC_ALL=C
  case $1 in
    agent) harness_window;;
    vim) printf 'nvim';;
    shell) printf 'shell';;
    *[!A-Za-z0-9_]*) die "invalid window type '$1' (letters, digits and _ only)";;
    *) [ -n "$(tab_command "$1")" ] ||
         die "unknown window type '$1' (choose from: agent vim shell, or set ST_TAB_$1)"
       printf '%s' "$1";;
  esac
}

configured_windows() {
  local type name seen_types=' ' seen_names=' '
  [ -n "$ST_WINDOWS" ] || die "ST_WINDOWS must contain at least one of: agent vim shell"
  for type in $ST_WINDOWS; do
    case $seen_types in
      *" $type "*) die "duplicate window type '$type' in ST_WINDOWS";;
    esac
    name=$(window_name "$type")
    case $seen_names in
      *" $name "*) die "configured windows resolve to duplicate tmux name '$name'";;
    esac
    seen_types="$seen_types$type "
    seen_names="$seen_names$name "
    printf '%s\n' "$type"
  done
}

window_enabled() {
  local wanted=$1 windows=${2:-} type
  [ -n "$windows" ] || windows=$(configured_windows)
  while read -r type; do [ "$type" = "$wanted" ] && return 0; done <<EOF
$windows
EOF
  return 1
}

st_self() { command -v st 2>/dev/null || printf '%s' "$HOME/.local/bin/st"; }

ST_HOME_SESSION=supertree

home_is_open() {
  [ "$(tmux show-options -qv -t "=$ST_HOME_SESSION:" @supertree_home 2>/dev/null || true)" = 1 ]
}

cmd_home() {
  local picker=0 main pane
  case ${1:-} in
    '') [ $# -eq 0 ] || die "usage: st home";;
    --picker) [ $# -eq 1 ] || die "usage: st home"; picker=1;;
    *) die "usage: st home";;
  esac
  main=$(main_worktree .) || main=''
  [ -z "$main" ] || register_repo "$main"
  if tmux has-session -t "=$ST_HOME_SESSION" 2>/dev/null; then
    home_is_open || die "tmux session '$ST_HOME_SESSION' already exists outside Supertree"
    session_environment "$ST_HOME_SESSION"
    if [ "$(tmux show-options -qv -t "=$ST_HOME_SESSION:" @st_layout 2>/dev/null)" != "$ST_LAYOUT_VERSION" ]; then
      style_session "$ST_HOME_SESSION"
      style_tab "=$ST_HOME_SESSION:shell" ''
      if declare -F sidebar_session >/dev/null; then sidebar_session "$ST_HOME_SESSION" "$PWD"; fi
      tmux set-option -t "=$ST_HOME_SESSION:" @st_layout "$ST_LAYOUT_VERSION"
    fi
  else
    tmux new-session -d -s "$ST_HOME_SESSION" -c "$PWD" -n shell "$(shell_command)" ||
      die "could not create Supertree home session"
    session_environment "$ST_HOME_SESSION"
    # Mark it as ours only after setup succeeds. On failure, remove the new
    # session so the next `st` can retry instead of seeing a broken home.
    if ! {
      tmux set-option -t "=$ST_HOME_SESSION:" @supertree_label 'Supertree' &&
      style_session "$ST_HOME_SESSION" &&
      style_tab "=$ST_HOME_SESSION:shell" '' &&
      { ! declare -F sidebar_session >/dev/null || sidebar_session "$ST_HOME_SESSION" "$PWD"; } &&
      tmux set-option -t "=$ST_HOME_SESSION:" @supertree_home 1 &&
      tmux set-option -t "=$ST_HOME_SESSION:" @st_layout "$ST_LAYOUT_VERSION"
    }; then
      tmux kill-session -t "=$ST_HOME_SESSION" >/dev/null 2>&1 || true
      die "could not initialize Supertree home session"
    fi
  fi
  if declare -F sidebar_poll_start >/dev/null; then sidebar_poll_start; fi
  if [ "$picker" = 1 ] && declare -F window_sidebar >/dev/null; then
    pane=$(window_sidebar "=$ST_HOME_SESSION:shell")
    [ -z "$pane" ] || tmux select-pane -t "$pane"
  fi
  if [ -n "${TMUX:-}" ]; then
    tmux switch-client -t "=$ST_HOME_SESSION"
  else
    tmux attach-session -t "=$ST_HOME_SESSION"
  fi
}

# run-shell and hook commands expand #{} formats before the shell runs them, so # is doubled.
# "dq": the word also sits inside tmux double quotes, where \ " and $ are special.
tmux_cmd_word() {
  local q="'" escaped_q="'\\''" word
  word="'${1//$q/$escaped_q}'"
  if [ "${2:-}" = dq ]; then
    word=${word//\\/\\\\}
    word=${word//\"/\\\"}
    word=${word//\$/\\\$}
  fi
  printf '%s' "${word//#/##}"
}

is_tree_session() {
  [ "$1" != "$ST_HOME_SESSION" ] &&
    [ -n "$(tmux show-options -qv -t "=$1:" @supertree_label 2>/dev/null)" ]
}

create_window() {
  local sess=$1 dir=$2 type=$3 initial=$4 self name run
  local cmd=()
  self=$(st_self)
  name=$(window_name "$type")
  # The first pane starts before session_environment can remove NO_COLOR from
  # tmux's server environment. Keep the user's UI preference out of programs.
  printf -v run 'env -u NO_COLOR HOME=%q SHELL=%q ST_CONFIG=%q ST_STATE=%q ST_WORKTREE_ROOT=%q ST_HARNESS=%q ST_WINDOWS=%q ST_HARNESS_COMMAND=%q ST_HARNESS_RESUME_COMMAND=%q ST_SHELL=%q ST_THEME=%q ST_PROGRAM_THEME=%q ST_AGENT_MODE=%q ST_AGENT_TOOLS=%q %q _run' \
    "$HOME" "$(tree_shell)" "$ST_CONFIG" "$ST_STATE" "$ST_WORKTREE_ROOT" \
    "$ST_HARNESS" "$ST_WINDOWS" "$ST_HARNESS_COMMAND" "$ST_HARNESS_RESUME_COMMAND" "${ST_SHELL:-}" "${ST_THEME:-dark}" "${ST_PROGRAM_THEME:-workspace}" "${ST_AGENT_MODE:-terminal}" "${ST_AGENT_TOOLS:-0}" "$self"
  case $type in
    agent) cmd=("$run _agent");;
    vim) cmd=("$run nvim");;
    shell) cmd=("$(shell_command)");;
    # Argument form skips tmux's own `sh -c`, so the configured command is parsed once.
    *) cmd=(env -u NO_COLOR "$self" _run /bin/sh -c "$(tab_command "$type")");;
  esac
  if [ "$initial" = 1 ]; then
    tmux new-session -d -s "$sess" -c "$dir" -n "$name" ${cmd[@]+"${cmd[@]}"} || return 1
  else
    tmux new-window -d -t "=$sess" -c "$dir" -n "$name" ${cmd[@]+"${cmd[@]}"} || return 1
  fi
  style_tab "=$sess:$name" "$(configured_windows | grep -nxF -- "$type" | cut -d: -f1)"
}

# Tab look is set per session and window so other tmux sessions keep the user's status bar.
style_session() {
  tmux set-option -t "=$1:" default-shell "$(tree_shell)" &&
  tmux set-option -t "=$1:" status-position top &&
  tmux set-option -t "=$1:" status-justify left &&
  tmux set-option -t "=$1:" status-style "fg=$UI_TEXT_T,bg=$UI_BAR_T" &&
  tmux set-option -t "=$1:" message-style "fg=$UI_TEXT_T,bg=$UI_TAB_T" &&
  style_chrome "$1" &&
  # When a tree's last program exits, switch to the most recent session instead of
  # leaving tmux. Session-scoped, so the global setting is untouched.
  tmux set-option -t "=$1:" detach-on-destroy off
}

style_tab() {
  local target=$1 slot=$2 role='' index=0 type
  if [ -n "$slot" ]; then
    while read -r type; do
      index=$((index + 1))
      [ "$index" != "$slot" ] || { role=$type; break; }
    done <<EOF
$(configured_windows)
EOF
  fi
  chrome_formats
  tmux set-option -w -t "$target" @st_slot "$slot" &&
  tmux set-option -w -t "$target" @st_tab_label "$role" &&
  tmux set-option -w -t "$target" window-status-separator '' &&
  tmux set-option -w -t "$target" window-status-format "$CHROME_TAB" &&
  tmux set-option -w -t "$target" window-status-current-format "$CHROME_TAB_CURRENT" &&
  tmux set-option -w -t "$target" window-status-current-style default &&
  style_panes "$target"
}

# Default-colour cells in Codex and shells share the workspace surface. Programs
# retain explicit colours; native mode leaves their terminal defaults alone.
style_panes() {
  local target=$1 background=default surface='fg=default,bg=default'
  if [ "${ST_PROGRAM_THEME:-workspace}" = workspace ]; then
    background=$UI_PANEL_T
    surface="fg=$UI_TEXT_T,bg=$background"
  fi
  style_pane_border "$target" "$background"
  tmux set-option -w -t "$target" popup-style "fg=$UI_TEXT_T,bg=$UI_PANEL_T"
  tmux set-option -w -t "$target" popup-border-style "fg=$UI_BORDER_T,bg=$UI_PANEL_T"
  tmux set-option -w -t "$target" popup-border-lines rounded
  tmux set-option -w -t "$target" window-style "$surface"
  tmux set-option -w -t "$target" window-active-style "$surface"
  tmux set-option -w -t "$target" pane-scrollbars off 2>/dev/null || true
}

style_pane_border() {
  local target=$1 background=$2
  chrome_formats
  tmux set-option -w -t "$target" pane-border-status bottom \; \
    set-option -w -t "$target" pane-border-format "$CHROME_BOTTOM" \; \
    set-option -w -t "$target" pane-border-style "fg=$UI_BORDER_T,bg=$background" \; \
    set-option -w -t "$target" pane-active-border-style "fg=$UI_DIM_T,bg=$background"
}

# Older open sessions can still have full-height panes after a config reload.
cmd_refresh_pane_borders() {
  local win background=default
  [ "$ST_PROGRAM_THEME" != workspace ] || background=$UI_PANEL_T
  tmux list-windows -a -F '#{window_id} #{@st_layout} #{pane-border-status}' 2>/dev/null |
    awk -v current="$ST_LAYOUT_VERSION" 'NF == 3 && $2 != current && $3 == "off" && !seen[$1]++ { print $1 }' |
    while read -r win; do
      style_pane_border "$win" "$background" || return 1
    done
}
# Apply the shared chrome to this checkout's private dev server, including old
# named-process windows. Only status/options change; no programs are restarted.
cmd_dev_style() {
  [ -n "${ST_DEV_ROOT:-}" ] && [ "$ST_STATE" = "$ST_DEV_ROOT/.dev/state" ] || return 0
  local key expected sess name label path win slot agent_name mode
  key=$(identity_hash "$ST_DEV_ROOT")
  expected="/tmp/supertree-dev-$(id -u)/${key:0:16}.sock"
  [ "${ST_NEXT_TMUX_SOCKET:-}" = "$expected" ] || die 'refusing to style a different tmux server'
  tmux set-option -g status-position top
  tmux set-option -g status-style "fg=$UI_TEXT_T,bg=$UI_BAR_T"
  tmux set-option -g message-style "fg=$UI_TEXT_T,bg=$UI_TAB_T"
  tmux set-option -g status-right "#[fg=$UI_DIM_T]dev "
  # Prefix fields that may be empty so Bash's tab splitting keeps their columns.
  tmux list-sessions -F '#{session_name}'$'\t''x#{@supertree_label}'$'\t''x#{session_path}' 2>/dev/null |
    while IFS=$'\t' read -r sess label path; do
      label=${label#x}
      path=${path#x}
      case $sess in st-next-*)
        label="$(basename "$(main_worktree "$path")")/$(tree_branch "$path")"
        tmux set-option -t "=$sess:" @supertree_label "$label";;
      esac
      [ -n "$label" ] || continue
      style_session "$sess"
      agent_name=$(tmux show-options -qv -t "=$sess:" @st_agent_window 2>/dev/null) || agent_name=''
      [ -n "$agent_name" ] || agent_name=$(harness_window)
      tmux list-windows -t "=$sess" -F '#{window_id}'$'\t''#{window_name}' |
        while IFS=$'\t' read -r win name; do
          if [ "$name" = "$agent_name" ]; then
            mode=terminal
            if tmux list-panes -t "$win" -F '#{@st_next_process}' | grep -q '^host_agent_'; then mode=paired; fi
            tmux set-option -w -t "$win" @st_agent_mode "$mode"
          fi
          slot=$(configured_windows | while read -r key; do printf '%s\n' "$(window_name "$key")"; done | grep -nxF -- "$name" | cut -d: -f1) || slot=''
          style_tab "$win" "$slot"
        done
    done
}

cmd_split() {
  local pane self orientation=${1:---horizontal} split_flag
  [ $# -le 1 ] || die "usage: st split [--horizontal|--vertical]"
  case $orientation in
    --horizontal) split_flag=-h;;
    --vertical) split_flag=-v;;
    *) die "usage: st split [--horizontal|--vertical]";;
  esac
  self=$(st_self)
  pane=${TMUX_PANE:-$(tmux display-message -p '#{pane_id}')}
  # Only redirect a sidebar split to a program pane. Keep the focused pane
  # when there are already several program panes in the window.
  if [ "$(tmux display-message -p -t "$pane" '#{@st_sidebar}')" = 1 ]; then
    pane=$(tmux list-panes -t "$pane" -f '#{!=:#{@st_sidebar},1}' -F '#{pane_id}' | tail -1)
  fi
  [ -n "$pane" ] || die "no program pane to split"
  local sess tty
  sess=$(tmux display-message -p -t "$pane" '#S')
  is_tree_session "$sess" || { ui_toast "not a supertree session"; return 0; }
  if command -v fzf >/dev/null 2>&1; then
    tty=$(tmux display-message -p -t "$pane" '#{client_tty}')
    if [ -n "$tty" ] && { [ -n "$(split_agents "$pane")" ] || [ -n "$(split_trees "$sess")" ]; }; then
      tmux display-popup -c "$tty" -E -w 64 -h 16 -T ' Split ' "${UI_POPUP[@]}" \
        "$(printf '%s _split-pick %q %q' "$(tmux_cmd_word "$self")" "$pane" "$split_flag")"
      return 0
    fi
  fi
  split_local "$pane" "$split_flag"
}

split_agents() {
  local win agent bin
  win=$(tmux display-message -p -t "$1" '#W')
  for agent in codex claude openrouter; do
    # Copy already starts the configured harness in the agent tab.
    if [ "$win" = "$ST_HARNESS" ] && [ "$agent" = "$ST_HARNESS" ]; then continue; fi
    bin=$(ST_HARNESS=$agent harness_bin)
    command -v "$bin" >/dev/null 2>&1 || continue
    printf 'Start %s\t+agent:%s\n' "$(ST_HARNESS=$agent harness_label)" "$agent"
  done
  case $ST_HARNESS in codex|claude|openrouter|"$win") return 0;; esac
  printf 'Start %s\t+agent:configured\n' "$(harness_label)"
}

split_local() {
  local pane=$1 split_flag=$2 agent=${3:-} sess win dir self tab
  local cmd=()
  self=$(st_self)
  sess=$(tmux display-message -p -t "$pane" '#S')
  session_environment "$sess"
  dir=$(tmux display-message -p -t "$pane" '#{pane_current_path}')
  if [ -z "$agent" ]; then
    win=$(tmux display-message -p -t "$pane" '#W')
    case $win in
      "$(harness_window)") agent=$ST_HARNESS;;
      nvim) cmd=("$self" _run nvim);;
      shell) ;;
      *) tab=$(tab_command "$win" 2>/dev/null || true)
         [ -z "$tab" ] || cmd=("$self" _run /bin/sh -c "$tab");;
    esac
  fi
  # Always start fresh. Two panes continuing one conversation would collide.
  case $agent in
    '') ;;
    codex) cmd=("$self" _run codex --no-daemon);;
    claude|openrouter) cmd=("$self" _run "$(ST_HARNESS=$agent harness_bin)");;
    *) cmd=("$self" _run /bin/sh -c "$ST_HARNESS_COMMAND");;
  esac
  if declare -F sidebar_poll_start >/dev/null; then sidebar_poll_start; fi
  # Pin the sidebar first so the split halves the program pane evenly.
  if declare -F sidebar_fit >/dev/null; then sidebar_fit "$sess"; fi
  tmux split-window "$split_flag" -t "$pane" -c "$dir" ${cmd[@]+"${cmd[@]}"}
}

# Labels come from the session option, so listing open trees needs no git calls.
split_trees() {
  local cur=$1 sessions sess
  sessions=$(tmux list-sessions -F '#S' 2>/dev/null) || return 0
  while IFS= read -r sess; do
    [ -n "$sess" ] && [ "$sess" != "$cur" ] && is_tree_session "$sess" || continue
    printf '%s\t%s\n' "$(tmux show-options -qv -t "=$sess:" @supertree_label)" "$sess"
  done <<EOF
$sessions
EOF
}

# First program pane of each tab, skipping panes already moved between trees.
split_tabs() {
  local windows win name pane
  windows=$(tmux list-windows -t "=$1" -F '#{window_id}'$'\t''#W' 2>/dev/null) || return 0
  while IFS=$'\t' read -r win name; do
    [ -n "$win" ] || continue
    pane=$(tmux list-panes -t "$win" -F '#{pane_id}' \
      -f '#{&&:#{!=:#{@st_sidebar},1},#{&&:#{==:#{@st_lent_pane},},#{==:#{@st_home_pane},}}}' 2>/dev/null) || pane=''
    pane=${pane%%$'\n'*}
    [ -z "$pane" ] || printf '%s\t%s\n' "$name" "$pane"
  done <<EOF
$windows
EOF
}

split_fzf() { # prompt
  ui_fzf --delimiter=$'\t' --with-nth=1 --reverse --no-sort --height=100% \
    --prompt="$1 › " --header="$(ui_hints ⏎ pick esc '')" --header-first --bind='esc:abort'
}

cmd_split_pick() {
  local pane=${1:-} flag=${2:-} sess choice target label tabs
  [ -n "$pane" ] && [ -n "$flag" ] || die "usage: st _split-pick <pane> <-h|-v>"
  sess=$(tmux display-message -p -t "$pane" '#S') || return 0
  choice=$({
    printf 'this tab (another copy)\t+copy\n'
    split_agents "$pane"
    split_trees "$sess"
  } | split_fzf 'Split with') || return 0
  target=${choice##*$'\t'}
  case $target in
    +copy) split_local "$pane" "$flag"; return;;
    +agent:codex|+agent:claude|+agent:openrouter) split_local "$pane" "$flag" "${target#+agent:}"; return;;
    +agent:configured) split_local "$pane" "$flag" "$ST_HARNESS"; return;;
  esac
  label=${choice%%$'\t'*}
  tabs=$(split_tabs "$target")
  [ -n "$tabs" ] || { ui_toast "$label has no tab left to show"; return 0; }
  choice=$(printf '%s\n' "$tabs" | split_fzf "$label") || return 0
  if declare -F sidebar_fit >/dev/null; then sidebar_fit "$sess"; fi
  borrow_pane "$pane" "$flag" "$target" "${choice%%$'\t'*}" "${choice##*$'\t'}" &&
    tmux select-pane -t "${choice##*$'\t'}"
}

# The other tree's pane moves here; it keeps a holder pane in its place until it goes back.
borrow_pane() { # anchor flag home-session tab-name pane
  local anchor=$1 flag=$2 home=$3 name=$4 src=$5 holder label
  label=$(tmux show-options -qv -t "=$(tmux display-message -p -t "$anchor" '#S'):" @supertree_label 2>/dev/null) || label=''
  holder=$(tmux split-window -d "$flag" -t "$anchor" -P -F '#{pane_id}' \
    "$(st_self)" _split-holder "$src" "$label") || return 1
  tmux set-option -p -t "$holder" @st_lent_pane "$src"
  tmux set-option -p -t "$src" @st_home_pane "$holder" \; \
    set-option -p -t "$src" @st_home_session "$home" \; \
    set-option -p -t "$src" @st_home_window "$name"
  tmux swap-pane -d -s "$src" -t "$holder" && return 0
  tmux kill-pane -t "$holder" 2>/dev/null || true
  tmux set-option -pu -t "$src" @st_home_pane \; set-option -pu -t "$src" @st_home_session \; \
    set-option -pu -t "$src" @st_home_window 2>/dev/null || true
  return 1
}

# Accepts either side: the moved pane or the holder left in its tree.
cmd_split_return() {
  local pane=${1:-} src holder home name
  [ -n "$pane" ] || return 0
  src=$(tmux show-options -pqv -t "$pane" @st_lent_pane 2>/dev/null) || src=''
  [ -n "$src" ] || src=$pane
  holder=$(tmux show-options -pqv -t "$src" @st_home_pane 2>/dev/null) || holder=''
  [ -n "$holder" ] || return 0
  home=$(tmux show-options -pqv -t "$src" @st_home_session 2>/dev/null) || home=''
  name=$(tmux show-options -pqv -t "$src" @st_home_window 2>/dev/null) || name=''
  tmux set-option -pu -t "$src" @st_home_pane \; set-option -pu -t "$src" @st_home_session \; \
    set-option -pu -t "$src" @st_home_window 2>/dev/null || true
  if tmux swap-pane -d -s "$src" -t "$holder" 2>/dev/null; then
    tmux kill-pane -t "$holder" 2>/dev/null || true
    return 0
  fi
  # The holder was closed by hand: give the program its own tab back in its tree.
  [ -n "$home" ] && tmux has-session -t "=$home" 2>/dev/null || return 0
  tmux break-pane -d -s "$src" -t "=$home:" -n "${name:-shell}" 2>/dev/null || true
}

# Runs in the holder pane, inside the tree that lent its program out.
cmd_split_holder() {
  local src=${1:-} label=${2:-another tree} rc
  [ -n "$src" ] || return 0
  set +e
  printf '\n  on view beside %s\n\n  ⏎ bring it back\n' "$label"
  # tmux 3.6 display-message succeeds for a dead pane id; list-panes fails for it.
  # Once the program is gone this pane exits too, so the tree can rebuild the tab.
  while tmux list-panes -t "$src" -F '' >/dev/null 2>&1; do
    read -r -t 2 _; rc=$?
    if [ "$rc" = 0 ]; then cmd_split_return "$src"; return 0; fi
    [ "$rc" -gt 128 ] || sleep 2
  done
}

# Before a tree closes, its lent programs and any borrowed from other trees go home.
return_lent_panes() {
  local panes pane
  panes=$(tmux list-panes -s -t "=$1" -F '#{pane_id}' \
    -f '#{||:#{@st_home_pane},#{@st_lent_pane}}' 2>/dev/null) || return 0
  for pane in $panes; do cmd_split_return "$pane"; done
}

build_session() {
  local sess=$1 dir=$2 windows type first_name='' initial=1 branch main label signature live tab=$'\t'
  signature=$(layout_signature)
  # A current Supertree session already has its label, windows, and sidebar.
  # Switching to it should not inspect the Git checkout again.
  live=$(tmux display-message -p -t "=$sess:" \
    "#{session_name}$tab#{@st_layout}$tab#{@st_config}$tab#{@st_environment}" 2>/dev/null) || live=''
  case $live in
    "$sess$tab$ST_LAYOUT_VERSION$tab$signature$tab"*)
      session_environment "$sess" "${live##*"$tab"}"
      return 0;;
  esac
  branch=$(tree_branch "$dir")
  main=$(main_worktree "$dir") || main=''
  label="$(basename "$main")/${branch:-(detached)}"
  [ -z "$main" ] || adopt_hashed_session "$(repo_key "$main")" "${branch:-(detached)}" "$sess"
  if tmux has-session -t "=$sess" 2>/dev/null; then
    session_environment "$sess"
    tmux set-option -t "=$sess:" @supertree_label "$label"
    # Bump ST_LAYOUT_VERSION when the look changes so open sessions restyle on the next switch.
    # "=name:" not "=name": tmux 3.6 rejects "=name" as a set/show-options target.
    if [ "$(tmux show-options -qv -t "=$sess:" @st_layout)" != "$ST_LAYOUT_VERSION" ] ||
       [ "$(tmux show-options -qv -t "=$sess:" @st_config)" != "$signature" ]; then
      upgrade_session "$sess" "$dir"
    fi
    return 0
  fi
  windows=$(configured_windows)
  while read -r type; do
    [ -n "$type" ] || continue
    [ -n "$first_name" ] || first_name=$(window_name "$type")
    if ! create_window "$sess" "$dir" "$type" "$initial"; then
      # A concurrent `st go` on the same tree created the session first.
      [ "$initial" = 1 ] && tmux has-session -t "=$sess" 2>/dev/null || return 1
      tmux set-option -t "=$sess:" @supertree_label "$label"
      return 0
    fi
    [ "$initial" != 1 ] || session_environment "$sess"
    if [ "$type" = agent ]; then
      tmux set-option -t "=$sess:" @st_agent_window "$(window_name agent)"
    fi
    initial=0
  done <<EOF
$windows
EOF
  style_session "$sess"
  if declare -F sidebar_session >/dev/null; then sidebar_session "$sess" "$dir"; fi
  tmux set-option -t "=$sess:" @st_layout "$ST_LAYOUT_VERSION"
  tmux set-option -t "=$sess:" @st_config "$signature"
  tmux set-option -t "=$sess:" @supertree_label "$label"
  tmux select-window -t "=$sess:$first_name"
}

# Sessions opened before tabs and sidebars get them in place, without restarting their programs.
upgrade_session() {
  local sess=$1 dir=$2 win name type slot desired created_agent=0
  session_environment "$sess"
  style_session "$sess"
  # The logical window type is still "vim" in user configs, but the program
  # and tab are Neovim. Rename an existing tab without restarting its editor.
  if tmux list-windows -t "=$sess" -F '#W' | grep -qxF vim &&
     ! tmux list-windows -t "=$sess" -F '#W' | grep -qxF nvim; then
    tmux rename-window -t "=$sess:vim" nvim
  fi
  tmux list-windows -t "=$sess" -F '#{window_id} #{window_name}' | while read -r win name; do
    slot=''
    local index=0
    while read -r type; do
      index=$((index + 1))
      if [ "$(window_name "$type")" = "$name" ]; then slot=$index; break; fi
    done <<EOF
$(configured_windows)
EOF
    style_tab "$win" "$slot"
  done
  # A session can predate the current window layout or harness choice. Add only
  # missing configured windows so running programs and extra user tabs survive.
  while read -r type; do
    [ -n "$type" ] || continue
    desired=$(window_name "$type")
    if ! tmux list-windows -t "=$sess" -F '#W' | grep -qxF -- "$desired"; then
      create_window "$sess" "$dir" "$type" 0
      [ "$type" != agent ] || created_agent=1
    fi
    if [ "$type" = agent ]; then
      tmux set-option -t "=$sess:" @st_agent_window "$desired"
    fi
  done <<EOF
$(configured_windows)
EOF
  if declare -F sidebar_session >/dev/null; then sidebar_session "$sess" "$dir"; fi
  tmux set-option -t "=$sess:" @st_layout "$ST_LAYOUT_VERSION"
  tmux set-option -t "=$sess:" @st_config "$(layout_signature)"
  if [ "$created_agent" = 1 ]; then tmux select-window -t "=$sess:$(harness_window)"; fi
}

rewrite_recent() {
  local sess=$1 put_first=$2 recent="$ST_STATE/recent" tmp="$ST_STATE/.recent.$$" line
  [ -d "$ST_STATE" ] || mkdir -p "$ST_STATE"
  {
    [ "$put_first" = 0 ] || printf '%s\n' "$sess"
    if [ -f "$recent" ]; then
      while IFS= read -r line || [ -n "$line" ]; do
        if [ "$line" != "$sess" ]; then printf '%s\n' "$line"; fi
      done < "$recent"
    fi
  } > "$tmp"
  mv "$tmp" "$recent"
}

remember_recent() { rewrite_recent "$1" 1; }

sort_recent() {
  local recent="$ST_STATE/recent"
  [ -f "$recent" ] || recent=/dev/null
  awk -F '\t' 'FILENAME == ARGV[1] { rank[$0] = ++n; next }
    { key = $3; print (key in rank ? rank[key] : 100000 + FNR) "\t" $0 }' \
    "$recent" - | sort -n -k1,1 | cut -f2-
}


current_session() {
  tmux display-message -p ${TMUX_PANE:+-t "$TMUX_PANE"} '#S' 2>/dev/null || true
}

remember_origin() {
  local tab=$'\t' info tty cur
  info=$(tmux display-message -p ${TMUX_PANE:+-t "$TMUX_PANE"} "#{client_tty}$tab#S" 2>/dev/null) || return 0
  tty=${info%%"$tab"*}
  cur=${info#*"$tab"}
  [ -n "$tty" ] && [ -n "$cur" ] && [ "$cur" != "$1" ] || return 0
  if home_is_open; then cur=$ST_HOME_SESSION; fi
  # Hops between trees keep home as their return point.
  ! is_tree_session "$cur" || return 0
  [ -d "$ST_STATE/origin" ] || mkdir -p "$ST_STATE/origin"
  printf '%s\n' "$cur" > "$ST_STATE/origin/${tty//\//-}"
}

evacuate_clients() {
  local sess=$1 ttys tty origin origin_file other
  return_lent_panes "$sess"
  ttys=$(tmux list-clients -t "=$sess" -F '#{client_tty}' 2>/dev/null) || return 0
  [ -n "$ttys" ] || return 0
  while read -r tty; do
    [ -n "$tty" ] || continue
    origin_file="$ST_STATE/origin/${tty//\//-}"
    origin=''
    IFS= read -r origin 2>/dev/null < "$origin_file" || true
    if [ -n "$origin" ] && [ "$origin" != "$sess" ] && tmux has-session -t "=$origin" 2>/dev/null; then
      tmux switch-client -c "$tty" -t "=$origin" 2>/dev/null && { rm -f "$origin_file"; continue; }
    fi
    # fall back to the most recently used other session
    other=$(tmux list-sessions -F '#{session_last_attached}|#{session_name}' 2>/dev/null |
      sort -rn | cut -d'|' -f2- | grep -vxF -- "$sess" | head -1) || other=""
    [ -n "$other" ] && tmux switch-client -c "$tty" -t "=$other" 2>/dev/null || true
  done <<EOF
$ttys
EOF
}

attach() {
  local sess=$1 prev
  remember_recent "$sess"
  if declare -F focus_content >/dev/null; then focus_content "$sess"; fi
  # The refresher only starts with a sidebar pane; restart it here in case it died.
  if declare -F sidebar_poll_start >/dev/null; then sidebar_poll_start; fi
  if [ -n "${TMUX:-}" ]; then
    prev=$(current_session)
    remember_origin "$sess"
    tmux switch-client -t "=$sess"
    if declare -F sidebar_fit >/dev/null; then sidebar_fit "$sess"; fi
    if declare -F sidebar_recenter >/dev/null; then sidebar_recenter "$sess" "$prev"; fi
  else
    tmux attach-session -t "=$sess"
  fi
}

known_sessions() {
  list_trees | cut -f4
}

subtree_sessions() {
  local repos repo branch path sess
  repos=$(main_checkouts)
  while IFS=$'\t' read -r repo branch path sess; do
    [ -n "$path" ] || continue
    case $'\n'"$repos"$'\n' in *$'\n'"$path"$'\n'*) continue;; esac
    printf '%s\n' "$sess"
  done
}

live_only() {
  local s
  while read -r s; do
    [ -n "$s" ] || continue
    if tmux has-session -t "=$s" 2>/dev/null; then printf '%s\n' "$s"; fi
  done
}

ensure_main_fallbacks() {
  local trees=$1 repos repo branch path subtree main main_row main_branch main_sess
  repos=$(main_checkouts)
  while IFS=$'\t' read -r repo branch path subtree; do
    [ -n "$path" ] || continue
    case $'\n'"$repos"$'\n' in *$'\n'"$path"$'\n'*) continue;; esac
    tmux has-session -t "=$subtree" 2>/dev/null || continue
    main_row=$(printf '%s\n' "$trees" | ST_MAINS=$repos awk -F '\t' -v repo="$repo" '
      BEGIN { n = split(ENVIRON["ST_MAINS"], m, "\n"); for (i = 1; i <= n; i++) is_main[m[i]] = 1 }
      $1 == repo && ($3 in is_main) { print $2 "\t" $3 "\t" $4; exit }')
    IFS=$'\t' read -r main_branch main main_sess <<< "$main_row"
    [ -n "$main_sess" ] || continue
    adopt_hashed_session "$repo" "$main_branch" "$main_sess"
    if ! tmux has-session -t "=$main_sess" 2>/dev/null; then
      tmux new-session -d -s "$main_sess" -c "$main" -n shell "$(shell_command)"
      session_environment "$main_sess"
      tmux set-option -t "=$main_sess:" @supertree_label "$(basename "$main")/$main_branch"
    fi
  done <<EOF
$trees
EOF
}

cmd_down() {
  local yes=0 target="" s live trees label current='' close_current=0
  while [ $# -gt 0 ]; do
    case $1 in
      -y|--yes) yes=1; shift;;
      --all) target=--all; shift;;
      --subtrees) target=--subtrees; shift;;
      *) target=$1; shift;;
    esac
  done

  trees=$(list_trees)
  if [ "$target" = --all ] || [ "$target" = --subtrees ]; then
    if [ "$target" = --all ]; then live=$(printf '%s\n' "$trees" | cut -f4 | live_only)
    else live=$(printf '%s\n' "$trees" | subtree_sessions | live_only); fi
    [ -n "$live" ] || { info "no matching tree sessions open"; return 0; }
    printf 'will close:\n' >&2
    while IFS= read -r s; do printf '  %s\n' "$(label_for_session "$s" "$trees")" >&2; done <<EOF
$live
EOF
    if [ "$yes" = 0 ]; then
      ui_ask 'unsaved editor buffers are lost. proceed?' n || die "aborted"
    fi
    [ "$target" != --subtrees ] || ensure_main_fallbacks "$trees"
    [ -z "${TMUX:-}" ] || current=$(current_session)
    # Killing our own session kills this process, so close it last.
    while IFS= read -r s; do
      evacuate_clients "$s"
      if [ "$s" = "$current" ]; then close_current=1; else tmux kill-session -t "=$s"; fi
    done <<EOF
$live
EOF
    ui_ok closed "selected tree sessions (worktrees kept)"
    [ "$close_current" = 0 ] || tmux kill-session -t "=$current"
    return 0
  fi

  local all
  all=$(printf '%s\n' "$trees" | cut -f4)

  if [ -n "$target" ]; then
    s=$(resolve_session "$target" "$trees") || ui_fail "no tree matching: $target" "st ls  ·  M-w"
  elif [ -n "${TMUX:-}" ]; then
    s=$(current_session)
  else
    die "usage: st down [branch|--all]  (no branch only works inside a tree session)"
  fi

  # guard: only ever kill sessions that belong to a known worktree
  case $'\n'"$all"$'\n' in
    *$'\n'"$s"$'\n'*) ;;
    *) die "this is not a supertree session; refusing to close it";;
  esac

  label=$(label_for_session "$s" "$trees")
  tmux has-session -t "=$s" 2>/dev/null || { info "$label already closed"; return 0; }
  evacuate_clients "$s"
  tmux kill-session -t "=$s"
  ui_ok closed "$label (worktree kept — 'st resume' brings it back)"
}

cmd_toggle() {
  local pane cur windows first='' second='' first_name target
  pane=${TMUX_PANE:-}
  if [ -n "$pane" ]; then
    cur=$(tmux display-message -p -t "$pane" '#W')
  else
    cur=$(tmux display-message -p '#W')
  fi
  windows=$(configured_windows)
  { read -r first || true; read -r second || true; } <<EOF
$windows
EOF
  [ -n "$second" ] || { ui_toast "toggle needs at least two configured windows"; return 0; }
  first_name=$(window_name "$first")
  if [ "$cur" = "$first_name" ]; then target=$second; else target=$first; fi
  select_window_type "$target" "$windows"
}

select_window_type() {
  local type=$1 windows=${2:-} pane sess=${3:-} name dir
  window_enabled "$type" "$windows" || { ui_toast "$type window is not enabled in ST_WINDOWS"; return 0; }
  pane=${TMUX_PANE:-}
  [ -n "$sess" ] || sess=$(current_session)
  # Home has one shell tab even if trees use agent/editor tabs. Selecting its
  # shell must also move keyboard focus out of the sidebar.
  if [ "$sess" = "$ST_HOME_SESSION" ] && home_is_open; then
    [ "$type" = shell ] || { ui_toast "home has only a shell window"; return 0; }
    tmux select-window -t "=$sess:shell"
    if declare -F focus_content >/dev/null; then focus_content "$sess"; fi
    return 0
  fi
  is_tree_session "$sess" || { ui_toast "not a supertree session"; return 0; }
  session_environment "$sess"
  name=$(window_name "$type")
  if tmux select-window -t "=$sess:$name" 2>/dev/null; then
    if declare -F focus_content >/dev/null; then focus_content "$sess"; fi
    return 0
  fi
  dir=$(tmux display-message -p -t "${pane:-$sess}" '#{pane_current_path}')
  create_window "$sess" "$dir" "$type" 0
  tmux select-window -t "=$sess:$name"
  if declare -F focus_content >/dev/null; then focus_content "$sess"; fi
}

# Use a live slot only if it still names the configured window. A reordered
# config, an old session or a missing window uses the normal selection path.
select_live_slot() {
  local sess=$1 slot=$2 name=$3 tab=$'\t' panes target side pane
  panes=$(tmux list-panes -s -t "=$sess" -F \
    "#{session_name}$tab#{window_id}$tab#{@st_slot}$tab#{window_name}$tab#{?@supertree_label,1,0}$tab#{pane_active}$tab#{?@st_sidebar,1,0}$tab#{pane_id}" 2>/dev/null) || return 1
  IFS=$'\t' read -r target side pane < <(
    printf '%s\n' "$panes" | awk -F '\t' -v sess="$sess" -v slot="$slot" -v name="$name" '
      NF == 8 && $1 == sess && $2 ~ /^@[0-9]+$/ && $3 == slot && $4 == name && $5 == 1 && $6 == 1 && $8 ~ /^%[0-9]+$/ {
        print $2 "\t" $7 "\t" $8; exit
      }'
  ) || return 1
  session_environment "$sess" || return 1
  tmux select-window -t "=$sess:$target" 2>/dev/null || return 1
  [ "$side" != 1 ] || tmux select-pane -t "$pane" -R
}

cmd_window() {
  local slot=${1:-} windows type='' line i=0 sess
  case $slot in ''|*[!0-9]*|0) die "usage: st window <positive slot>";; esac
  sess=$(current_session)
  if [ "$sess" = "$ST_HOME_SESSION" ] && home_is_open; then
    [ "$slot" = 1 ] || { ui_toast "home has only one window"; return 0; }
    select_window_type shell shell
    return
  fi
  windows=$(configured_windows)
  while IFS= read -r line; do
    i=$((i + 1))
    [ "$i" -eq "$slot" ] || continue
    type=$line
    break
  done <<EOF
$windows
EOF
  [ -n "$type" ] || { ui_toast "no window configured for slot $slot"; return 0; }
  if [ "$sess" != "$ST_HOME_SESSION" ] && select_live_slot "$sess" "$slot" "$(window_name "$type")"; then return 0; fi
  select_window_type "$type" "$windows" "$sess"
}

# Only the first eligible recent entry can take this shortcut. A closed or
# stale entry needs discovery before we can consider a later live session.
live_recent_tree() {
  local current=${1:-} wanted='' sess dir label details main branch root tab=$'\t'
  [ -s "$ST_STATE/recent" ] && [ -s "$ST_REPOS" ] || return 1
  while IFS= read -r sess || [ -n "$sess" ]; do
    [ -n "$sess" ] && [ "$sess" != "$current" ] || continue
    wanted=$sess
    break
  done < "$ST_STATE/recent"
  [ -n "$wanted" ] && [ "$wanted" != "$ST_HOME_SESSION" ] || return 1
  IFS=$tab read -r sess dir label < <(
    tmux list-sessions -F "#{session_name}$tab#{@st_tree_dir}$tab#{@supertree_label}" 2>/dev/null |
      ST_WANTED="$wanted" awk -F '\t' '$1 == ENVIRON["ST_WANTED"] && NF == 3 && $2 != "" && $3 != "" { print }'
  ) || return 1
  # A session can outlive a move, branch switch or unregistered repository.
  # Check just this checkout. Unusual layouts fall back to normal discovery.
  [ -e "$dir/.git" ] || return 1
  details=$(git -C "$dir" rev-parse --path-format=absolute --git-common-dir --abbrev-ref HEAD 2>/dev/null) || return 1
  main=${details%$'\n'*}; main=${main%/.git}
  branch=${details##*$'\n'}
  [ "$branch" != HEAD ] && [ "$label" = "${main##*/}/$branch" ] || return 1
  # Collision suffixes and legacy hashed names need the full identity map.
  [ "$sess" = "${main##*/}/${branch//[.:#]/_}" ] || return 1
  grep -Fxq -- "$main" "$ST_REPOS" || return 1
  if [ "$dir" != "$main" ]; then
    root=$(cd "$ST_WORKTREE_ROOT" 2>/dev/null && pwd -P) || return 1
    case $dir in "$root"/*) ;; *) return 1;; esac
  fi
  printf '%s\t%s\n' "$sess" "$dir"
}

cmd_last() {
  local current trees sess path
  [ -n "${TMUX:-}" ] || die "st last only works inside tmux"
  [ -f "$ST_STATE/recent" ] || { ui_toast "no other tree opened yet"; return 0; }
  current=$(current_session)
  if IFS=$'\t' read -r sess path < <(live_recent_tree "$current"); then
    if is_tree_session "$current"; then remember_recent "$current"; fi
    build_session "$sess" "$path"
    attach "$sess"
    return 0
  fi
  trees=$(list_trees)
  # Record the current tree so the next M-Tab comes straight back.
  if session_path "$current" "$trees" >/dev/null; then
    remember_recent "$current"
  fi
  while IFS= read -r sess; do
    [ -n "$sess" ] && [ "$sess" != "$current" ] || continue
    path=$(session_path "$sess" "$trees") || continue
    build_session "$sess" "$path"
    attach "$sess"
    return 0
  done < "$ST_STATE/recent"
  ui_toast "no other tree opened yet"
}

cmd_agent() {
  select_window_type agent
}

cmd_leave() {
  local tty=${1:-} origin_file
  [ -n "${TMUX:-}" ] || die "st leave only works inside tmux"
  [ -n "$tty" ] || tty=$(tmux display-message -p '#{client_tty}')
  origin_file="$ST_STATE/origin/${tty//\//-}"
  rm -f "$origin_file"
  tmux detach-client -t "$tty"
}

st_register_command 'down' cmd_down 'close sessions; keep worktrees' 'down [branch|--subtrees|--all]'
st_register_command 'home' cmd_home 'open the Supertree home shell'
st_register_command '_dev-style' cmd_dev_style ''
st_register_command '_refresh-pane-borders' cmd_refresh_pane_borders ''
st_register_command 'toggle' cmd_toggle ''
st_register_command 'window' cmd_window ''
st_register_command 'last' cmd_last 'switch to the previous tree'
st_register_command 'agent' cmd_agent ''
st_register_command 'split' cmd_split 'copy this tab, start an agent or show another tree' 'split [--horizontal|--vertical]'
st_register_command 'leave' cmd_leave ''
st_register_command '_split-pick' cmd_split_pick ''
st_register_command '_split-return' cmd_split_return ''
st_register_command '_split-holder' cmd_split_holder ''
st_register_command '_sessions' known_sessions ''
