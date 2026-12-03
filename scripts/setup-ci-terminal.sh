#!/usr/bin/env bash
# Provision the real terminal programs used by the CI integration tests.
set -euo pipefail

case ${RUNNER_OS:?GitHub Actions runner OS is required} in
  Linux)
    sudo apt-get update
    sudo apt-get install -y tmux neovim
    ;;
  macOS)
    command -v tmux >/dev/null || brew install tmux
    command -v nvim >/dev/null || brew install neovim
    ;;
  *) printf 'Unsupported CI runner: %s\n' "$RUNNER_OS" >&2; exit 1 ;;
esac

# Ubuntu's distro fzf can be older than the version required by the picker.
# Pin the same version across runners and put it ahead of any preinstalled fzf.
tools="${RUNNER_TEMP:?GitHub Actions runner temp is required}/st-test-tools"
GOBIN="$tools" go install github.com/junegunn/fzf@v0.75.0
printf '%s\n' "$tools" >> "${GITHUB_PATH:?GitHub Actions path file is required}"

tmux -V
nvim --version
"$tools/fzf" --version
