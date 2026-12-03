#!/usr/bin/env bash
# Provision the real terminal programs used by the CI integration tests.
set -euo pipefail

tools="${RUNNER_TEMP:?GitHub Actions runner temp is required}/st-test-tools"
mkdir -p "$tools"

case ${RUNNER_OS:?GitHub Actions runner OS is required} in
  Linux)
    sudo apt-get update
    sudo apt-get install -y bison build-essential libevent-dev libncurses-dev libutempter-dev neovim pkg-config
    # The Ubuntu 24.04 tmux package can lose SIGCHLD while removing a utmp
    # record. Use the upstream fix (tmux #4559) and keep utmp enabled in CI.
    tmux_version=3.6a
    tmux_sha=b6d8d9c76585db8ef5fa00d4931902fa4b8cbe8166f528f44fc403961a3f3759
    (
      build_dir=$(mktemp -d "$RUNNER_TEMP/st-tmux.XXXXXX")
      trap 'rm -rf -- "$build_dir"' EXIT
      cd "$build_dir"
      archive="tmux-$tmux_version.tar.gz"
      curl -fsSL --connect-timeout 10 --max-time 120 \
        "https://github.com/tmux/tmux/releases/download/$tmux_version/$archive" -o "$archive"
      printf '%s  %s\n' "$tmux_sha" "$archive" | sha256sum -c -
      tar -xzf "$archive"
      cd "tmux-$tmux_version"
      ./configure --enable-utempter
      make -j 2
      install -m 0755 tmux "$tools/tmux"
    )
    ;;
  macOS)
    command -v tmux >/dev/null || brew install tmux
    command -v nvim >/dev/null || brew install neovim
    ;;
  *) printf 'Unsupported CI runner: %s\n' "$RUNNER_OS" >&2; exit 1 ;;
esac

# Ubuntu's distro fzf can be older than the version required by the picker.
# Pin the same version across runners and put it ahead of any preinstalled fzf.
GOBIN="$tools" go install github.com/junegunn/fzf@v0.75.0
printf '%s\n' "$tools" >> "${GITHUB_PATH:?GitHub Actions path file is required}"

export PATH="$tools:$PATH"
tmux -V
nvim --version
"$tools/fzf" --version
