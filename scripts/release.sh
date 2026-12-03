#!/usr/bin/env bash
set -euo pipefail

source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/package-release.sh"

# Each eligible first-parent commit after the latest published release gets a release.
# A release:skip commit is folded into the next eligible release.
# The first run begins at the commit that introduced this workflow, so older
# unreleased commits are included in that first release instead of backfilled.
# A commit that fails its checks is folded into the next release, unless it is
# the newest: otherwise one broken merge would block every release after it.
# A release:canary commit is published as a GitHub pre-release. While the newest
# release is a canary, every later commit is a canary too, until `promote` marks
# one of them stable without rebuilding it.

next_version() {
  local tag=$1 bump=$2 major minor patch
  [[ $tag =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)$ ]] || {
    printf 'invalid release tag: %s\n' "$tag" >&2
    return 1
  }
  major=${BASH_REMATCH[1]}
  minor=${BASH_REMATCH[2]}
  patch=${BASH_REMATCH[3]}
  case $bump in
    major) printf 'v%d.0.0\n' "$((major + 1))";;
    minor) printf 'v%d.%d.0\n' "$major" "$((minor + 1))";;
    patch) printf 'v%d.%d.%d\n' "$major" "$minor" "$((patch + 1))";;
    *) printf 'invalid release bump: %s\n' "$bump" >&2; return 1;;
  esac
}

# Prints 0 when $1 is newer than $2, 1 when equal, 2 when older.
compare_versions() {
  local a b i
  [[ $1 =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)$ ]] || return 3
  a=("${BASH_REMATCH[@]:1}")
  [[ $2 =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)$ ]] || return 3
  b=("${BASH_REMATCH[@]:1}")
  for i in 0 1 2; do
    ((10#${a[i]} == 10#${b[i]})) || { ((10#${a[i]} > 10#${b[i]})) && printf '0\n' || printf '2\n'; return 0; }
  done
  printf '1\n'
}

# Reads release tags on stdin and prints the newest valid one.
newest_version() {
  local tag newest=''
  while IFS= read -r tag; do
    [[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || continue
    if [[ -z $newest || $(compare_versions "$tag" "$newest") == 0 ]]; then newest=$tag; fi
  done
  [[ -n $newest ]] && printf '%s\n' "$newest"
}

choose_channel() {
  local labels=$1 base=$2 stable=$3
  if [[ $base != "$stable" ]] || grep -qxF 'release:canary' <<<"$labels"; then
    printf 'canary\n'
  else
    printf 'stable\n'
  fi
}

choose_bump() {
  local labels=$1
  if grep -qxF 'release:major' <<<"$labels"; then
    printf 'major\n'
  elif grep -qxF 'release:minor' <<<"$labels"; then
    printf 'minor\n'
  else
    printf 'patch\n'
  fi
}

check_source() {
  local src=$1 file
  # Release candidates are git archives. A few CLI compatibility checks launch
  # from the source root and need a repository, just as PR CI provides. Give
  # only this disposable snapshot its own metadata; never inherit a parent
  # checkout or change an existing repository's history/configuration.
  if [ ! -e "$src/.git" ]; then
    git -C "$src" init -q -b main || return 1
    git -C "$src" add -f --all || return 1
    git -C "$src" -c core.hooksPath=/dev/null -c user.name='Supertree release checks' \
      -c user.email=release-checks@example.invalid -c commit.gpgsign=false \
      commit -q --allow-empty -m 'Source snapshot for release checks' || return 1
  fi
  if [ -f "$src/scripts/test-local.sh" ]; then
    bash "$src/scripts/test-local.sh" || return 1
    installer_colours_match "$src"
    return
  fi
  for file in "$src/bin/st" "$src"/bin/st-lib/*.sh "$src/install.sh" "$src"/tests/*.sh "$src"/scripts/*.sh; do
    bash -n "$file" || return 1
  done
  for file in "$src"/tests/*.sh; do
    bash "$file" || return 1
  done
  installer_colours_match "$src" || return 1
  if [ -f "$src/dev" ]; then bash -n "$src/dev" || return 1; fi
  if [ -f "$src/go.mod" ]; then
    command -v go >/dev/null || { printf 'Go is required to check this release\n' >&2; return 1; }
    [ -z "$(gofmt -l "$src/cmd" "$src/internal")" ] || return 1
    go -C "$src" vet ./... || return 1
    go -C "$src" test -race ./... || return 1
  fi
}

# install.sh runs alone, so it copies colour values from the ui module by hand.
installer_colours_match() {
  awk '
    FNR == NR { if ($1 == "ui_tone") known[$3 " " $4 " " $5 " " $6 " " $7] = 1; next }
    $1 == "tone" && NF >= 7 && !(($3 " " $4 " " $5 " " $6 " " $7) in known) {
      print "install.sh colour differs from 05-ui.sh: " $0 > "/dev/stderr"; bad = 1
    }
    END { exit bad }' "$1/bin/st-lib/05-ui.sh" "$1/install.sh"
}

check_candidate() (
  local src=$1 assets=$2 version=$3 sha=$4
  # Only the release orchestration needs the write token. The archived code
  # and its tests run in this subshell with that credential removed.
  unset GH_TOKEN GITHUB_TOKEN
  check_source "$src" || return 1
  if [ -f "$src/go.mod" ]; then
    bash scripts/check-go-vulnerabilities.sh source "$src" || return 1
  fi
  package_release "$src" "$assets" "$version" "$sha" || return 1
  if [ -f "$src/scripts/package-release.sh" ] && [ -f "$src/go.mod" ]; then
    bash scripts/check-go-vulnerabilities.sh binary "$assets" || return 1
  fi
)

check_canary_assets() (
  local tag=$1 assets
  assets=$(mktemp -d) || return 1
  trap 'rm -rf -- "$assets"' EXIT
  gh release download "$tag" --dir "$assets" --pattern 'st-next-*' || return 1
  unset GH_TOKEN GITHUB_TOKEN
  bash scripts/check-go-vulnerabilities.sh binary "$assets"
)

# Marks a published canary as the stable "latest" release, keeping its assets.
promote() {
  local repo=$1 tag=$2 stable info
  [[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { printf 'invalid release tag: %s\n' "$tag" >&2; return 1; }
  git fetch --quiet origin main --tags
  info=$(gh release view "$tag" --json isDraft,isPrerelease --jq '"\(.isDraft) \(.isPrerelease)"' 2>/dev/null) || {
    printf 'release %s does not exist\n' "$tag" >&2
    return 1
  }
  [[ $info == 'false true' ]] || { printf '%s is not a published canary release\n' "$tag" >&2; return 1; }
  git merge-base --is-ancestor "$tag" origin/main || { printf '%s is not on main\n' "$tag" >&2; return 1; }
  stable=$(gh api "repos/$repo/releases/latest" --jq '.tag_name')
  [[ $(compare_versions "$tag" "$stable") == 0 ]] || {
    printf '%s is not newer than the stable release %s\n' "$tag" "$stable" >&2
    return 1
  }
  # Historical shell-only releases have no Go assets. For Go canaries, scan
  # the published artifacts against the current database before promoting.
  if git cat-file -e "$tag:scripts/package-release.sh" 2>/dev/null &&
     git cat-file -e "$tag:go.mod" 2>/dev/null; then
    check_canary_assets "$tag" || return 1
  fi
  gh release edit "$tag" --prerelease=false --latest
  printf 'Promoted %s to stable (was %s).\n' "$tag" "$stable"
}

main() {
  local repo=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}
  local base stable channel sha labels bump next tmp src assets state tagged_sha pending newest carried=''
  local active=0 released=0

  cd "$(dirname "${BASH_SOURCE[0]}")/.."

  command -v gh >/dev/null || { printf 'gh is required\n' >&2; return 1; }
  if [[ ${1:-} == promote ]]; then
    [[ $# == 2 ]] || { printf 'usage: release.sh promote vX.Y.Z\n' >&2; return 1; }
    promote "$repo" "$2"
    return
  fi
  command -v sha256sum >/dev/null || { printf 'sha256sum is required\n' >&2; return 1; }
  git fetch --quiet origin main --tags
  stable=$(gh api "repos/$repo/releases/latest" --jq '.tag_name')
  [[ $stable =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || {
    printf 'latest published release has an invalid tag: %s\n' "$stable" >&2
    return 1
  }
  # Canaries count too, so a stable release never reuses a canary's version.
  base=$( { printf '%s\n' "$stable"
    gh api --paginate "repos/$repo/releases" --jq '.[] | select(.draft | not) | .tag_name'; } | newest_version)
  git merge-base --is-ancestor "$base" origin/main || {
    printf 'latest release %s is not on main\n' "$base" >&2
    return 1
  }

  pending=$(git rev-list --first-parent --reverse "$base..origin/main")
  newest=${pending##*$'\n'}
  # On activation, skip old commits whose source did not contain this pipeline.
  while IFS= read -r sha; do
    [[ -n $sha ]] || continue
    if [[ $active == 0 ]]; then
      git cat-file -e "$sha:.github/workflows/release.yml" 2>/dev/null || continue
      active=1
    fi
    labels=$(gh api "repos/$repo/commits/$sha/pulls" \
      --jq '.[] | select(.merged_at != null) | .labels[].name')
    # Skip only this commit; retain bump requests for the next release.
    if grep -qxF 'release:skip' <<<"$labels"; then
      printf 'Skipping %s: release:skip; its changes ship with the next release.\n' "$sha"
      carried+="$(printf '%s\n' "$labels" | grep -xE 'release:(major|minor|canary)' || true)"$'\n'
      continue
    fi
    labels=$carried$labels
    bump=$(choose_bump "$labels")
    next=$(next_version "$base" "$bump")
    channel=$(choose_channel "$labels" "$base" "$stable")
    printf 'Releasing %s as %s (%s, %s)\n' "$sha" "$next" "$bump" "$channel"

    tmp=$(mktemp -d)
    src="$tmp/src"
    assets="$tmp/assets"
    mkdir -p "$src" "$assets"
    git archive "$sha" | tar -x -C "$src"
    if ! check_candidate "$src" "$assets" "$next" "$sha"; then
      rm -rf "$tmp"
      [[ $sha != "$newest" ]] || return 1
      printf 'Skipping %s: checks failed; its changes ship with the next release.\n' "$sha" >&2
      carried=$labels$'\n'
      continue
    fi
    carried=''

    # A failed upload leaves a draft; the next run resumes it with fresh assets.
    state=$(gh release view "$next" --json isDraft --jq '.isDraft' 2>/dev/null || true)
    tagged_sha=$(git rev-parse -q --verify "refs/tags/$next^{commit}" 2>/dev/null || true)
    if [[ -n $tagged_sha && $tagged_sha != "$sha" ]]; then
      printf '%s points to %s, expected %s\n' "$next" "$tagged_sha" "$sha" >&2
      return 1
    fi
    if [[ -n $state && $tagged_sha != "$sha" ]]; then
      printf 'release %s exists without its expected tag\n' "$next" >&2
      return 1
    fi
    if [[ $state == false ]]; then
      printf 'Release %s already published; continuing.\n' "$next"
    else
      if [[ $state != true ]]; then
        gh release create "$next" --target "$sha" --draft \
          --title "$next" --generate-notes --notes-start-tag "$base"
      fi
      gh release upload "$next" "$assets/"* --clobber
      if [[ $channel == canary ]]; then
        gh release edit "$next" --draft=false --prerelease --latest=false
      else
        gh release edit "$next" --draft=false --prerelease=false --latest
      fi
    fi
    [[ $channel == canary ]] || stable=$next
    base=$next
    released=$((released + 1))
    rm -rf "$tmp"
  done <<<"$pending"
  if ((released == 0)); then
    printf 'No commits pending release.\n'
  fi
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
  main "$@"
fi
