#!/usr/bin/env bash
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
source "$ROOT/scripts/release.sh"

assert_equal() {
  [ "$1" = "$2" ] || {
    printf 'expected %s, got %s\n' "$2" "$1" >&2
    exit 1
  }
}

assert_equal "$(next_version v0.3.2 patch)" v0.3.3
assert_equal "$(next_version v0.3.2 minor)" v0.4.0
assert_equal "$(next_version v0.3.2 major)" v1.0.0
assert_equal "$(next_version v1.9.9 minor)" v1.10.0
if next_version v0.3 invalid >/dev/null 2>&1; then
  printf 'accepted an invalid release tag\n' >&2
  exit 1
fi

assert_equal "$(choose_bump '')" patch
assert_equal "$(choose_bump $'docs\nrelease:minor')" minor
assert_equal "$(choose_bump $'release:major\nfix')" major
assert_equal "$(choose_bump $'release:minor\nrelease:major')" major

assert_equal "$(compare_versions v0.10.0 v0.9.9)" 0
assert_equal "$(compare_versions v1.2.3 v1.2.3)" 1
assert_equal "$(compare_versions v1.2.3 v1.10.0)" 2
assert_equal "$(printf '%s\n' v0.4.37 v0.5.0 v0.4.100 draft v0.5 | newest_version)" v0.5.0
assert_equal "$(choose_channel '' v0.4.37 v0.4.37)" stable
assert_equal "$(choose_channel $'fix\nrelease:canary' v0.4.37 v0.4.37)" canary
assert_equal "$(choose_channel '' v0.5.0 v0.4.37)" canary

# Run the release palette gate on the real checkout in PR CI as well.
installer_colours_match "$ROOT" || exit 1

src=$(mktemp -d "${TMPDIR:-/tmp}/st-release-check.XXXXXX")
trap 'rm -rf "$src"' EXIT
mkdir -p "$src/bin/st-lib" "$src/tests" "$src/scripts"
for file in bin/st bin/st-lib/00-core.sh bin/st-lib/05-ui.sh install.sh scripts/release.sh tests/test_ok.sh; do
  printf 'true\n' > "$src/$file"
done
check_source "$src" || { printf 'rejected a passing source tree\n' >&2; exit 1; }
[ "$(git -C "$src" rev-parse --show-toplevel)" = "$(cd "$src" && pwd -P)" ] || {
  printf 'release source inherited a parent repository\n' >&2; exit 1;
}
snapshot=$(git -C "$src" rev-parse HEAD)
printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail' \
  'cd "$(dirname "$0")/.."' \
  'test "$(git rev-parse --show-toplevel)" = "$(pwd -P)"' \
  'test -f bin/st' > "$src/scripts/test-local.sh"
check_source "$src" || { printf 'archive source runner needs its own repository\n' >&2; exit 1; }
[ "$(git -C "$src" rev-parse HEAD)" = "$snapshot" ] || {
  printf 'source checks changed an existing repository commit\n' >&2; exit 1;
}
printf 'exit 1\n' > "$src/scripts/test-local.sh"
if check_source "$src" 2>/dev/null; then
  printf 'accepted a failing isolated source runner\n' >&2; exit 1
fi
rm "$src/scripts/test-local.sh"
printf 'exit 1\n' > "$src/tests/test_broken.sh"
if check_source "$src" 2>/dev/null; then
  printf 'accepted a source tree with a failing test\n' >&2
  exit 1
fi
printf 'if then\n' > "$src/tests/test_broken.sh"
if check_source "$src" 2>/dev/null; then
  printf 'accepted a source tree with a syntax error\n' >&2
  exit 1
fi

cp "$ROOT/bin/st-lib/05-ui.sh" "$src/bin/st-lib/05-ui.sh"
cp "$ROOT/install.sh" "$src/install.sh"
installer_colours_match "$src" || exit 1
printf '\ntone DRIFT 010203 233 f6f7f9 231 -1\n' >> "$src/install.sh"
if installer_colours_match "$src" 2>/dev/null; then
  printf 'accepted an installer colour absent from the UI palette\n' >&2
  exit 1
fi

printf 'ok: release version, version order, channel and label selection, and source checks\n'
