#!/usr/bin/env bash
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
BENCH_ROOT=$(mktemp -d)
BENCH_ROOT=$(cd "$BENCH_ROOT" && pwd -P)
trap 'rm -rf "$BENCH_ROOT"' EXIT
export HOME="$BENCH_ROOT/home"
export ST_STATE="$BENCH_ROOT/state"
export ST_CONFIG="$BENCH_ROOT/config"
export ST_WORKTREE_ROOT="$BENCH_ROOT/worktrees"
mkdir -p "$HOME/.local/bin" "$ST_STATE" "$ST_WORKTREE_ROOT"
printf 'ST_HARNESS=codex\nST_SIDEBAR=0\n' > "$ST_CONFIG"
# A warm switch must exercise the current layout, not silently benchmark an
# upgrade on every sample. Keep an explicit upgrade case for that slower path.
export ST_BENCH_LAYOUT ST_RUNTIME=legacy
ST_BENCH_BIN=${ST_BENCH_BIN:-$ROOT/bin/st}
ST_BENCH_LAYOUT=$(bash -c 'st_register_command() { :; }; . "$1"; printf "%s" "$ST_LAYOUT_VERSION"' _ "${ST_BENCH_BIN%/*}/st-lib/50-tmux.sh")
printf '#!/bin/sh\ncat >/dev/null\nexit 130\n' > "$HOME/.local/bin/fzf"
chmod +x "$HOME/.local/bin/fzf"
cat > "$HOME/.local/bin/tmux" <<'EOF'
#!/bin/sh
case ${1:-} in
  has-session)
    case $* in
      *'=supertree'*) [ "${ST_BENCH_HOME_MODE:-existing}" = existing ];;
      *) exit 0;;
    esac;;
  set-option)
    if [ "$4" = @st_environment ]; then printf '%s\n' "$5" > "$ST_STATE/bench-env"; fi;;
  source-file)
    sed -n "s/.*@st_environment '\\([^']*\\)'$/\\1/p" > "$ST_STATE/bench-env";;
  show-options)
    case $* in
      *'@st_environment'*) [ "${ST_BENCH_CHANGED:-0}" = 1 ] || cat "$ST_STATE/bench-env" 2>/dev/null;;
      *'@supertree_label'*) printf 'repo1/branch1\n';;
      *'@supertree_home'*) printf '1\n';;
      *'@st_layout'*) printf '%s\n' "${ST_BENCH_LAYOUT_OVERRIDE:-$ST_BENCH_LAYOUT}";;
      *'@st_config'*) printf 'codex|agent vim shell|%s|terminal\n' "${SHELL:-/bin/zsh}";;
    esac;;
  list-panes)
    case $* in *'@st_slot'*) printf 'repo1/branch1\t@1\t1\tcodex\t1\t1\t0\t%%1\n';; esac;;
  list-sessions)
    case $* in *'@st_tree_dir'*) printf 'repo1/branch1\t%s/repo1/branch1\trepo1/branch1\n' "$ST_WORKTREE_ROOT";; esac;;
  list-windows)
    case $* in
      *'@st_tree_dir'*) printf 'repo1/branch1\t%s/repo1/branch1\n' "$ST_WORKTREE_ROOT";;
    esac;;
  display-message)
    case $* in
      *'@st_environment'*)
        printf 'repo1/branch1\t%s\tcodex|agent vim shell|%s|terminal\t' "${ST_BENCH_LAYOUT_OVERRIDE:-$ST_BENCH_LAYOUT}" "${SHELL:-/bin/zsh}"
        [ "${ST_BENCH_CHANGED:-0}" = 1 ] || cat "$ST_STATE/bench-env" 2>/dev/null;;
      *'#S'*) printf '%s\n' "${ST_BENCH_CURRENT:-supertree}";;
      *'#{pane_id}'*) printf '%%1\n';;
    esac;;
esac
exit 0
EOF
chmod +x "$HOME/.local/bin/tmux"

BENCH_REPOS=${BENCH_REPOS:-8}
BENCH_BRANCHES=${BENCH_BRANCHES:-4}
for i in $(seq 1 "$BENCH_REPOS"); do
  repo="$BENCH_ROOT/repos/repo$i"
  mkdir -p "$repo"
  git -C "$repo" init -q
  git -C "$repo" -c user.name=Bench -c user.email=bench@example.com \
    commit -q --allow-empty -m initial
  printf '%s\n' "$repo" >> "$ST_STATE/repos"
  for j in $(seq 1 "$BENCH_BRANCHES"); do
    git -C "$repo" worktree add -q -b "branch$j" "$ST_WORKTREE_ROOT/repo$i/branch$j"
  done
done

printf 'repo1/branch1\n' > "$ST_STATE/recent"
mkdir -p "$ST_STATE/sidebar"
for i in $(seq 1 "$BENCH_REPOS"); do
  for j in $(seq 1 "$BENCH_BRANCHES"); do
    printf 'repo%s\tbranch%s\tclosed\t%s/repo%s/branch%s\trepo%s/branch%s\n' \
      "$i" "$j" "$ST_WORKTREE_ROOT" "$i" "$j" "$i" "$j"
  done
done > "$ST_STATE/sidebar/rows"

# Seed the saved signature through the CLI under test, including older versions.
(cd "$ST_WORKTREE_ROOT/repo1/branch1" && "$ST_BENCH_BIN" open)
test -s "$ST_STATE/bench-env"
# Seed raw identities with the same discovery and writer used by the poller.
# Older revisions ignore the snapshot and still provide a comparison point.
(
  st_register_command() { :; }
  for module in 10-identity 20-repository 55-sidebar; do . "$ROOT/bin/st-lib/$module.sh"; done
  ST_REPOS=$ST_STATE/repos
  sidebar_cache_trees "$(list_trees --live-sessions repo1/branch1)"
  mv "$ST_STATE/sidebar/trees-v1" "$ST_STATE/bench-trees"
)

python3 - "$ST_BENCH_BIN" "$BENCH_REPOS" "$BENCH_BRANCHES" <<'PY'
import math
import os
import platform
import statistics
import subprocess
import sys
import time

st = sys.argv[1]
repos, branches = map(int, sys.argv[2:4])
cwd = os.path.join(os.environ["ST_WORKTREE_ROOT"], "repo1", "branch1")
print('Command overhead with fixture tmux/fzf; excludes terminal attach, drawing, and provider startup.')
print(f'Host: {platform.platform()}; architecture: {platform.machine()}; logical CPUs: {os.cpu_count()}')
for tool in (["git", "--version"], ["bash", "--version"], ["python3", "--version"]):
    version = subprocess.check_output(tool, text=True).splitlines()[0]
    print(version)
print('tmux/fzf: deterministic fixtures, not real terminal sessions.')
print('State: fresh fixture per invocation; initialized repo/sidebar caches; eight fresh CLI processes per case.')
print('No cold-OS-cache eviction; home-new/layout-upgrade exercise simulated branches; p95 is the maximum of eight samples.')
cases = (
    ("home existing", ["home"], {"ST_BENCH_HOME_MODE": "existing"}),
    ("home new", ["home"], {"ST_BENCH_HOME_MODE": "new"}),
    ("bare no history", [], {}),
    ("bare resume", [], {}),
    ("window 1", ["window", "1"], {"ST_BENCH_CURRENT": "repo1/branch1"}),
    ("previous tree", ["last"], {"TMUX": "fixture", "ST_BENCH_CURRENT": "supertree"}),
    ("changed environment", ["open"], {"ST_BENCH_CHANGED": "1"}),
    ("direct open", ["open"], {}),
    ("tree query", ["go", "repo1/branch1"], {}),
    ("layout upgrade", ["go", "repo1/branch1"], {"ST_BENCH_LAYOUT_OVERRIDE": "old"}),
    ("home sidebar redraw", ["_sidebar-rows"], {}),
    ("picker discovery", ["go"], {}),
    ("picker cached", ["go"], {}),
    ("tree discovery", ["_sessions"], {}),
    ("popup dispatch", ["go", "--popup", "/dev/pts/0"], {}),
)
for name, args, extra_env in cases:
    recent = os.path.join(os.environ["ST_STATE"], "recent")
    if name == "bare no history":
        os.unlink(recent)
    elif name == "bare resume":
        with open(recent, "w") as history:
            history.write("repo1/branch1\n")
    if name == "picker cached":
        with open(os.path.join(os.environ["ST_STATE"], "bench-trees")) as snapshot:
            _, rest = snapshot.read().split("\t", 1)
        with open(os.path.join(os.environ["ST_STATE"], "sidebar", "trees-v1"), "w") as snapshot:
            snapshot.write(f"{int(time.time())}\t{rest}")
    samples = []
    for _ in range(8):
        env = os.environ.copy()
        env.update(extra_env)
        start = time.perf_counter()
        result = subprocess.run([st, *args], stdout=subprocess.DEVNULL,
                                stderr=subprocess.DEVNULL, env=env, cwd=env["HOME"] if name == "bare no history" else cwd)
        if result.returncode:
            raise SystemExit(f"{name} failed: {result.returncode}")
        samples.append((time.perf_counter() - start) * 1000)
    p95 = sorted(samples)[math.ceil(len(samples) * .95) - 1]
    print(f"{name}: p50 {statistics.median(samples):.1f} ms; p95 {p95:.1f} ms; "
          f"range {min(samples):.1f}-{max(samples):.1f} ms "
          f"(8 runs, {repos} repos, {repos * branches} worktrees)")
PY
