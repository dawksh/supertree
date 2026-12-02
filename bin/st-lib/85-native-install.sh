# shellcheck shell=bash
# Also sourced by the standalone installer after verifying the shell archive.

native_install_has_state() { # legacy state root
  local state=$1
  if [ -d "$state" ]; then state=$(cd "$state" && pwd -P) || return 0; fi
  [ -e "$state-native" ] || [ -L "$state-native" ] ||
    [ -e "$state/native-roots" ] || [ -L "$state/native-roots" ] ||
    { [ -n "${ST_NATIVE_STATE:-}" ] && { [ -e "$ST_NATIVE_STATE" ] || [ -L "$ST_NATIVE_STATE" ]; }; }
}

native_install_check() { # core binary, legacy state, optional --check-removal
  local binary=$1 state=$2 prefix candidate
  shift 2
  native_install_has_state "$state" || return 0
  if [ ! -x "$binary" ]; then
    prefix=${binary%/*}; prefix=${prefix%/*}
    for candidate in "$prefix"/st-native-clients/*/st-lib-*/st-next; do
      [ -x "$candidate" ] || continue
      binary=$candidate
      break
    done
  fi
  [ -x "$binary" ] || {
    printf 'st: native state exists but its client is missing; preserve the installation and restore its matching core first\n' >&2
    return 1
  }
  ST_STATE="$state" "$binary" native installation "$@"
}

# Retain the complete matching command/modules, including same-version repairs.
# Never prune these automatically: even a stopped host can own versioned receipts.
native_install_retain() { # prefix, installed version
  local prefix=$1 version=$2 archive staged
  [ -n "$version" ] && [ -x "$prefix/st-lib-$version/st-next" ] || return 0
  archive="$prefix/st-native-clients"
  [ ! -L "$archive" ] || { printf 'st: retained client directory cannot be a symlink\n' >&2; return 1; }
  mkdir -p "$archive" || return 1
  chmod 0700 "$archive" || return 1
  staged=$(mktemp -d "$archive/.client.XXXXXX") || return 1
  if ! cp "$prefix/st" "$staged/st" ||
     ! cp -R "$prefix/st-lib-$version" "$staged/st-lib-$version"; then
    rm -rf -- "$staged"
    return 1
  fi
  if [ -f "$prefix/st.install" ]; then
    if ! cp "$prefix/st.install" "$staged/st.install"; then rm -rf -- "$staged"; return 1; fi
  fi
  archive="$archive/$version-${staged##*.}"
  if ! mv "$staged" "$archive"; then rm -rf -- "$staged"; return 1; fi
  printf 'st: retained matching native client: %s/st\n' "$archive" >&2
}
