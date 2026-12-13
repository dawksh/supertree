#!/usr/bin/env bash
set -euo pipefail

task_repo=$(cd "$(dirname "$0")/.." && pwd)
task_tmp=$(mktemp -d)
trap 'rm -rf "$task_tmp"' EXIT
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
task_real_uname=$(command -v uname)
task_real_mv=$(command -v mv)
export HOME="$task_tmp/home" ST_TEST_ASSETS="$task_tmp/assets"
export XDG_CONFIG_HOME="$task_tmp/xdg config"
export ST_PREFIX="$task_tmp/bin" ST_CONFDIR="$task_tmp/config" ST_STATE="$task_tmp/state"
export ST_TEST_DOWNLOADS="$task_tmp/downloads" ST_TEST_CORE_STOP="$task_tmp/stopped"
export ST_VERSION=v1.2.3 ST_TEST_LATEST=v1.2.3
export ST_WINDOWS=shell ST_HARNESS=codex ST_YES=1 ST_NO_TMUX_CONF=1
export ST_RELEASE_ROOT=https://example.invalid/supertree
unset TMUX TMUX_PANE ST_CONFIG ST_WITH_NEXT ST_NEXT_SOCKET
mkdir -p "$HOME/.local/bin" "$ST_TEST_ASSETS"
for tool in tmux fzf; do
  printf '#!/bin/sh\nprintf "%%s\\n" "%s 9.0"\n' "$tool" > "$HOME/.local/bin/$tool"
  chmod +x "$HOME/.local/bin/$tool"
done
cat > "$HOME/.local/bin/curl" <<'CURL'
#!/bin/sh
output='' url=''
while [ "$#" -gt 0 ]; do
  case $1 in -o) output=$2; shift 2;; -w) shift 2;; -*) shift;; *) url=$1; shift;; esac
done
printf '%s\n' "$url" >> "$ST_TEST_DOWNLOADS"
case $url in
  */releases/latest) printf '%s/releases/tag/%s' "$ST_RELEASE_ROOT" "$ST_TEST_LATEST";;
  */SHA256SUMS) cp "${ST_TEST_SUMS:-$ST_TEST_ASSETS/SHA256SUMS}" "$output";;
  *) cp "$ST_TEST_ASSETS/${url##*/}" "$output"
     [ "${ST_TEST_INTERRUPT:-}" != "${url##*/}" ] || exit 23;;
esac
CURL
chmod +x "$HOME/.local/bin/curl"
cat > "$HOME/.local/bin/uname" <<'UNAME'
#!/bin/sh
case $1 in -s) printf '%s\n' "$ST_TEST_OS";; -m) printf '%s\n' "$ST_TEST_ARCH";; *) exit 1;; esac
UNAME
chmod +x "$HOME/.local/bin/uname"
export ST_TEST_OS=$($task_real_uname -s) ST_TEST_ARCH=$($task_real_uname -m)
tar -czf "$ST_TEST_ASSETS/st.tar.gz" -C "$task_repo/bin" st st-lib
cp "$task_repo/install.sh" "$ST_TEST_ASSETS/install.sh"
cp "$task_repo/tmux/supertree.conf" "$ST_TEST_ASSETS/supertree.conf"
make_core_assets() {
  local target
  for target in darwin-amd64 darwin-arm64 linux-amd64 linux-arm64; do
    {
      printf '#!/usr/bin/env bash\n'
      printf 'version=%q\n' "$ST_TEST_LATEST"
      cat <<'CORE'
case ${1:-} in
  --version) printf 'st-next %s (fixture)\n' "$version";;
  native) case ${2:-open} in
    installation)
      [ "${ST_TEST_NATIVE_BUSY:-0}" = 0 ] || exit 1
      printf '{"version":1,"safe_removal":true,"roots":[]}\n';;
    open) printf 'native open\n';;
    config)
      [ "${3:-}" = init ] || exit 1
      config="$XDG_CONFIG_HOME/supertree/config.toml"
      mkdir -p "$(dirname "$config")"
      [ -e "$config" ] || printf 'version = 1\n[theme]\nmotion = "off"\n' > "$config"
      printf '%s\n' "$config";;
    *) exit 1;;
  esac;;
  daemon) [ "${2:-}" = stop ] || exit 1; printf '%s\n' "$ST_STATE" >> "$ST_TEST_CORE_STOP";;
  *) printf '%s\n' "$*";;
esac
CORE
    } > "$ST_TEST_ASSETS/st-next-$target"
  done
  (cd "$ST_TEST_ASSETS" && shasum -a 256 st.tar.gz install.sh supertree.conf st-next-* > SHA256SUMS)
}
make_core_assets

# The explicit legacy install keeps the core optional on a major release.
ST_INSTALL_MODE=legacy "$task_repo/install.sh" > "$task_tmp/shell.out"
cmp -s "$ST_PREFIX/st-lib-$ST_VERSION/editor.lua" "$task_repo/bin/st-lib/editor.lua" || fail 'installer dropped the editor bridge'
cmp -s "$ST_PREFIX/st-lib-$ST_VERSION/program-theme.lua" "$task_repo/bin/st-lib/program-theme.lua" || fail 'installer dropped the program theme'
[ ! -e "$ST_PREFIX/st-lib-$ST_VERSION/st-next" ] || fail 'default install enabled the core'
! grep -q '/st-next-' "$ST_TEST_DOWNLOADS" || fail 'shell-only install fetched the core'
if "$ST_PREFIX/st" next --version > "$task_tmp/missing.out" 2>&1; then fail 'missing installed core was accepted'; fi
grep -q 'ST_WITH_NEXT=1 st repair' "$task_tmp/missing.out" || fail 'missing installed core has no repair hint'

# Platform aliases select exactly one asset. No Go compiler is used to install.
for spec in 'Darwin x86_64 darwin-amd64' 'Darwin arm64 darwin-arm64' 'Linux x86_64 linux-amd64' 'Linux aarch64 linux-arm64'; do
  set -- $spec
  export ST_TEST_OS=$1 ST_TEST_ARCH=$2
  : > "$ST_TEST_DOWNLOADS"
  ST_WITH_NEXT=1 "$task_repo/install.sh" > "$task_tmp/core.out"
  grep -q "/st-next-$3$" "$ST_TEST_DOWNLOADS" || fail "wrong asset for $1/$2"
  [ "$(grep -c '/st-next-' "$ST_TEST_DOWNLOADS")" = 1 ] || fail 'downloaded extra platforms'
  cmp -s "$ST_PREFIX/st-lib-$ST_VERSION/st-next" "$ST_TEST_ASSETS/st-next-$3" || fail 'installed a different core'
  [ "$("$ST_PREFIX/st" next --version)" = "st-next $ST_VERSION (fixture)" ] || fail 'installed command did not find its versioned core'
done

# Missing, corrupt, incompatible or mis-versioned core assets leave every
# installed release file intact, before staging replacement modules or command.
before_st=$(cksum "$ST_PREFIX/st")
before_core=$(cksum "$ST_PREFIX/st-lib-$ST_VERSION/st-next")
before_conf=$(cksum "$ST_CONFDIR/supertree.conf")
assert_unchanged() {
  [ "$(cksum "$ST_PREFIX/st")" = "$before_st" ] || fail 'failed install replaced st'
  [ "$(cksum "$ST_PREFIX/st-lib-$ST_VERSION/st-next")" = "$before_core" ] || fail 'failed install replaced core'
  [ "$(cksum "$ST_CONFDIR/supertree.conf")" = "$before_conf" ] || fail 'failed install replaced bindings'
}
mkdir "$task_tmp/blocked" "$task_tmp/blocked/st"
if ST_PREFIX="$task_tmp/blocked" ST_WITH_NEXT=1 "$task_repo/install.sh" > "$task_tmp/bad.out" 2>&1; then fail 'directory at command path accepted'; fi
grep -q 'install file path is a directory' "$task_tmp/bad.out" || fail 'blocked command path not explained'
[ -z "$(find "$task_tmp/blocked/st" -type f)" ] || fail 'blocked install wrote into command directory'
[ ! -e "$task_tmp/blocked/st-lib-$ST_VERSION" ] || fail 'blocked install wrote modules'
if ST_TEST_INTERRUPT=st-next-linux-arm64 ST_WITH_NEXT=1 "$task_repo/install.sh" > "$task_tmp/bad.out" 2>&1; then fail 'interrupted download accepted'; fi
assert_unchanged
export ST_TEST_OS=Linux ST_TEST_ARCH=riscv64
if ST_WITH_NEXT=1 "$task_repo/install.sh" > "$task_tmp/bad.out" 2>&1; then fail 'unsupported architecture accepted'; fi
grep -q 'ST_WITH_NEXT=0' "$task_tmp/bad.out" || fail 'unsupported architecture has no shell-only hint'
assert_unchanged
export ST_TEST_ARCH=aarch64
awk '$2 !~ /^st-next-/' "$ST_TEST_ASSETS/SHA256SUMS" > "$task_tmp/old-sums"
if ST_TEST_SUMS="$task_tmp/old-sums" ST_WITH_NEXT=1 "$task_repo/install.sh" > "$task_tmp/bad.out" 2>&1; then fail 'missing core asset accepted'; fi
grep -q 'does not provide st-next-linux-arm64' "$task_tmp/bad.out" || fail 'missing asset not explained'
assert_unchanged
awk '$2 == "st-next-linux-arm64" { $1="0000000000000000000000000000000000000000000000000000000000000000" } {print $1 "  " $2}' \
  "$ST_TEST_ASSETS/SHA256SUMS" > "$task_tmp/bad-sums"
if ST_TEST_SUMS="$task_tmp/bad-sums" ST_WITH_NEXT=1 "$task_repo/install.sh" > "$task_tmp/bad.out" 2>&1; then fail 'tampered core accepted'; fi
grep -q 'does not match its published checksum' "$task_tmp/bad.out" || fail 'tampered core not explained'
assert_unchanged
export ST_TEST_LATEST=v0.0.0
make_core_assets
if ST_WITH_NEXT=1 "$task_repo/install.sh" > "$task_tmp/bad.out" 2>&1; then fail 'wrong core version accepted'; fi
grep -q 'workspace core version does not match' "$task_tmp/bad.out" || fail 'wrong version not explained'
assert_unchanged
export ST_TEST_LATEST=$ST_VERSION
make_core_assets

# Retention must fail closed instead of replacing an executable whose matching
# client cannot be kept in a private, real directory.
mv "$ST_PREFIX/st-native-clients" "$task_tmp/retained-clients"
ln -s "$task_tmp/retained-clients" "$ST_PREFIX/st-native-clients"
if ST_WITH_NEXT=1 "$task_repo/install.sh" > "$task_tmp/bad.out" 2>&1; then fail 'unsafe retained-client directory accepted'; fi
assert_unchanged
rm "$ST_PREFIX/st-native-clients"
mv "$task_tmp/retained-clients" "$ST_PREFIX/st-native-clients"

# A final command replacement failure rolls back the matching versioned core.
export ST_TEST_REAL_MV=$task_real_mv
cat > "$HOME/.local/bin/mv" <<'MV'
#!/bin/sh
for arg in "$@"; do
  case $arg in */.st.install.*) exit 1;; esac
done
exec "$ST_TEST_REAL_MV" "$@"
MV
chmod +x "$HOME/.local/bin/mv"
if ST_WITH_NEXT=1 "$task_repo/install.sh" > "$task_tmp/bad.out" 2>&1; then fail 'replacement failure accepted'; fi
assert_unchanged
rm "$HOME/.local/bin/mv"
[ -z "$(find "$ST_PREFIX" -name '.st*')" ] || fail 'failed install left staged files'

# A termination after the modules move but before the command activates must
# restore the previous pair, including when both builds use the same version.
cat > "$HOME/.local/bin/mv" <<'MV'
#!/bin/sh
for arg in "$@"; do
  case $arg in
    */.st-lib.install.*)
      "$ST_TEST_REAL_MV" "$@" || exit
      kill -TERM "$PPID"
      exit;;
  esac
done
exec "$ST_TEST_REAL_MV" "$@"
MV
chmod +x "$HOME/.local/bin/mv"
if ST_WITH_NEXT=1 "$task_repo/install.sh" > "$task_tmp/interrupted.out" 2>&1; then fail 'terminated install reported success'; fi
assert_unchanged
rm "$HOME/.local/bin/mv"
[ -z "$(find "$ST_PREFIX" -name '.st*')" ] || fail 'terminated install left staged files'

# Update inherits opt-in without ST_WITH_NEXT. Repair restores a lost core and
# module directory using the third install-manifest line, before module loading.
export ST_TEST_LATEST=v1.2.4
make_core_assets
"$ST_PREFIX/st" update > "$task_tmp/update.out"
[ -x "$ST_PREFIX/st-lib-v1.2.4/st-next" ] || fail 'update dropped opt-in'
[ ! -e "$ST_PREFIX/st-lib-v1.2.3" ] || fail 'update left old modules/core'
export ST_VERSION=v1.2.4
rm -rf "$ST_PREFIX/st-lib-$ST_VERSION"
"$ST_PREFIX/st" repair > "$task_tmp/repair.out"
[ -x "$ST_PREFIX/st-lib-$ST_VERSION/st-next" ] || fail 'repair lost opt-in when modules were missing'
[ "$("$ST_PREFIX/st" next --version)" = 'st-next v1.2.4 (fixture)' ] || fail 'repair installed wrong core'

# Uninstall stops the selected state before removing its database and binary.
mkdir -p "$ST_STATE/next"
printf 'y\n' | "$ST_PREFIX/st" uninstall > "$task_tmp/uninstall.out" 2>&1
[ -f "$ST_TEST_CORE_STOP" ] || fail 'uninstall did not stop core'
grep -qxF "$ST_STATE" "$ST_TEST_CORE_STOP" || fail 'uninstall stopped a different state'
[ -d "$ST_STATE" ] && [ ! -e "$ST_PREFIX/st-lib-$ST_VERSION" ] || fail 'uninstall did not preserve the core registry or left current modules'
find "$ST_PREFIX/st-native-clients" -name st-next | read -r _ || fail 'uninstall left no matching client'

# Explicit opt-out overrides remembered choice and writes a shell-only manifest.
ST_WITH_NEXT=1 "$task_repo/install.sh" > "$task_tmp/reinstall.out"
mkdir -p "$ST_STATE-native"
if ST_TEST_NATIVE_BUSY=1 ST_WITH_NEXT=0 "$task_repo/install.sh" > "$task_tmp/opt-out-busy.out" 2>&1; then fail 'opt-out ignored live native hosts'; fi
[ -x "$ST_PREFIX/st-lib-$ST_VERSION/st-next" ] || fail 'busy opt-out removed current core'
if printf 'y\n' | ST_TEST_NATIVE_BUSY=1 "$ST_PREFIX/st" uninstall > "$task_tmp/uninstall-busy.out" 2>&1; then fail 'uninstall ignored live native hosts'; fi
[ -x "$ST_PREFIX/st" ] && [ -d "$ST_STATE-native" ] || fail 'busy uninstall removed installation or native state'
ST_WITH_NEXT=0 "$task_repo/install.sh" > "$task_tmp/opt-out.out"
[ ! -e "$ST_PREFIX/st-lib-$ST_VERSION/st-next" ] || fail 'opt-out kept the optional core'
[ "$(sed -n '3p' "$ST_PREFIX/st.install")" = 0 ] || fail 'opt-out did not clear remembered choice'
"$task_repo/install.sh" > "$task_tmp/shell-again.out"
[ ! -e "$ST_PREFIX/st-lib-$ST_VERSION/st-next" ] || fail 'auto install forgot opt-out'

# Native installs only require Git. Even known-old tmux/fzf must not be
# invoked, auto-installed, configured or reloaded.
for tool in tmux fzf; do
  printf '#!/bin/sh\nprintf "%%s\\n" %s >> "$ST_TEST_LEGACY_CALLS"\nexit 42\n' "$tool" > "$HOME/.local/bin/$tool"
done
export ST_TEST_LEGACY_CALLS="$task_tmp/legacy-calls"
printf '# untouched terminal settings\n' > "$HOME/.tmux.conf"
cp "$ST_CONFDIR/supertree.conf" "$task_tmp/bindings-before"
cp "$ST_CONFDIR/config" "$task_tmp/config-before"
ST_INSTALL_MODE=native "$ST_PREFIX/st" repair > "$task_tmp/native-install.out"
[ "$(sed -n '4p' "$ST_PREFIX/st.install")" = native ] || fail 'native install mode not recorded'
[ -x "$ST_PREFIX/st-lib-$ST_VERSION/st-next" ] || fail 'native install did not select the core'
[ "$("$ST_PREFIX/st")" = 'native open' ] || fail 'bare st did not switch to the native runtime'
[ ! -e "$ST_TEST_LEGACY_CALLS" ] || fail 'native installer invoked a legacy tool'
grep -qx '# untouched terminal settings' "$HOME/.tmux.conf" || fail 'native installer changed tmux dotfile'
cmp -s "$task_tmp/bindings-before" "$ST_CONFDIR/supertree.conf" || fail 'native installer changed legacy bindings'
cmp -s "$task_tmp/config-before" "$ST_CONFDIR/config" || fail 'native installer changed legacy config'
! grep -q '^ST_RUNTIME=' "$ST_CONFDIR/config" || fail 'native install rewrote legacy runtime settings'
grep -q 'st native' "$task_tmp/native-install.out" || fail 'native install has no first-use command'
# A partial manifest still recovers the selected mode from versioned modules.
head -3 "$ST_PREFIX/st.install" > "$task_tmp/partial-manifest"
cp "$task_tmp/partial-manifest" "$ST_PREFIX/st.install"
printf 'if (\n' > "$ST_CONFDIR/config"
cp "$ST_CONFDIR/config" "$task_tmp/broken-legacy-config"
"$ST_PREFIX/st" repair > "$task_tmp/native-repair.out"
[ "$(sed -n '4p' "$ST_PREFIX/st.install")" = native ] || fail 'repair forgot native installation mode'
cmp -s "$task_tmp/broken-legacy-config" "$ST_CONFDIR/config" || fail 'native repair modified malformed legacy config'
[ -z "$(find "$ST_CONFDIR" -name 'config.broken.*')" ] || fail 'native repair backed up legacy config'
[ ! -e "$ST_TEST_LEGACY_CALLS" ] || fail 'native repair invoked a legacy tool'

# The usual latest installer selects native and initializes the XDG config on a
# clean v1 prefix, even with legacy dependencies unavailable.
export ST_PREFIX="$task_tmp/fresh-bin" ST_CONFDIR="$task_tmp/fresh-config"
export XDG_CONFIG_HOME="$task_tmp/fresh xdg"
ST_VERSION=latest ST_NATIVE_CONFIG="$task_tmp/custom.toml" "$task_repo/install.sh" > "$task_tmp/fresh.out"
[ "$(sed -n '4p' "$ST_PREFIX/st.install")" = native ] || fail 'fresh v1 selected the legacy runtime'
[ "$(ST_CONFIG="$task_tmp/no-legacy-config" "$ST_PREFIX/st")" = 'native open' ] ||
  fail 'bare st did not launch the installed native runtime'
theme="$XDG_CONFIG_HOME/supertree/config.toml"
grep -qxF '[theme]' "$theme" || fail 'fresh v1 did not create a theme config'
[ ! -e "$task_tmp/custom.toml" ] || fail 'installer wrote the runtime config override'
[ ! -e "$ST_CONFDIR/config" ] && [ ! -e "$ST_CONFDIR/supertree.conf" ] ||
  fail 'fresh native installation wrote legacy files'
printf 'version = 1\n[theme]\nname = "light"\n' > "$theme"
"$task_repo/install.sh" > "$task_tmp/fresh-again.out"
grep -qxF 'name = "light"' "$theme" || fail 'native reinstall replaced theme customization'
[ ! -e "$ST_TEST_LEGACY_CALLS" ] || fail 'fresh native install invoked a legacy tool'
printf 'ok: optional core platforms, checksums, retention, failures, update, repair, guarded uninstall/opt-out and native-only installation\n'
