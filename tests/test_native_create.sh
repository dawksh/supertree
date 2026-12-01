#!/usr/bin/env bash
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd -P)
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
export HOME="$fixture/home" ST_STATE="$fixture/state" ST_WORKTREE_ROOT="$fixture/trees" ST_CONFIG="$fixture/config"
mkdir -p "$HOME" "$fixture/with spaces"
: > "$ST_CONFIG"
repo="$fixture/with spaces/repo"
git init -q -b main "$repo"
git -C "$repo" -c user.name=Fixture -c user.email=fixture@example.invalid commit --allow-empty -qm initial
first=$("$root/bin/st" _create feature --new-only --from main --repo "$repo" 2> "$fixture/first.err")
[ -d "$first" ] || { printf 'FAIL: new-only did not create worktree\n' >&2; exit 1; }
before=$(git -C "$repo" worktree list --porcelain)
if "$root/bin/st" _create feature --new-only --repo "$repo" > "$fixture/replay.out" 2> "$fixture/replay.err"; then
  printf 'FAIL: new-only adopted existing worktree\n' >&2; exit 1
fi
[ ! -s "$fixture/replay.out" ]
[[ $(cat "$fixture/replay.err") == *'branch already exists'* ]]
[ "$(git -C "$repo" worktree list --porcelain)" = "$before" ]
ordinary=$("$root/bin/st" _create feature --repo "$repo" 2> "$fixture/ordinary.err")
[ "$ordinary" -ef "$first" ] || { printf 'FAIL: ordinary creation no longer reuses worktree\n' >&2; exit 1; }
git -C "$repo" branch reserved
if "$root/bin/st" _create reserved --new-only --repo "$repo" > "$fixture/reserved.out" 2> "$fixture/reserved.err"; then
  printf 'FAIL: new-only adopted existing branch\n' >&2; exit 1
fi
[ ! -s "$fixture/reserved.out" ]
printf 'ok: native new-only creation rejects branch/worktree collisions and preserves ordinary reuse\n'
