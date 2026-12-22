# shellcheck shell=bash
# supertree sidebar module

ST_SIDEBAR=${ST_SIDEBAR:-1}
ST_SIDEBAR_WIDTH=${ST_SIDEBAR_WIDTH:-24}
ST_SIDEBAR_DIR="$ST_STATE/sidebar"

sidebar_enabled() {
  [ "$ST_SIDEBAR" != 0 ] || return 1
  [ "$(tmux show-options -gqv @st_sidebar_off 2>/dev/null)" != 1 ]
}

window_sidebar() {
  tmux list-panes ${1:+-t "$1"} -F '#{pane_id} #{@st_sidebar}' 2>/dev/null |
    awk '$2 == 1 { print $1; exit }'
}

add_sidebar() {
  local window=$1 dir=$2 pane lock holder
  sidebar_enabled || return 0
  # M-B, the new-window hook and the refresher can all add at once; one per window at a time.
  lock="$ST_SIDEBAR_DIR/.add-${window#@}"
  mkdir -p "$ST_SIDEBAR_DIR"
  if ! mkdir "$lock" 2>/dev/null; then
    holder=$(cat "$lock/pid" 2>/dev/null) || holder=''
    [ -n "$holder" ] && kill -0 "$holder" 2>/dev/null && return 0
    rm -rf "$lock"; mkdir "$lock" 2>/dev/null || return 0
  fi
  printf '%s\n' "$$" > "$lock/pid"
  if [ -z "$(window_sidebar "$window")" ]; then
    pane=$(tmux split-window -f -hb -d -l "$ST_SIDEBAR_WIDTH" -t "$window" -c "$dir" \
      -P -F '#{pane_id}' "$(st_self)" _sidebar) &&
      tmux set-option -p -t "$pane" @st_sidebar 1 \; set-option -p -t "$pane" @st_sidebar_code "$(st_code_id)"
  fi
  rm -rf "$lock"
}

# A release swaps bin/st; a source install edits the modules beside it. Either changes this.
st_code_id() {
  local self
  self=$(st_self)
  { readlink "$self" || true; cat "$self" "$st_lib_dir"/*.sh; } 2>/dev/null | cksum
}

# The release directory catches atomic upgrades and the module directory catches
# removals. The periodic full check also catches preserved/backdated mtimes.
sidebar_code_changed() {
  local marker=$1 self=$2 path
  for path in "$self" "${self%/*}" "$st_bin_dir" "$st_lib_dir" "$st_lib_dir"/*.sh; do
    [[ "$path" -nt "$marker" ]] && return 0
  done
  return 1
}

sidebar_panes_exist() {
  tmux list-panes -a -F '#{@st_sidebar}' 2>/dev/null | grep -qx 1
}

# Sessions start detached at 80 columns; tmux scales panes up on attach, so pin the width back.
sidebar_fit() {
  local scope=(-a)
  [ -z "${1:-}" ] || scope=(-s -t "=$1")
  tmux list-panes "${scope[@]}" -F '#{pane_id} #{@st_sidebar} #{pane_width}' 2>/dev/null |
    awk -v w="$ST_SIDEBAR_WIDTH" '$2 == 1 && $3 != w { print $1 }' |
    while read -r pane; do tmux resize-pane -t "$pane" -x "$ST_SIDEBAR_WIDTH" 2>/dev/null || true; done
}

# Tab-delimited, with the agent columns first. Keep arbitrary titles, options
# and paths on one line so they cannot shift IDs into maintenance commands.
sidebar_pane_format() {
  local IFS=$'\t' format
  local fields=('#{window_id}' '#{@st_sidebar_code}' '#{pane_width}' '#{@st_tree_dir}'
                '#{session_attached}' '#{window_active}' '#{@st_next_process}' '#{@st_bar_info}'
                '#{pane_current_path}' '#{@st_sidebar_off}' '#{window_zoomed_flag}' '#{pane_active}')
  format="$(agent_pane_format)$IFS${fields[*]}"
  local start='#{' safe=$'#{s|[\001-\037\177]| |:'
  printf '%s' "${format//$start/$safe}"
}

# Use one snapshot for stale sidebars, duplicates, sizing, empty windows,
# active clients and visible bars. Emit jobs separately from tmux mutations.
sidebar_plan() {
  awk -F '\t' -v code="$1" -v width="$ST_SIDEBAR_WIDTH" -v restore="$ST_SIDEBAR" '
    BEGIN { OFS="\037" }
    $3 !~ /^%[0-9]+$/ || $10 !~ /^@[0-9]+$/ || NF != 21 { next }
    {
      s=$1; p=$3; w=$10
      if (!seen[s]++) print "session",s
      if ($16 != "") procs[s]++
      panes[w]++; session[w]=s
      if ($13 != "" || $7 == 1) {
        managed=1
        if ($14 > 0) attached=1
      }
      if ($19 != 1) tree[w]=$13
      if ($7 == 1) {
        print "side",p,($14 > 0)
        if (side[w]++) { print "extra",p; next }
        if ($11 != code) print "stale",p
        if ($12 != width) print "fit",p
      } else if ($13 != "" && $14 > 0 && $15 == 1 && (!$20 || $21 == 1)) {
        dir=$18
        if (!(dir in dirs)) order[++n]=dir
        dirs[dir]=dirs[dir] " " p; owner[p]=s; previous[p]=$17
      }
    }
    END {
      if (managed) print "managed"
      if (attached) print "attached"
      for (w in panes) {
        if (side[w] == panes[w]) print "empty",w,session[w]
        else if (!side[w] && restore != 0 && tree[w] != "") print "restore",w,tree[w]
      }
      for (i=1; i<=n; i++) {
        dir=order[i]; print "cwd",dir
        count=split(dirs[dir],ids," ")
        for (j=1; j<=count; j++) {
          p=ids[j]; print "bar",p,procs[owner[p]]+0,previous[p]
        }
      }
    }'
}

sidebar_maintain() {
  local kind=$1 target=$2 arg=$3 code=$4
  case $kind in
    stale)
      # A sidebar keeps the key bindings it started with across upgrades.
      tmux respawn-pane -k -t "$target" "$(st_self)" _sidebar 2>/dev/null &&
        tmux set-option -p -t "$target" @st_sidebar_code "$code" 2>/dev/null || true;;
    fit) tmux resize-pane -t "$target" -x "$ST_SIDEBAR_WIDTH" 2>/dev/null || true;;
    extra) tmux kill-pane -t "$target" 2>/dev/null || true;;
    restore) add_sidebar "$target" "$arg";;
    empty)
      # Count live: several windows of one tree can empty out in the same pass.
      [ "$(tmux display-message -p -t "$target" '#{session_windows}' 2>/dev/null)" != 1 ] || evacuate_clients "$arg"
      tmux kill-window -t "$target" 2>/dev/null || true;;
  esac
}

# Called once a session's windows exist; later windows get a sidebar from the hook.
sidebar_session() {
  local sess=$1 dir=$2 self win
  self=$(st_self)
  tmux set-option -t "=$sess:" @st_tree_dir "$dir"
  for win in $(tmux list-windows -t "=$sess" -F '#{window_id}'); do
    add_sidebar "$win" "$dir"
  done
  tmux set-hook -t "$sess" after-new-window "run-shell \"$(tmux_cmd_word "$self" dq) _sidebar-attach '#{window_id}'\""
}

# Keep the original discovery rows. Sidebar display rows omit the repository
# key, which distinguishes identically named checkouts. Do not cache status,
# main markers or recency here: each picker reads those afresh.
sidebar_cache_trees() {
  local tmp stamp
  if [ -z "$1" ]; then rm -f "$ST_SIDEBAR_DIR/trees-v1"; return; fi
  stamp=$(date +%s) || return 1
  tmp=$(mktemp "$ST_SIDEBAR_DIR/.trees.XXXXXX") || return 1
  printf '%s\t%s\n%s\n' "$stamp" "$ST_WORKTREE_ROOT" "$1" > "$tmp" &&
    mv "$tmp" "$ST_SIDEBAR_DIR/trees-v1" || rm -f "$tmp"
}

sidebar_snapshot() {
  picker_rows "$@" | awk -F '\t' '{
    n = split($1, word, " "); label = word[1]
    repo = label; sub(/\/.*/, "", repo)
    print repo "\t" substr(label, length(repo) + 2) "\t" word[n] "\t" $2 "\t" $3
  }'
}

sidebar_rows() {
  local sess cache="$ST_SIDEBAR_DIR/rows" tmp
  sess=$(current_session)
  # A brand-new tree is missing from the refresher's cache; without it the cursor
  # would start on the header instead of the current tree.
  if [ ! -f "$cache" ] || [ -e "$ST_SIDEBAR_DIR/stale" ] ||
     { [ "$sess" != "$ST_HOME_SESSION" ] &&
       ! awk -F '\t' -v s="$sess" '$5 == s { found = 1 } END { exit !found }' "$cache"; }; then
    mkdir -p "$ST_SIDEBAR_DIR"
    tmp=$(mktemp "$ST_SIDEBAR_DIR/.rows.XXXXXX")
    sidebar_snapshot > "$tmp" && mv "$tmp" "$cache"
  fi
  ui_colour_on
  awk -F '\t' -v cur="$sess" -v g_run="$G_RUN" -v g_in="$G_IN" -v g_done="$G_DONE" -v g_off="$G_OFF" \
    -v here="$UI_A$G_HERE$UI_R" -v c_run="$UI_RUN" -v c_in="$UI_IN" -v c_ok="$UI_OK" -v c_dim="$UI_DIM" \
    -v c_repo="$UI_REPO" -v bold="$UI_B" -v r="$UI_R" '
    !($1 in seen) { seen[$1] = 1; order[++n] = $1 }
    {
      if ($3 == "running") glyph = c_run g_run r
      else if ($3 == "input") glyph = c_in g_in r
      else if ($3 == "done") glyph = c_ok g_done r
      else glyph = c_dim g_off r
      name = $2
      mark = " "
      if ($5 == cur) { name = bold name r; mark = here }
      rows[$1] = rows[$1] mark glyph " " name "\t" $5 "\t" $4 "\t" ($5 == cur) "\n"
    }
    END {
      for (i = 1; i <= n; i++) {
        printf "%s%s%s\t#%s\t\n%s", c_repo, order[i], r, order[i], rows[order[i]]
      }
    }' "$cache"
}

# Removing a closed tree leaves the session list unchanged, so the refresher would
# keep showing it until its 30s tree reload. Drop it now and reload on the next tick.
sidebar_forget() {
  local sess=$1 cache="$ST_SIDEBAR_DIR/rows" tmp
  mkdir -p "$ST_SIDEBAR_DIR"
  : > "$ST_SIDEBAR_DIR/stale"
  rm -f "$ST_SIDEBAR_DIR/trees-v1"
  [ -f "$cache" ] || return 0
  tmp=$(mktemp "$ST_SIDEBAR_DIR/.rows.XXXXXX")
  awk -F '\t' -v s="$sess" '$5 != s' "$cache" > "$tmp" && mv "$tmp" "$cache"
  sidebar_poke
}

sidebar_poke() {
  local sock pane action active=${1:-} known=${2:-} attached snapshot prefix
  if [ "$#" = 0 ]; then
    # Out-of-cycle removal also needs fresh attachment information.
    snapshot=$(tmux list-panes -a -F '#{pane_id} #{session_attached}' 2>/dev/null) || return 0
    while read -r pane attached; do
      known+=" $pane "
      [ "${attached:-0}" -gt 0 ] && active+=" $pane "
    done <<< "$snapshot"
  fi
  action="reload:$(printf %q "$(st_self)") _sidebar-rows"
  for sock in "$ST_SIDEBAR_DIR"/*.sock; do
    [ -e "$sock" ] || continue
    pane=${sock##*/}; pane="%${pane%.sock}"
    case $known in
      *" $pane "*) ;;
      *) # A new sidebar may have started since the snapshot.
         tmux display-message -p -t "$pane" '' >/dev/null 2>&1 || rm -f "$sock"
         continue;;
    esac
    case $active in *" $pane "*) ;; *) continue;; esac
    prefix=''
    if [ "$#" -gt 2 ]; then
      case $3 in *" $pane "*) ;; *) prefix='rebind(load)+';; esac
    fi
    curl -s -m 1 --unix-socket "$sock" -X POST http://localhost -d "$prefix$action" >/dev/null 2>&1 || true
  done
}

# fzf runs this once after loading the rows. Rebinding the load event before
# a switch lets detached sidebars reload before choosing the current tree.
sidebar_position() {
  sidebar_rows | awk -F '\t' '$4 == 1 { row=NR } END { printf "pos(%d)+unbind(load)\n", row ? row : 1 }'
}

sidebar_recenter() {
  local sess pane sock action
  action="rebind(load)+reload:$(printf %q "$(st_self)") _sidebar-rows"
  for sess in "$@"; do
    tmux list-panes -s -t "=$sess" -F '#{pane_id} #{@st_sidebar} #{session_attached}' 2>/dev/null |
      awk '$2 == 1 && $3 > 0 { print $1 }' |
      while read -r pane; do
        sock="$ST_SIDEBAR_DIR/${pane#%}.sock"
        [ -S "$sock" ] || continue
        curl -s -m 1 --unix-socket "$sock" -X POST http://localhost -d "$action" >/dev/null 2>&1 || true
      done
  done
}

# Mirrors each agent's state onto its tab, so the tab shows it whichever pane is focused,
# and onto the session for the status line.
sidebar_tab_states() {
  local default_name sess status win glyph
  default_name=$(harness_window)
  printf '%s\n' "$1" | while IFS=$'\t' read -r _ _ status _ sess; do
    [ -n "$sess" ] && [ "$status" != closed ] || continue
    win=$(tmux show-options -qv -t "=$sess:" @st_agent_window 2>/dev/null) || win=''
    case $status in
      input) glyph="#[fg=$UI_IN_T]#[bold]$G_IN#[default]";;
      running) glyph="#[fg=$UI_RUN_T]$G_RUN#[default]";;
      *) glyph="#[fg=$UI_OK_T]$G_DONE#[default]";;
    esac
    # Put the optional agent window last so missing tabs cannot abort session updates.
    tmux set-option -q -t "=$sess:" @st_state_glyph "$glyph" \; \
      set-option -q -t "=$sess:" @st_tree_state "$status" \; \
      set-option -wq -t "=$sess:${win:-$default_name}" @st_tab_state "$status" 2>/dev/null || true
  done
}

# A tree that just started waiting gets one notice on each client looking at another tree.
status_notices() { # old-rows new-rows
  local label sess tty client_sess
  [ -n "$1" ] || return 0
  awk -F '\t' 'NR == FNR { was[$5] = $3; next }
    $3 == "input" && ($5 in was) && was[$5] != "input" { print $1 "/" $2 "\t" $5 }' \
    <(printf '%s\n' "$1") <(printf '%s\n' "$2") |
    while IFS=$'\t' read -r label sess; do
      desktop_notify "$label"
      tmux list-clients -F '#{client_tty}'$'\t''#{session_name}' 2>/dev/null |
        while IFS=$'\t' read -r tty client_sess; do
          [ "$client_sess" != "$sess" ] || continue
          tmux display-message -c "$tty" -d 5000 \
            "$G_IN ${label//#/##} needs you · ${ST_KEY_PICKER:-M-w}" 2>/dev/null || true
        done
    done
}

# Local desktop notice, once per transition even when no other tmux client is
# attached. Both backends receive the label as an argument, never as script code.
desktop_notify() { # tree label
  [ "${ST_NOTIFY:-0}" = 1 ] || return 0
  local message="$1 needs you"
  case $(uname -s) in
    Darwin)
      command -v osascript >/dev/null 2>&1 || return 0
      osascript -e 'on run argv' \
        -e 'display notification (item 1 of argv) with title "supertree"' \
        -e 'end run' "$message" >/dev/null 2>&1 || true;;
    *)
      command -v notify-send >/dev/null 2>&1 || return 0
      notify-send 'supertree' "$message" >/dev/null 2>&1 || true;;
  esac
}

# Opt-in (ST_STATUS_RIGHT=1): every tree's status line counts the trees waiting on you.
status_need_text() { # rows
  local need=0
  [ "${ST_STATUS_RIGHT:-0}" != 1 ] ||
    need=$(printf '%s\n' "$1" | awk -F '\t' '$3 == "input"' | wc -l | tr -d ' ')
  if [ "$need" = 0 ]; then tmux set-option -gqu @st_need_text 2>/dev/null || true; return 0; fi
  tmux set-option -gq @st_need_text "$G_IN $need need you · ${ST_KEY_PICKER:-M-w}" 2>/dev/null || true
}

tree_sessions_open() { # trees live-sessions
  awk -F '\t' 'NR == FNR { if ($4 != "") tree[$4] = 1; next } $0 in tree { found = 1 } END { exit !found }' \
    <(printf '%s\n' "$1") <(printf '%s\n' "$2")
}

# Also drives tab marks, the status line and notices, so it runs with the sidebar off too.
sidebar_poll_start() {
  local pid
  pid=$(cat "$ST_SIDEBAR_DIR/poll.lock/pid" 2>/dev/null) || pid=''
  if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
    # A detached, quiet refresher sleeps longer. Cut that short for the client
    # that is about to attach.
    : > "$ST_SIDEBAR_DIR/wake" 2>/dev/null || true
    return 0
  fi
  # run-shell -b detaches the refresher from this pane, so closing the pane leaves it running.
  tmux run-shell -b "$(tmux_cmd_word "$(st_self)") _sidebar-poll >/dev/null 2>&1"
}

# Sleep in short steps during a detached backoff so an attach can end it.
sidebar_poll_wait() { # seconds
  local left=$1
  while [ "$left" -gt 2 ]; do
    if [ -e "$ST_SIDEBAR_DIR/wake" ]; then rm -f "$ST_SIDEBAR_DIR/wake"; return 0; fi
    sleep 2
    left=$((left - 2))
  done
  [ ! -e "$ST_SIDEBAR_DIR/wake" ] || rm -f "$ST_SIDEBAR_DIR/wake"
  sleep "$left"
}

# One refresher per tmux server. The tree list (git) is slow, so it reloads only
# when the session list changes or every 30s. Agent states refresh every 2s,
# slowing to at most 8s while no client is attached and no agent is active.
cmd_sidebar_poll() {
  local lock="$ST_SIDEBAR_DIR/poll.lock" pid trees='' live last_live='' idle=0 rows='' old='' tmp code
  local self format panes plan kind target arg rest active known last_active='' attached managed
  local last_panes='' monitoring=0 bars bar_key last_bars='' next_bars=0 next_code=0 next_trees=0 delay=2
  # Long-running: under st's errexit one failed step (a tmux race, an unreadable repo)
  # would end the refresher for good. A failed tick is retried on the next one instead.
  set +e
  mkdir -p "$ST_SIDEBAR_DIR"
  if ! mkdir "$lock" 2>/dev/null; then
    pid=$(cat "$lock/pid" 2>/dev/null) || pid=''
    [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null && return 0
    rm -rf "$lock"
    mkdir "$lock" 2>/dev/null || return 0
  fi
  printf '%s\n' "$$" > "$lock/pid"
  trap 'rm -rf "$lock"' EXIT
  self=$(st_self)
  format=$(sidebar_pane_format)
  code=$(st_code_id)
  next_code=$((SECONDS + 30))
  while :; do
    panes=$(tmux list-panes -a -F "$format" 2>/dev/null) || break
    if [ "$SECONDS" -ge "$next_code" ] || sidebar_code_changed "$lock/pid" "$self"; then
      # Release our lock before exec, which retains this PID.
      touch "$lock/pid"
      if [ "$(st_code_id)" != "$code" ]; then
        rm -rf "$lock"; trap - EXIT
        exec "$(st_self)" _sidebar-poll
      fi
      next_code=$((SECONDS + 30))
    fi
    live='' active='' known='' bars='' bar_key='' attached=0 managed=0
    plan=$(sidebar_plan "$code" <<< "$panes") || { sleep 2; continue; }
    while IFS=$'\037' read -r kind target arg rest; do
      case $kind in
        session) live+="$target"$'\n';;
        managed) managed=1;;
        attached) attached=1;;
        side) known+=" $target "; [ "$arg" != 1 ] || active+=" $target ";;
        cwd) bar_key+="$target"$'\n'; bars+="cwd"$'\037'"$target"$'\n';;
        bar) bar_key+="$target $arg"$'\n'; bars+="bar"$'\037'"$target"$'\037'"$arg"$'\037'"$rest"$'\n';;
        *) sidebar_maintain "$kind" "$target" "$arg" "$code";;
      esac
    done <<< "$plan"
    if [ "$live" != "$last_live" ] || [ "$SECONDS" -ge "$next_trees" ] || [ -e "$ST_SIDEBAR_DIR/stale" ]; then
      # A scan that was running when a tree was removed can publish that tree
      # after the removal cleared the snapshot. Drop it before unmasking.
      [ ! -e "$ST_SIDEBAR_DIR/stale" ] || rm -f "$ST_SIDEBAR_DIR/trees-v1"
      rm -f "$ST_SIDEBAR_DIR/stale"
      if trees=$(list_trees --live-sessions "$live"); then
        sidebar_cache_trees "$trees"
      else
        rm -f "$ST_SIDEBAR_DIR/trees-v1"
      fi
      last_panes=''
      last_live=$live
      next_trees=$((SECONDS + 30))
    fi
    # A running agent can prompt without changing any tmux field. Otherwise
    # the same panes and tree list produce the same rows.
    if [ "$panes" != "$last_panes" ] || [ "$monitoring" = 1 ]; then
      rows=$(sidebar_snapshot "$trees" "$panes") || { sleep 2; continue; }
      last_panes=$panes
      case $rows in
        *$'\t'running$'\t'*|*$'\t'input$'\t'*) monitoring=1;;
        *) monitoring=0;;
      esac
    fi
    if [ "$rows" != "$old" ]; then
      tmp=$(mktemp "$ST_SIDEBAR_DIR/.rows.XXXXXX")
      printf '%s\n' "$rows" > "$tmp"
      mv "$tmp" "$ST_SIDEBAR_DIR/rows"
      sidebar_poke "$active" "$known" "$last_active"
      sidebar_tab_states "$rows"
      status_notices "$old" "$rows"
      status_need_text "$rows"
      old=$rows
    elif [ "$active" != "$last_active" ] && [ -n "$active" ]; then
      # Detached sidebars missed updates even if the rows have since settled.
      sidebar_poke "$active" "$known" "$last_active"
    fi
    last_active=$active
    if [ "$bar_key" != "$last_bars" ] || [ "$SECONDS" -ge "$next_bars" ]; then
      chrome_refresh_bars "$bars"
      last_bars=$bar_key
      next_bars=$((SECONDS + 5))
    fi
    if [ "$managed" = 1 ] || tree_sessions_open "$trees" "$live"; then idle=0; else idle=$((idle + 1)); fi
    [ "$idle" -lt 3 ] || break
    # Keep prompt detection fast even without a client for desktop notices.
    if [ "$monitoring" = 1 ] || [ "$attached" = 1 ] || [ "$idle" -gt 0 ]; then delay=2
    elif [ "$delay" -lt 8 ]; then delay=$((delay * 2)); fi
    sidebar_poll_wait "$delay"
  done
  rm -rf "$lock"; trap - EXIT
  # Sidebars added while shutting down saw this refresher still alive and did not start one.
  if tmux list-sessions >/dev/null 2>&1 &&
     { sidebar_panes_exist || tree_sessions_open "$(list_trees)" "$(tmux list-sessions -F '#S' 2>/dev/null)"; }; then
    exec "$(st_self)" _sidebar-poll
  fi
}

cmd_sidebar() {
  local self sock
  local listen=()
  [ -n "${TMUX_PANE:-}" ] || die "st _sidebar runs inside a tmux pane"
  declare -F picker_rows >/dev/null || die "sidebar needs the picker module"
  # Long-running like the refresher: a failed row read should retry, not close the pane.
  set +e
  printf -v self %q "$(st_self)"
  mkdir -p "$ST_SIDEBAR_DIR"
  sock="$ST_SIDEBAR_DIR/${TMUX_PANE#%}.sock"
  # Unix socket paths are capped near 104 bytes; past that, skip live refresh (Ctrl-R still reloads).
  [ "${#sock}" -ge 100 ] || listen=(--listen="$sock")
  sidebar_poll_start
  # Restart after Ctrl-C so the pane never drops to an empty shell.
  while :; do
    rm -f "$sock"
    sidebar_rows |
      ui_fzf --ansi --multi --no-input --no-sort --reverse --info=hidden --no-scrollbar \
          --delimiter=$'\t' --with-nth=1 --track --id-nth=2 \
          ${listen[@]+"${listen[@]}"} --pointer='›' --gutter=' ' --ellipsis="$G_MORE" \
          --header="$(ui_hints n new m mark d remove)" \
          --bind="load:transform:$self _sidebar-position" \
          --bind='j:down,k:up,g:first,G:last,m:toggle+down' \
          --bind="n:execute-silent:$self _sidebar-open +new" \
          --bind="enter:execute-silent:$self _sidebar-open {2} {3}" \
          --bind="l:execute-silent:$self _sidebar-open {2} {3}" \
          --bind="double-click:execute-silent:$self _sidebar-open {2} {3}" \
          --bind="d:execute-silent($self _sidebar-rm {+3})+deselect-all" \
          --bind='esc:execute-silent(tmux select-pane -R),h:execute-silent(tmux select-pane -R),q:execute-silent(tmux select-pane -R)' \
          --bind="ctrl-r:reload:$self _sidebar-rows" \
          --bind="resize:execute-silent:$self _sidebar-heal" || sleep 1
  done
}

cmd_sidebar_open() {
  local sess=${1:-} dir=${2:-} tty
  case $sess in
    ''|'#'*) return 0;;
    +new)
      tty=$(tmux display-message -p -t "$TMUX_PANE" '#{client_tty}')
      tmux run-shell -b "$(tmux_cmd_word "$(st_self)") go --popup $(tmux_cmd_word "$tty")"
      return 0;;
  esac
  # Leave focus on the tab so coming back to this tree lands in the program, not the list.
  tmux select-pane -t "$TMUX_PANE" -R
  build_session "$sess" "$dir"
  attach "$sess"
}

# A popup, not this pane: the y/n prompt needs more than the sidebar's width, and
# removing the current tree kills this pane while the popup keeps running.
# Repo header rows have no path, so marking one adds nothing.
cmd_sidebar_rm() { # dir...
  local dir tty height
  local -a dirs=()
  for dir in "$@"; do [ -z "$dir" ] || dirs+=("$dir"); done
  [ "${#dirs[@]}" -gt 0 ] || return 0
  height=$((14 + ${#dirs[@]}))
  [ "$height" -le 30 ] || height=30
  tty=$(tmux display-message -p -t "$TMUX_PANE" '#{client_tty}')
  tmux display-popup -c "$tty" -E -w 64 -h "$height" -T ' Remove worktree ' "${UI_POPUP[@]}" \
    "$(st_self)" _sidebar-rm-run "${dirs[@]}"
}

cmd_sidebar_rm_run() {
  [ $# -le 1 ] || { pick_rm_many "$@"; return 0; }
  # die exits; a subshell keeps the popup open long enough to read why.
  ( remove_tree_at "${1:-}" ) && return 0
  printf 'press enter to close ' >&2
  read -r _ || true
}

cmd_sidebar_attach() {
  local win=${1:-} dir
  [ -n "$win" ] || return 0
  # st-next process windows (stp_*) must hold only managed panes for layout save/restore.
  case $(tmux display-message -p -t "$win" '#{window_name}' 2>/dev/null) in stp_*) return 0;; esac
  dir=$(tmux display-message -p -t "$win" '#{@st_tree_dir}' 2>/dev/null) || return 0
  [ -n "$dir" ] || dir=$(tmux display-message -p -t "$win" '#{pane_current_path}')
  # Windows opened with prefix c get the same tab and card look; they have no slot number.
  style_tab "$win" ''
  add_sidebar "$win" "$dir"
}

focus_content() {
  local active
  active=$(tmux display-message -p -t "=$1:" '#{pane_id} #{@st_sidebar}' 2>/dev/null) || return 0
  [ "${active#* }" = 1 ] || return 0
  tmux select-pane -t "${active%% *}" -R
}

cmd_tree_step() {
  local step=$1 cur rows next dir
  [ -n "${TMUX:-}" ] || die "st _tree-next only works inside tmux"
  [ -s "$ST_SIDEBAR_DIR/rows" ] || { mkdir -p "$ST_SIDEBAR_DIR"; sidebar_snapshot > "$ST_SIDEBAR_DIR/rows"; }
  cur=$(current_session)
  # The cache can lag a just-closed tree by a tick; only step to sessions that are live now.
  rows=$(tmux list-sessions -F '#S' 2>/dev/null | awk -F '\t' 'NR == FNR { live[$0] = 1; next }
    $3 != "closed" && ($5 in live) { print $5 "\t" $4 }' - "$ST_SIDEBAR_DIR/rows")
  next=$(printf '%s\n' "$rows" | awk -v cur="$cur" -v step="$step" '
    BEGIN { FS = "\t" }
    { s[NR] = $0; if ($1 == cur) at = NR }
    END { if (!NR) exit; if (!at) at = step > 0 ? 0 : 1; i = (at - 1 + step + NR) % NR + 1; print s[i] }')
  dir=${next#*$'\t'}; next=${next%%$'\t'*}
  [ -n "$next" ] && [ "$next" != "$cur" ] || return 0
  # Through build_session so an older session gets its tabs and sidebar on the way in.
  build_session "$next" "$dir"
  attach "$next"
}

cmd_tree_next() { cmd_tree_step 1; }
cmd_tree_prev() { cmd_tree_step -1; }

# Runs from the sidebar's own fzf on resize, so width and the refresher recover even if the refresher died.
cmd_sidebar_heal() {
  sidebar_poll_start
  [ "$(tmux display-message -p -t "$TMUX_PANE" '#{pane_width}')" = "$ST_SIDEBAR_WIDTH" ] ||
    tmux resize-pane -t "$TMUX_PANE" -x "$ST_SIDEBAR_WIDTH"
}

cmd_sidebar_focus() {
  local pane
  pane=$(window_sidebar '')
  [ -n "$pane" ] || { info "no sidebar in this window"; return 0; }
  tmux select-pane -t "$pane"
  sidebar_recenter "$(tmux display-message -p -t "$pane" '#S')"
}

cmd_sidebar_toggle() {
  local win dir pane
  [ "$ST_SIDEBAR" != 0 ] || { info "sidebar is disabled (ST_SIDEBAR=0)"; return 0; }
  if [ "$(tmux show-options -gqv @st_sidebar_off)" = 1 ]; then
    tmux set-option -gu @st_sidebar_off
    sidebar_poll_start
    tmux list-windows -a -F '#{window_id}'$'\t''#{@st_tree_dir}' | while IFS=$'\t' read -r win dir; do
      [ -z "$dir" ] || add_sidebar "$win" "$dir"
    done
    [ -z "$(window_sidebar '')" ] || cmd_sidebar_focus
    return 0
  fi
  tmux set-option -g @st_sidebar_off 1
  tmux list-panes -a -F '#{pane_id} #{@st_sidebar}' | awk '$2 == 1 { print $1 }' | while read -r pane; do
    tmux kill-pane -t "$pane"
  done
}

st_register_command '_sidebar' cmd_sidebar ''
st_register_command '_sidebar-rows' sidebar_rows ''
st_register_command '_sidebar-position' sidebar_position ''
st_register_command '_sidebar-poll' cmd_sidebar_poll ''
st_register_command '_sidebar-open' cmd_sidebar_open ''
st_register_command '_sidebar-attach' cmd_sidebar_attach ''
st_register_command '_sidebar-rm' cmd_sidebar_rm ''
st_register_command '_sidebar-rm-run' cmd_sidebar_rm_run ''
st_register_command '_sidebar-focus' cmd_sidebar_focus ''
st_register_command '_sidebar-heal' cmd_sidebar_heal ''
st_register_command '_tree-next' cmd_tree_next ''
st_register_command '_tree-prev' cmd_tree_prev ''
st_register_command '_sidebar-toggle' cmd_sidebar_toggle ''
