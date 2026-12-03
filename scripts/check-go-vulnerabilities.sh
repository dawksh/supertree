#!/usr/bin/env bash
# Scan Go source or the complete set of packaged release binaries.
set -euo pipefail

if [ "$#" -ne 2 ]; then
  printf 'usage: %s <source|binary> <directory>\n' "$0" >&2
  exit 2
fi

mode=$1
cd "$2"
command -v govulncheck >/dev/null || {
  printf 'govulncheck is required for the Go vulnerability checks\n' >&2
  exit 1
}

case $mode in
  source)
    go version
    GOFLAGS=-mod=readonly govulncheck ./...
    ;;
  binary)
    for target in darwin-amd64 darwin-arm64 linux-amd64 linux-arm64; do
      asset="./st-next-$target"
      if [ ! -s "$asset" ]; then
        printf 'Missing release binary: %s\n' "$asset" >&2
        exit 1
      fi
      printf 'Scanning %s\n' "$asset"
      govulncheck -mode binary "$asset"
    done
    ;;
  *) printf 'Unknown Go vulnerability scan mode: %s\n' "$mode" >&2; exit 2 ;;
esac
