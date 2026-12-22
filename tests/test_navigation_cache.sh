#!/usr/bin/env bash
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
tmp=$(cd "$tmp" && pwd -P)
trap 'rm -rf "$tmp"' EXIT
export HOME="$tmp/home" ST_STATE="$tmp/state" ST_CONFIG="$tmp/config" ST_WORKTREE_ROOT="$tmp/trees"
export ST_SIDEBAR=0 ST_HARNESS=codex ST_WINDOWS=shell ST_RUNTIME=legacy NO_COLOR=1
export ST_LOG="$tmp/tmux.log" GIT_TRACE="$tmp/git.log"
st="$ROOT/bin/st"
mkdir -p "$HOME/.local/bin" "$ST_STATE/sidebar" "$ST_WORKTREE_ROOT"
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
scanned() { grep -Fq 'worktree list' "$GIT_TRACE"; }

cat > "$HOME/.local/bin/tmux" <<'SH'
#!/bin/bash
printf '%s\n' "$*" >> "$ST_LOG"
case $1 in
  has-session) [ "$3" != =supertree ] || exit 1;;
  list-sessions) printf 'demo/live\t%s/demo/live\tdemo/live\n' "$ST_WORKTREE_ROOT";;
  display-message) case ${!#} in
    '#S') printf '%s\n' "${CURRENT:-supertree}";;
    *'@st_environment'*) printf 'demo/live\t%s\tcodex|shell|%s|terminal\tcold\n' "$LAYOUT" "${SHELL:-/bin/zsh}";;
  esac;;
  source-file) cat >/dev/null;;
  list-panes) [ -z "${PANES:-}" ] || printf '%s\n' "$PANES";;
  show-options) [ "${!#}" != @supertree_label ] || printf '%s\n' label;;
esac
exit 0
SH
cat > "$HOME/.local/bin/fzf" <<'SH'
#!/bin/bash
[ "$1" != --version ] || { echo 0.45.0; exit 0; }
cat > "$ST_STATE/rendered"
[ -n "${PICK:-}" ] || exit 130
printf '\n'
grep -F "$PICK" "$ST_STATE/rendered"
SH
chmod +x "$HOME/.local/bin/"*
export PATH="$HOME/.local/bin:$PATH"
st_register_command() { :; }
for m in 10-identity 20-repository 50-tmux 55-sidebar; do . "$ROOT/bin/st-lib/$m.sh"; done
export LAYOUT=$ST_LAYOUT_VERSION
ST_REPOS=$ST_STATE/repos
git init -q -b main "$tmp/demo"
git -C "$tmp/demo" -c user.name=Test -c user.email=test@example.org commit -qm init --allow-empty
for branch in live closed; do
  git -C "$tmp/demo" worktree add -qb "$branch" "$ST_WORKTREE_ROOT/demo/$branch"
done
printf '%s\n' "$tmp/demo" > "$ST_REPOS"
cd "$HOME"
for action in start last; do
  : > "$ST_LOG"; : > "$GIT_TRACE"
  printf 'demo/live\ndemo/closed\n' > "$ST_STATE/recent"
  if [ "$action" = last ]; then TMUX=fixture CURRENT=demo/closed "$st" last; else "$st"; fi
  grep -Eq '^(attach-session|switch-client) -t =demo/live$' "$ST_LOG" || fail "$action missed live session"
  if scanned; then fail "$action scanned repositories for a known live tree"; fi
  : > "$ST_LOG"; : > "$GIT_TRACE"
  printf 'demo/closed\ndemo/live\n' > "$ST_STATE/recent"
  if [ "$action" = last ]; then TMUX=fixture CURRENT=demo/main "$st" last; else "$st"; fi
  scanned || fail "$action skipped discovery for a newer closed tree"
  grep -Eq '^(attach-session|switch-client) -t =demo/closed$' "$ST_LOG" || fail "$action skipped a newer closed tree"
done
[ "$(sed -n '2p' "$ST_STATE/recent")" = demo/main ] || fail 'last did not retain the return session'
rm "$ST_STATE/recent"
: > "$GIT_TRACE"
"$st"
if scanned; then fail 'bare entry without history scanned unrelated repositories'; fi

printf 'demo/closed\ndemo/live\n' > "$ST_STATE/recent"
export PANES=$'demo/live\tcodex\t%1\tnative:waiting\tcodex\tcodex'
expected=$("$st" _rows)
case $expected in *+new*demo/live*input*demo/closed*demo/main*) ;; *) fail 'bad fixture order';; esac
trees=$(list_trees)
sidebar_cache_trees "$trees"
: > "$GIT_TRACE"
"$st" go
[ "$(cat "$ST_STATE/rendered")" = "$expected" ] || fail 'cache changed picker ordering, main markers or identity'
if scanned; then fail 'cache hit scanned repositories'; fi
unset PANES
case $("$st" _rows | sed -n 2p) in *demo/closed*) ;; *) fail 'stale agent status overrode recency';; esac
for why in expired stale malformed wrong-root changed-registry; do
  sidebar_cache_trees "$trees"
  case $why in
    expired) printf '1000000000\t%s\n%s\n' "$ST_WORKTREE_ROOT" "$trees" > "$ST_STATE/sidebar/trees-v1";;
    stale) touch "$ST_STATE/sidebar/stale";;
    malformed) echo broken >> "$ST_STATE/sidebar/trees-v1";;
    wrong-root) ST_WORKTREE_ROOT=/elsewhere sidebar_cache_trees "$trees";;
    changed-registry) touch -t 200101010101 "$ST_STATE/sidebar/trees-v1";;
  esac
  : > "$GIT_TRACE"
  "$st" go
  scanned || fail "$why cache did not fall back to discovery"
  rm -f "$ST_STATE/sidebar/stale"
done
sidebar_cache_trees "$trees"
git -C "$ST_WORKTREE_ROOT/demo/live" switch -qc renamed
: > "$ST_LOG"
if PICK=demo/live "$st" go 2>"$tmp/error"; then fail 'accepted a switched branch from cached rows'; fi
grep -Fq 'branch or path changed' "$tmp/error" || fail 'stale selection was not explained'
[ -e "$ST_STATE/sidebar/stale" ] || fail 'refused selection left the stale snapshot in use'
if grep -Eq '^(attach-session|switch-client)' "$ST_LOG"; then fail 'attached stale selection'; fi
printf 'ok: live recent entry, closed-tree priority, picker cache freshness, order and selection checks\n'
