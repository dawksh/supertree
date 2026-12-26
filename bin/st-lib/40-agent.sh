# shellcheck shell=bash
# supertree agent module

harness_window() {
  case $ST_HARNESS in
    claude|codex|openrouter) printf '%s' "$ST_HARNESS";;
    *[!A-Za-z0-9_-]*|'') die "invalid ST_HARNESS: $ST_HARNESS";;
    *) [ -n "$ST_HARNESS_COMMAND" ] || die "unknown harness '$ST_HARNESS' (set ST_HARNESS_COMMAND)"
       printf '%s' "$ST_HARNESS";;
  esac
}

harness_bin() {
  case $ST_HARNESS in
    claude) printf 'claude';;
    codex) printf 'codex';;
    openrouter) printf 'opencode';;
    *) harness_window >/dev/null; printf '%s' "${ST_HARNESS_COMMAND%% *}";;
  esac
}

harness_label() {
  case $ST_HARNESS in
    claude) printf 'Claude Code';;
    codex) printf 'Codex';;
    openrouter) printf 'OpenRouter via OpenCode';;
    *) harness_window;;
  esac
}

# A tree's agent shown beside another tree leaves a holder pane naming it in @st_lent_pane.
agent_pane() {
  local sess=$1 name pane
  name=$(tmux show-options -qv -t "=$sess:" @st_agent_window 2>/dev/null) || name=""
  [ -n "$name" ] || name=$(harness_window)
  pane=$(tmux list-panes -t "=$sess:$name" -F '#{pane_id}'$'\t''#{@st_lent_pane}' \
    -f '#{&&:#{!=:#{@st_sidebar},1},#{==:#{@st_home_pane},}}' 2>/dev/null | head -1)
  [ -z "${pane#*$'\t'}" ] || pane=${pane#*$'\t'}
  printf '%s\n' "${pane%%$'\t'*}"
}

ST_PANE_MARKER='@@st-pane@@'

# Input: "$ST_PANE_MARKER <pane id without %>" lines, each followed by that pane's
# capture. Prints the ids of panes whose last 8 non-blank-trailing lines show a prompt.
panes_needing_input() {
  awk -v marker="$ST_PANE_MARKER" '
    function flush(  i, last, start) {
      if (pane == "") return
      last = n; while (last > 0 && line[last] == "") last--
      start = last - 7; if (start < 1) start = 1
      for (i = start; i <= last; i++)
        if (line[i] ~ /^[[:space:]]*(›|❯)([[:space:]]|$)|\[[yY]\/[nN]\][[:space:]]*$/) { print pane; break }
    }
    index($0, marker " ") == 1 { flush(); pane = "%" substr($0, length(marker) + 2); n = 0; next }
    { line[++n] = $0 }
    END { flush() }'
}

agent_needs_input() {
  local pane=$1 screen
  screen=$(tmux capture-pane -p -t "$pane" -S -12 2>/dev/null) || return 1
  [ -n "$(printf '%s %s\n%s\n' "$ST_PANE_MARKER" "${pane#%}" "$screen" | panes_needing_input)" ]
}

# Captures every listed pane in one tmux call. A pane that vanishes mid-call
# aborts the whole chain, so fall back to one capture per pane.
panes_waiting_for_input() {
  local panes=$1 pane screens
  local -a capture=()
  while IFS= read -r pane; do
    [ -n "$pane" ] || continue
    [ ${#capture[@]} -eq 0 ] || capture+=(';')
    capture+=(display-message -p "$ST_PANE_MARKER ${pane#%}" ';' capture-pane -p -t "$pane" -S -12)
  done <<EOF
$panes
EOF
  [ ${#capture[@]} -gt 0 ] || return 0
  if screens=$(tmux "${capture[@]}" 2>/dev/null); then
    printf '%s\n' "$screens" | panes_needing_input
    return 0
  fi
  while IFS= read -r pane; do
    [ -n "$pane" ] || continue
    if agent_needs_input "$pane"; then printf '%s\n' "$pane"; fi
  done <<EOF
$panes
EOF
}

agent_status() {
  local sess=$1 tab=$'\t' rows row wanted='' pane='' state='' command='' lent='' bin format
  # A pane borrowed from another tree reports 1 in the first column, like a sidebar.
  format="#{?#{||:#{@st_sidebar},#{@st_home_pane}},1,}$tab#{@st_agent_window}$tab#{window_name}$tab#{pane_id}$tab#{@st_agent_state}$tab#{@st_lent_pane}$tab#{pane_current_command}"
  rows=$(tmux list-panes -s -t "=$sess" -F "$format" 2>/dev/null) || { printf 'closed'; return; }
  # Split by hand: `IFS=$'\t' read` merges empty fields and shifts the columns.
  while IFS= read -r row; do
    [ "${row%%"$tab"*}" != 1 ] || continue
    row=${row#*"$tab"}
    [ -n "$wanted" ] || wanted=${row%%"$tab"*}
    [ -n "$wanted" ] || wanted=$(harness_window)
    row=${row#*"$tab"}
    [ "${row%%"$tab"*}" = "$wanted" ] || continue
    row=${row#*"$tab"}; pane=${row%%"$tab"*}
    row=${row#*"$tab"}; state=${row%%"$tab"*}
    row=${row#*"$tab"}; lent=${row%%"$tab"*}
    command=${row#*"$tab"}
    break
  done <<EOF
$rows
EOF
  [ -n "$pane" ] || { printf 'done'; return; }
  if [ -n "$lent" ]; then
    # This tree's agent is on view beside another tree; read the agent, not its holder.
    row=$(tmux display-message -p -t "$lent" "#{@st_agent_state}$tab#{pane_current_command}" 2>/dev/null) || row=''
    pane=$lent; state=${row%%"$tab"*}; command=${row#*"$tab"}
  fi
  if [ "$state" = done ]; then printf 'done'; return; fi
  case $state in native:waiting) printf input; return;; native:running|native:connecting) printf running; return;; native:*) printf done; return;; esac
  if [ -z "$state" ]; then
    # Sessions created before status tracking have no pane option yet.
    bin=$(harness_bin)
    case $command in
      "${bin##*/}"|node|bun) ;;
      *) printf 'done'; return;;
    esac
  fi
  if agent_needs_input "$pane"; then printf 'input'; else printf 'running'; fi
}

agent_tail() {
  local sess=$1 lines=${2:-8} pane
  tmux has-session -t "=$sess" 2>/dev/null || return 0
  pane=$(agent_pane "$sess")
  [ -n "$pane" ] || return 0
  tmux capture-pane -p -t "$pane" -S -60 2>/dev/null |
    awk 'NF { last = NR } { line[NR] = $0 } END { for (i = 1; i <= last; i++) print line[i] }' |
    tail -n "$lines"
}

# The refresher appends maintenance fields after these nine columns.
agent_pane_format() {
  local IFS=$'\t'
  local fields=('#{session_name}' '#{window_name}' '#{pane_id}' '#{@st_agent_state}' '#{@st_agent_window}'
                '#{pane_current_command}' '#{@st_sidebar}' '#{@st_lent_pane}' '#{@st_home_pane}')
  printf '%s' "${fields[*]}"
}

agent_statuses() {
  local panes name bin sess status pane rows running='' waiting
  if [ "$#" -gt 0 ]; then panes=$1
  else panes=$(tmux list-panes -a -F "$(agent_pane_format)" 2>/dev/null) || panes=''; fi
  [ -n "$panes" ] || return 0
  name=$(harness_window)
  bin=$(harness_bin)
  bin=${bin##*/}
  # \037 separates fields because read collapses consecutive tabs, shifting empty ones.
  rows=$(printf '%s\n' "$panes" | awk -F '\t' -v default_name="$name" -v bin="$bin" '
    { pane_state[$3] = $4; pane_command[$3] = $6 }
    $1 == "" || $7 == 1 || $9 != "" { next }
    !($1 in seen) { seen[$1] = 1; order[++n] = $1 }
    $5 != "" { agent_window[$1] = $5 }
    {
      wanted = ($1 in agent_window) ? agent_window[$1] : default_name
      if ($2 == wanted && !($1 in pane)) { pane[$1] = ($8 != "") ? $8 : $3 }
    }
    END {
      for (i = 1; i <= n; i++) {
        s = order[i]; status = "running"
        if (s in pane) { state[s] = pane_state[pane[s]]; command[s] = pane_command[pane[s]] }
        if (!(s in pane) || state[s] == "done") status = "done"
        else if (state[s] == "native:waiting") status = "input"
        else if (state[s] == "native:running" || state[s] == "native:connecting") status = "native-running"
        else if (state[s] ~ /^native:/) status = "done"
        else if (state[s] == "" && command[s] != bin && command[s] != "node" && command[s] != "bun") status = "done"
        printf "%s\037%s\037%s\n", s, status, pane[s]
      }
    }')
  [ -n "$rows" ] || return 0
  while IFS=$'\037' read -r sess status pane; do
    [ "$status" != running ] || running="$running$pane"$'\n'
  done <<EOF
$rows
EOF
  waiting=$'\n'$(panes_waiting_for_input "$running")$'\n'
  while IFS=$'\037' read -r sess status pane; do
    [ "$status" != native-running ] || status=running
    if [ "$status" = running ]; then
      case $waiting in *$'\n'"$pane"$'\n'*) status=input;; esac
    fi
    printf '%s\t%s\n' "$sess" "$status"
  done <<EOF
$rows
EOF
}

# Same rule as st rm: trees branched off origin/dev track it, so `@{u}..` would
# count commits merged in from other remote branches as unpushed.
unpushed_count() {
  local dir=$1
  [ -n "$(git -C "$dir" remote 2>/dev/null)" ] || { printf '0\n'; return 0; }
  git -C "$dir" rev-list --count HEAD --not --remotes 2>/dev/null || printf '0\n'
}

unpushed_log() { # dir [git log format]
  checked_unpushed_log "$@" || true
}

# A preview may omit unavailable history, but removal must know whether
# the remote and commit checks succeeded before allowing a program to stop.
checked_unpushed_log() {
  local dir=$1 remotes
  remotes=$(git -C "$dir" remote 2>/dev/null) || return 1
  [ -n "$remotes" ] || return 0
  git -C "$dir" log --format="${2:-%h %s}" HEAD --not --remotes 2>/dev/null
}

# Rows: status, repo key, repo name, branch, main|worktree, path, session,
# recency rank, then with --git the uncommitted and unpushed counts.
tree_rows() {
  local with_git=0 trees statuses mains recent
  [ "${1:-}" != --git ] || with_git=1
  if [ "${1:-}" = --trees ]; then trees=$2; else trees=$(list_trees); fi
  [ -n "$trees" ] || return 0
  statuses=$(agent_statuses)
  mains=$(main_checkouts)
  recent="$ST_STATE/recent"
  [ -f "$recent" ] || recent=/dev/null

  printf '%s\n' "$trees" | awk -F '\t' '
    FILENAME == ARGV[1] { rank[$0] = ++r; next }
    FILENAME == ARGV[2] { if ($1 != "") status_of[$1] = $2; next }
    FILENAME == ARGV[3] { main[$0] = 1; next }
    $0 != "" {
      s = $4
      repo_name = $1
      sub(/-[^-]*$/, "", repo_name)
      n++
      print ((s in status_of) ? status_of[s] : "closed") "\t" $1 "\t" repo_name "\t" $2 "\t" \
        (($3 in main) ? "main" : "worktree") "\t" $3 "\t" s "\t" ((s in rank) ? rank[s] : 100000 + n)
    }
  ' "$recent" <(printf '%s\n' "$statuses") <(printf '%s\n' "$mains") - |
  if [ "$with_git" = 1 ]; then tree_rows_git_counts
  else awk '{ print $0 "\t\t" }'; fi
}

# Git counts are independent across worktrees. Run a bounded group together and
# print their results in input order for `st ls`.
tree_rows_git_counts() (
  local status repo rname branch kind path sess rank dirty unpushed
  local batch n=0 first=1 i pid pids='' failed=0
  batch=$(mktemp -d) || return 1
  trap 'rm -rf "$batch"' EXIT
  while IFS=$'\t' read -r status repo rname branch kind path sess rank; do
    n=$((n + 1))
    (
      dirty=$(git -C "$path" status --porcelain 2>/dev/null | wc -l | tr -d ' ')
      unpushed=$(unpushed_count "$path")
      printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
        "$status" "$repo" "$rname" "$branch" "$kind" "$path" "$sess" "$rank" "$dirty" "$unpushed"
    ) > "$batch/$n" &
    pids="$pids $!"
    if [ $((n - first + 1)) -eq 8 ]; then
      for pid in $pids; do wait "$pid" || failed=1; done
      for ((i=first; i<=n; i++)); do cat "$batch/$i" || failed=1; done
      first=$((n + 1))
      pids=''
    fi
  done
  for pid in $pids; do wait "$pid" || failed=1; done
  for ((i=first; i<=n; i++)); do cat "$batch/$i" || failed=1; done
  [ "$failed" = 0 ]
)

# Trees waiting on the user first, then most recently opened.
order_by_need() {
  awk -F '\t' '{ print ($1 == "input" ? 0 : 1) "\t" $8 "\t" $0 }' |
    sort -s -t $'\t' -k1,1n -k2,2n | cut -f3-
}

# Repos by their most recent tree; inside a repo, the same order as order_by_need.
order_by_repo() {
  awk -F '\t' '
    { row[NR] = $0; repo[NR] = $2; need[NR] = ($1 == "input" ? 0 : 1); rank[NR] = $8 + 0
      if (!($2 in best) || rank[NR] < best[$2]) best[$2] = rank[NR] }
    END { for (i = 1; i <= NR; i++)
            print best[repo[i]] "\t" repo[i] "\t" need[i] "\t" rank[i] "\t" row[i] }
  ' | sort -s -t $'\t' -k1,1n -k2,2 -k3,3n -k4,4n | cut -f5-
}

set_agent_status() {
  [ -n "${TMUX_PANE:-}" ] || return 0
  tmux set-option -pq -t "$TMUX_PANE" @st_agent_state "$1" 2>/dev/null || true
}

# Normal launches follow the release even when a Go binary happens to exist.
# Only an explicit opt-in adds the launch-scoped MCP connection.
harness_launch() {
  local provider=$1 binary=$st_bin_dir/st-next
  shift
  [ "$ST_VERSION" = dev ] || binary=$st_lib_dir/st-next
  if [ "${ST_AGENT_TOOLS:-0}" = 1 ] && [ -x "$binary" ]; then
    export ST_STATE ST_WORKTREE_ROOT
    "$binary" harness "$provider" -- "$@"
  else
    "$provider" "$@"
  fi
}

cmd_run() {
  case ${1:-} in
    _agent) cmd_harness || true;;
    _claude) ST_HARNESS=claude cmd_harness || true;; # old live sessions
    codex|claude) harness_launch "$@" || true;;
    nvim)
      shift
      local bridge="$st_lib_dir/editor.lua" surface="$st_lib_dir/program-theme.lua" client=''
      local init=()
      if [ -f "$surface" ]; then
        init+=(--cmd 'lua dofile(vim.env.ST_EDITOR_THEME).setup({theme=vim.env.ST_THEME,mode=vim.env.ST_PROGRAM_THEME})')
      fi
      if [ "${ST_AGENT_TOOLS:-0}" = 1 ] || [ "${ST_AGENT_MODE:-terminal}" = paired ]; then
        if [ -f "$bridge" ]; then client=$(next_binary 2>/dev/null) || client=''; fi
      fi
      if [ -n "$client" ]; then
        init+=(--cmd 'lua dofile(vim.env.ST_EDITOR_BRIDGE).setup({command={vim.env.ST_EDITOR_COMMAND}})')
      fi
      ST_THEME="${ST_THEME:-dark}" ST_PROGRAM_THEME="${ST_PROGRAM_THEME:-workspace}" ST_EDITOR_THEME="$surface" \
        ST_AGENT_MODE="${ST_AGENT_MODE:-terminal}" ST_EDITOR_BRIDGE="$bridge" ST_EDITOR_COMMAND="$client" \
        nvim ${init[@]+"${init[@]}"} "$@" || true;;
    *) "$@" || true;;
  esac
  exec "$(tree_shell)" -l
}

cmd_harness() {
  local repo slug marker legacy old_marker bin main branch current_tree
  main=$(main_worktree .) || true
  # Return instead of die so cmd_run still drops the pane into a shell.
  [ -n "$main" ] || { info "not inside a git repository"; return 1; }
  if [ "${ST_AGENT_MODE:-terminal}" = paired ] && [ "$ST_HARNESS" = codex ]; then
    bin=$(next_binary) || return
    "$bin" pair run
    return
  fi
  [ -z "${TMUX_PANE:-}" ] || tmux set-option -w -t "$TMUX_PANE" @st_agent_mode terminal 2>/dev/null || true
  repo=$(repo_key "$main")
  branch=$(tree_branch .)
  slug=$(branch_key "${branch:-(detached)}")
  harness_window >/dev/null
  bin=$(harness_bin)
  command -v "$bin" >/dev/null 2>&1 || die "$(harness_label) is selected but '$bin' is not installed"
  marker="$ST_STATE/seen/$repo/$slug.$ST_HARNESS"
  legacy="$ST_STATE/seen/$(basename "$main")/$(slugify "$branch")"
  old_marker="$legacy.$ST_HARNESS"
  current_tree=$(branch_worktree "$main" "$branch" || true)
  if [ -z "$current_tree" ] ||
     [ ! "$current_tree" -ef "$(tree_dir "$(basename "$main")" "$(slugify "$branch")")" ]; then
    legacy=''
    old_marker=''
  fi
  mkdir -p "$(dirname "$marker")"
  set_agent_status running
  if [ -f "$marker" ] || { [ -n "$old_marker" ] && [ -f "$old_marker" ]; } ||
     { [ "$ST_HARNESS" = claude ] && [ -n "$legacy" ] && [ -f "$legacy" ]; }; then
    case $ST_HARNESS in
      # None of these CLIs document an exit code for "nothing to continue", so
      # any failure falls through to the shell rather than discarding the session.
      claude) harness_launch claude --continue || info "Claude Code exited with an error; run 'claude' to start fresh";;
      codex) harness_launch codex --no-daemon resume --last || info "Codex exited with an error; run 'codex' to start fresh";;
      openrouter) opencode --continue || info "OpenCode exited with an error; run 'opencode' to start fresh";;
      *) if [ -n "$ST_HARNESS_RESUME_COMMAND" ]; then
           eval "$ST_HARNESS_RESUME_COMMAND" || eval "$ST_HARNESS_COMMAND"
         else
           eval "$ST_HARNESS_COMMAND"
         fi;;
    esac
  else
    : > "$marker"
    case $ST_HARNESS in
      claude) harness_launch claude;;
      codex) harness_launch codex --no-daemon;;
      openrouter) opencode;;
      *) eval "$ST_HARNESS_COMMAND";;
    esac
  fi
  set_agent_status done
}

cmd_legacy_claude() { ST_HARNESS=claude cmd_harness "$@"; }

st_register_command '_run' cmd_run ''
st_register_command '_agent' cmd_harness ''
st_register_command '_claude' cmd_legacy_claude ''
