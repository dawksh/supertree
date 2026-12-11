# Releases

[← SuperTree](../README.md)

This is the maintainer reference for packaging and publication. For installing or updating the command, see [Installation](installation.md).

## Go native launch policy

The Go native multiplexer will launch with a **major version bump**. Apply
`release:major` to the launch PR; a minor or patch release does not satisfy this
decision. Promoting a minor-version canary does not turn it into the major launch.
The release tooling already supports the required bump (for example, v0.x.y → v1.0.0).

Fresh v1 installations select native mode and create a starter configuration.
Existing installations preserve their runtime on update. The README retains
the pinned tmux/fzf install command. The standing release decision is also
recorded in [AGENTS.md](../AGENTS.md#release-policy).

## Native launch acceptance

Publish the launch candidate as a major canary with both `release:major` and
`release:canary`. Record its commit and `SHA256SUMS` before acceptance. Run the required
CI checks and use those exact assets for installation and upgrade tests. Record
the OS, architecture, terminal, harness version, duration and result for each
run. Rebuilds need their own acceptance record. Promote the accepted tag to
stable without rebuilding.

- Exercise macOS (cmux and WezTerm), Linux, and SSH with an actual harness,
  unsaved editor buffers and long-running programs. Over several hours, switch
  worktrees, resize, borrow and return terminals, reload configuration, detach,
  reconnect and restart control. Check program identities, responsiveness and
  resource growth. The [automated workload](native-performance.md) complements
  these interactive runs.
- Run the opt-in [native agent workflow](native-agent-workflows.md) from the
  installed candidate. Load the shipped skill into a supported harness. Give
  it a scoped grant, create a worktree from an explicit base, and delegate work
  there through the harness or an allowlisted terminal recipe. Open the
  worktree with Option-w and read its handoff from the action palette. Revoke
  the grant and check that tool access ends while the handoff and any running
  programs remain available. Confirm that ordinary workspace opens leave the
  agent tools disabled.
- In isolated installations, upgrade from pinned v0.4.38, then update between
  distinct native builds with a live host. Reattach using the retained client.
  Check interrupted replacement, storage and permission errors, stale endpoint
  recovery, and explicit restart after host loss.
- Verify the planned default and [legacy fallback](installation.md) on each
  supported platform before approving the major release.

## Packaging and automation

Pull requests to `main` run Go and shell tests on Ubuntu and macOS with tmux,
Neovim and a pinned fzf. Linux release and CI checks use a checksum-pinned tmux
build with the [child-exit fix](https://github.com/tmux/tmux/commit/fa5f3cef3d651b0eb9abfa77fc37ccade81679b5).
CI uses the Go toolchain pinned in `.go-version`,
scans source with `govulncheck`, and verifies the checksums and scans all four
cross-built release binaries. The Go 1.26 release toolchain supports macOS 12
and later. Review the native platform requirements when updating the Go pin
and keep it current with supported security patches.
A merge to `main` triggers the release workflow, which checks
each candidate with the shell suite, Go vet, Go race tests and the Go vulnerability
scanner before uploading any assets. It
publishes `install.sh`, `st.tar.gz`, a legacy upgrade entrypoint named `st`,
`supertree.conf`, four standalone core binaries, and `SHA256SUMS` as a GitHub
Release. The core asset names are `st-next-darwin-amd64`, `st-next-darwin-arm64`,
`st-next-linux-amd64`, and `st-next-linux-arm64`. All binaries are built with
CGO disabled and include the release version and commit. The shell archive
contains no platform binaries and remains compatible with older upgraders.
Historical commits predating core packaging produce shell assets only.
`st update` sees the new release automatically.

Build the same assets locally without tagging or uploading:

```sh
./dev package                         # working tree; version dev; .dev/releases
bash scripts/package-release.sh /tmp/st-release v0.0.0-test
(cd /tmp/st-release && shasum -a 256 -c SHA256SUMS)
```

These commands require Go and overwrite generated assets in the selected output
directory. Release publication builds from the exact archived Git commit.

Each merged pull request gets a patch version by default. Add the
`release:minor` or `release:major` label before merging to request a larger
version bump. If both are present, major takes precedence. Use a single-commit
rebase merge, squash merge, or merge commit, so each pull request produces one
commit on the first-parent history of `main`. Rebasing a multi-commit pull request
can produce a separate release for each commit.

Add `release:skip` before merging to defer that commit's release; its changes
ship with the next non-skipped release. Consecutive skipped merges accumulate,
and a skipped latest commit remains unreleased on retries or manual workflow
runs. Any `release:minor` or `release:major` on a skipped merge carries forward
(with major taking precedence), but `release:skip` applies only to that merge.
Keep these labels on merged pull requests until their changes are released,
since the catch-up job reads them again on each run.

### Stable and canary

Add `release:canary` before merging to publish that commit as a canary: a
GitHub pre-release with a normal version such as `v0.5.0`. The stable release
(GitHub's "Latest") does not move. While the newest release is a canary, every
later merge is also published as a canary, with or without the label.

To make a canary stable, run the Release workflow by hand with its tag:

```sh
gh workflow run release.yml -f promote=v0.5.0
```

Promotion marks that exact release as "Latest" without rebuilding it. It
refuses a tag that is not a published canary on `main`, or that is not newer
than the current stable release. For canaries with native assets, promotion
also rescans the four published binaries against the current Go vulnerability
database. Once the newest canary is promoted, unlabeled
merges are stable again; promoting an older canary leaves the newer ones as
canaries.

Installs follow stable by default. Pick canary with `ST_CHANNEL=canary` on the
install command, or with `st update --channel canary`. Canary installs the
newest release of either kind. The choice is saved in
`~/.config/supertree/channel` (under `ST_CONFDIR`), and `st version` shows it.
Releases before channels ignore `ST_CHANNEL`, so use the [installation command](installation.md#install)
with `ST_CHANNEL=canary` once a channel-aware installer is the stable release.

The release job catches up on any merges that happen while a prior release is
running. The first automated release includes changes since the last manual
release.

In GitHub repository settings, require pull requests and the `Shell tests
(ubuntu-latest)`, `Shell tests (macos-latest)`, `Go tests (ubuntu-latest)`, and
`Go tests (macos-latest)` checks for `main`. Disable
direct pushes and rebase merging to preserve one release per merged pull
request. Create the optional `release:minor`, `release:major`,
`release:skip`, and `release:canary` labels in the repository. The release workflow uses the
repository's `GITHUB_TOKEN`; no separate release token is needed.
