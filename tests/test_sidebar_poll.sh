#!/usr/bin/env bash
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
[ -n "${SUPERTREE_TEST_SANDBOX:-}" ] || { echo 'Run through scripts/test-local.sh' >&2; exit 1; }
command -v tmux >/dev/null || { echo 'skip: tmux unavailable'; exit 0; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
base=$(mktemp -d)
base=$(cd "$base" && pwd -P)
export ST_STATE="$base/state" ST_WORKTREE_ROOT="$base/trees" ST_CONFIG="$base/config"
ST_HARNESS=codex ST_VERSION=dev ST_SIDEBAR=0
st_bin_dir="$base/bin"
st_lib_dir="$ROOT/bin/st-lib"
st_register_command() { :; }
for module in 05-ui 10-identity 20-repository 40-agent 45-chrome 50-tmux 55-sidebar 60-picker; do
  . "$st_lib_dir/$module.sh"
done

server() { command tmux -L "poll-$$" -f /dev/null "$@"; }
trap 'server kill-server 2>/dev/null || true; rm -rf "$base"' EXIT
repo="$base/repo with # and |"
mkdir -p "$ST_SIDEBAR_DIR" "$st_bin_dir" "$repo"
git -C "$repo" init -q -b 'topic#123'
echo clean > "$repo/tracked"
git -C "$repo" add tracked
git -C "$repo" -c user.name=Test -c user.email=test@example.com commit -qm initial
: > "$repo/untracked"
[ "$(chrome_git_info "$repo")" = 'topic#123' ] || fail 'untracked files counted as dirty'
echo changed >> "$repo/tracked"
case $("$ROOT/bin/st" _bar-info "$repo" work) in
  "topic##123$G_DIRTY"*) ;;
  *) fail 'legacy bar lost dirty marker or literal hash';;
esac

# With no linked worktrees, the shared session list determines whether the
# main checkout should appear, including tmux's normalized branch name.
ST_REPOS=$ST_STATE/repos
printf '%s\n' "$repo" > "$ST_REPOS"
session=$(list_trees --offline | cut -f4)
[ -n "$session" ] && [ -n "$(list_trees --live-sessions "$session")" ] || fail 'open main checkout missing'
[ -z "$(list_trees --live-sessions "$session-extra")" ] || fail 'unrelated session matched main checkout'
(
  st_lib_dir=$st_bin_dir/st-lib
  mkdir "$st_lib_dir"
  touch "$st_lib_dir/module.sh" "$st_bin_dir/st" "$base/marker"
  touch -t 200101010101 "$base/marker"
  sidebar_code_changed "$base/marker" "$st_bin_dir/st" || fail 'source update missed'
  touch -t 203701010101 "$base/marker"
  if sidebar_code_changed "$base/marker" "$st_bin_dir/st"; then fail 'unchanged source invalidated'; fi
  touch -t 203701010102 "$st_lib_dir/module.sh"
  sidebar_code_changed "$base/marker" "$st_bin_dir/st" || fail 'module edit missed'
)

# Real tmux formats, with client changes driven deterministically below.
server new-session -d -x 180 -s work -n codex -c "$repo" 'sleep 90'
server set-option -t work @st_tree_dir "$repo"
agent=$(server display-message -p -t work '#{pane_id}')
server set-option -p -t "$agent" @st_agent_state done
server set-option -p -t "$agent" @st_next_process job
split=$(server split-window -d -h -t work -c "$repo" -P -F '#{pane_id}' 'sleep 90')
side=$(server split-window -d -h -l 24 -t work -P -F '#{pane_id}' 'sleep 90')
server set-option -p -t "$side" @st_sidebar 1
server set-option -p -t "$side" @st_sidebar_code current
server new-window -d -t work -n hidden -c "$base" 'sleep 90'
server new-session -ds other -c "$repo" 'sleep 90'
other=$(server split-window -d -h -l 24 -t other -P -F '#{pane_id}' 'sleep 90')
server set-option -p -t "$other" @st_sidebar 1
server set-option -p -t "$other" @st_sidebar_code current
touch "$ST_SIDEBAR_DIR/${side#%}.sock" "$ST_SIDEBAR_DIR/${other#%}.sock"

format=$(sidebar_pane_format)
snapshot=$(server list-panes -a -F "$format")
plan=$(sidebar_plan new <<< "$snapshot")
case $plan in *$'stale\037'"$side"*) ;; *) fail "missing stale sidebar in $plan";; esac
case $plan in *cwd*|*restore*) fail 'detached or disabled sidebar did extra work';; esac
plan=$(ST_SIDEBAR=1 sidebar_plan current <<< "$snapshot")
case $plan in *$'restore\037@'*"$repo"*) ;; *) fail 'restore lost the directory';; esac

# Poll six times. Only the final three have a client. The initial waiting
# transition happens while detached, with no further row change on reattach.
tick=0
tmux() {
  case $1 in
    list-panes)
      [ "$tick" -lt 6 ] || return 1
      echo "$tick" >> "$base/scans"
      server "$@" | awk -F '\t' -v t="$tick" -v split_id="$split" -v path="$base" '
        BEGIN { OFS="\t" }
        $1 == "work" && t >= 3 { $14=1 }
        $3 == split_id && t == 5 { $18=path }
        { print }'
      ;;
    list-sessions) return 1;;
    *) server "$@";;
  esac
}
sidebar_poll_wait() {
  echo "$1" >> "$base/delays"
  tick=$((tick+1))
  if [ "$tick" = 2 ]; then server set-option -p -t "$agent" @st_agent_state native:waiting; fi
}
list_trees() { printf 'demo-hash\tmain\t%s\twork\n' "$repo"; }
st_self() { printf '%s' "$ROOT/bin/st"; }
st_code_id() { echo checked >> "$base/checks"; printf current; }
curl() { echo "$tick $*" >> "$base/pokes"; }
desktop_notify() { echo "$tick $1" >> "$base/notices"; }
git() { echo "$tick $*" >> "$base/git"; command git "$@"; }
chrome_core_state() { echo "$tick" >> "$base/probes"; printf on; }
( cmd_sidebar_poll )
[ ! -d "$ST_SIDEBAR_DIR/poll.lock" ] || fail 'stale poll lock'
[ "$(cat "$base/scans")" = $'0\n1\n2\n3\n4\n5' ] || fail 'more than one pane snapshot per tick'
[ "$(cat "$base/delays")" = $'4\n8\n2\n2\n2\n2' ] || fail "unexpected delays: $(cat "$base/delays")"
[ "$(cat "$base/checks")" = checked ] || fail 'repeated idle checksums'
[ "$(cat "$base/notices")" = '2 demo/main' ] || fail 'detached agent notification missed'
[ "$(wc -l < "$base/pokes")" -eq 1 ] || fail 'notification sent to detached sidebar'
grep -F "3 " "$base/pokes" | grep -F "/${side#%}.sock" | grep -F 'rebind(load)+reload:' >/dev/null || fail 'reattach did not reload the sidebar'
[ "$(cat "$base/probes")" = $'3\n5' ] || fail "unexpected core probes: $(cat "$base/probes")"
[ "$(grep -c 'status --porcelain' "$base/git")" -eq 2 ] || fail 'same directory was scanned twice per update'
[ "$(server show-options -pqv -t "$agent" @st_bar_info)" = "topic#123$G_DIRTY  core on · 1 procs" ] || fail 'bar text differs'
[ "$(server show-options -pqv -t "$split" @st_bar_info)" = '  core on · 1 procs' ] || fail 'stale branch after leaving repo'
[ "$(server show-options -qv -t work @st_tree_state)" = input ] || fail 'status did not update with sidebar disabled'
printf 'ok: shared pane scan, detached backoff, notifications, reattach and visible directory refresh\n'
