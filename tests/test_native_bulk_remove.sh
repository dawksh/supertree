#!/usr/bin/env bash
set -euo pipefail
repo=$(cd "$(dirname "$0")/.." && pwd)
fixture=$(mktemp -d "${TMPDIR:-/tmp}/st-native-bulk.XXXXXX")
fixture=$(cd "$fixture" && pwd -P)
trap 'rm -rf "$fixture"' EXIT
mkdir -p "$fixture/source/bin"
cp "$repo/bin/st" "$fixture/source/bin/st"
cp -R "$repo/bin/st-lib" "$fixture/source/bin/st-lib"
cat > "$fixture/source/bin/st-next" <<'CORE'
#!/usr/bin/env bash
set -euo pipefail
[ "${1:-} ${2:-}" = 'native guard' ] || exit 0
printf '%s\n' "$4" >> "$ST_TEST_GUARD_LOG"
[ "$4" = "$ST_TEST_BLOCKED_TREE" ] || exit 0
count=$(grep -cFx -- "$4" "$ST_TEST_GUARD_LOG")
[ "$count" -ge "$ST_TEST_BLOCK_AFTER" ] || exit 0
printf 'native guard: native programs still running\n' >&2
exit 1
CORE
chmod +x "$fixture/source/bin/st-next"
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
for scenario in linked standalone late; do
  export HOME="$fixture/$scenario/home" ST_STATE="$fixture/$scenario/state"
  export ST_WORKTREE_ROOT="$fixture/$scenario/tree root" ST_CONFDIR="$fixture/$scenario/config"
  export ST_CONFIG="$ST_CONFDIR/config" ST_TEST_GUARD_LOG="$fixture/$scenario/guards"
  mkdir -p "$HOME/.local/bin" "$ST_STATE" "$ST_WORKTREE_ROOT" "$ST_CONFDIR"
  printf '#!/bin/sh\nexit 1\n' > "$HOME/.local/bin/tmux"
  chmod +x "$HOME/.local/bin/tmux"
  main="$fixture/$scenario/main"
  git init -q "$main"
  git -C "$main" -c user.name=Test -c user.email=test@example.invalid commit -q --allow-empty -m initial
  linked="$ST_WORKTREE_ROOT/linked"
  standalone="$ST_WORKTREE_ROOT/standalone"
  git -C "$main" worktree add -q -b linked "$linked"
  git init -q "$standalone"
  git -C "$standalone" -c user.name=Test -c user.email=test@example.invalid commit -q --allow-empty -m initial
  printf '%s\n' "$main" > "$ST_STATE/repos"
  export ST_TEST_BLOCKED_TREE="$linked" ST_TEST_BLOCK_AFTER=1
  [ "$scenario" != standalone ] || ST_TEST_BLOCKED_TREE=$standalone
  [ "$scenario" != late ] || ST_TEST_BLOCK_AFTER=2
  if printf 'y\n' | "$fixture/source/bin/st" remove all --force > "$fixture/$scenario/result" 2>&1; then
    fail "$scenario: native programs did not prevent bulk removal"
  fi
  grep -q 'native programs still running' "$fixture/$scenario/result" || fail "$scenario: wrong refusal"
  [ -d "$linked" ] && [ -d "$standalone" ] || fail "$scenario: refusal partially removed checkouts"
  [ "$scenario" != late ] || [ "$(grep -cFx -- "$linked" "$ST_TEST_GUARD_LOG")" -ge 2 ] || fail 'no revalidation after confirmation'
  ST_TEST_BLOCK_AFTER=100
  printf 'y\n' | "$fixture/source/bin/st" remove all --force > "$fixture/$scenario/cleared" 2>&1
  [ ! -e "$linked" ] && [ ! -e "$standalone" ] || fail "$scenario: guard clearing did not restore removal"
done
printf 'ok: bulk removal guards native worktrees and repositories before confirmation and deletion\n'
