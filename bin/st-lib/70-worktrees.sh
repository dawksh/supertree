# shellcheck shell=bash
# supertree worktrees module

cmd_new() {
  local branch="" base="" bare=0 repo_arg="" sess
  while [ $# -gt 0 ]; do
    case $1 in
      --from) base=$2; shift 2;;
      --repo) repo_arg=$2; shift 2;;
      --bare) bare=1; shift;;
      -*) die "unknown flag: $1";;
      *) branch=$1; shift;;
    esac
  done
  [ -n "$branch" ] || die "usage: st new <branch> [--from <base>] [--bare]"
  create_tree "$branch" "$base" "$repo_arg" "$bare"
  if [ "$bare" = 0 ]; then
    bootstrap "$created_main" "$created_dir" "$created_repo" "$branch" "$created_idx"
    sess=$(tree_session "$created_repo" "$branch")
    [ -n "$sess" ] || die "cannot find a session name for $branch"
    build_session "$sess" "$created_dir"
    attach "$sess"
  else
    info "bare: skipped deps, env and agent"
    printf '%s\n' "$created_dir"
  fi
}

# Resolves and creates (or reuses) the branch's worktree without bootstrapping
# or opening it. Results are in created_main, created_repo, created_dir, created_idx.
create_tree() { # branch base repo bare [new-only] [expected path] [receipt] [pinned base]
  local branch=$1 base=$2 repo_arg=$3 bare=$4 new_only=${5:-0}
  local expected=${6:-} receipt=${7:-} pinned=${8:-}
  local main repo slug dir idx existing stale
  main=$(require_repo "${repo_arg:-.}")
  if [ "$new_only" = 1 ]; then
    git check-ref-format --branch "$branch" >/dev/null 2>&1 || die "invalid branch: $branch"
    if git -C "$main" show-ref --verify --quiet "refs/heads/$branch"; then
      die "branch already exists: $branch; inspect it instead of replaying creation"
    fi
  fi
  repo=$(repo_key "$main")
  slug=$(branch_key "$branch")
  dir=$(short_tree_dir "$repo" "$slug")
  [ -z "$expected" ] || [ "$dir" = "$expected" ] || die 'worktree path changed since planning'
  [ "$bare" = 1 ] || prepare_repo_config "$main" "$receipt"
  register_repo "$main"

  if [ "$new_only" = 0 ] && [ -n "$base" ] && git -C "$main" show-ref --verify --quiet "refs/heads/$branch"; then
    info "$branch already exists; ignoring --from $base"
  fi
  existing=$(branch_worktree "$main" "$branch" || true)
  if [ -n "$existing" ]; then
    [ "$new_only" = 0 ] || die "worktree already exists: $branch"
    [ "$existing" != "$main" ] || die "$branch is the main checkout ($main); use 'st go'"
    managed_tree "$main" "$branch" "$existing" "$repo" "$slug" ||
      die "$branch is already checked out outside supertree: $existing"
    dir=$existing
    info "worktree already exists: $(basename "$main")/$branch"
  else
    # Clears only that record; git refuses to add the branch while it is registered.
    # https://git-scm.com/docs/git-worktree#Documentation/git-worktree.txt-remove
    while IFS= read -r stale; do
      [ -n "$stale" ] || continue
      git -C "$main" worktree remove "$stale" || die "cannot clear missing worktree: $stale"
      info "cleared missing worktree: $stale"
    done <<< "$(stale_branch_worktrees "$main" "$branch")"
    [ ! -e "$dir" ] && [ ! -L "$dir" ] || die "path already exists: $dir"
    mkdir -p "$(dirname "$dir")"
    if git -C "$main" show-ref --verify --quiet "refs/heads/$branch"; then
      [ "$new_only" = 0 ] || die "branch already exists: $branch"
      git -C "$main" worktree add -q "$dir" "$branch"
    else
      if [ -n "$receipt" ]; then
        base=$(pre_create "$main" "$branch" "$base" 4>&- 5>&- 6>&-) || die "pre-create hook failed; no worktree created"
      else
        base=$(pre_create "$main" "$branch" "$base") || die "pre-create hook failed; no worktree created"
      fi
      base=${pinned:-$base}
      case $base in -*) die "invalid base: $base";; esac
      [ -z "$base" ] || git -C "$main" rev-parse --verify --quiet "$base^{commit}" >/dev/null ||
        die "unknown base: $base; no worktree created"
      if [ -n "$receipt" ]; then
        create_receipted_worktree "$main" "$dir" "$branch" "$base" "$receipt"
      else
        git -C "$main" worktree add -q -b "$branch" "$dir" ${base:+"$base"}
      fi
    fi
  fi

  # A bare creation may never change the tmux session list.
  if [ -d "$ST_STATE/sidebar" ]; then : > "$ST_STATE/sidebar/stale"; fi
  local old_repo old_slug
  old_repo=$(basename "$main")
  old_slug=$(slugify "$branch")
  if [ "$dir" -ef "$(tree_dir "$old_repo" "$old_slug")" ] &&
     [ -f "$ST_STATE/idx/$old_repo/$old_slug" ] &&
     [ ! -f "$ST_STATE/idx/$repo/$slug" ]; then
    mkdir -p "$ST_STATE/idx/$repo"
    cp "$ST_STATE/idx/$old_repo/$old_slug" "$ST_STATE/idx/$repo/$slug"
  fi
  idx=$(tree_index "$repo" "$slug" "$old_repo")
  created_main=$main created_repo=$repo created_dir=$dir created_idx=$idx
}

# Git writes the lock reason into the new registration before checkout and
# keeps it even if its post-checkout hook fails. Replace that proof with a
# permanent receipt marker before dropping our temporary Git lock.
create_receipted_worktree() {
  local main=$1 dir=$2 branch=$3 base=$4 receipt=$5 admin commit status=0
  local reason="st-native-create ${receipt##*/}"
  commit=$(git -C "$main" rev-parse --verify --end-of-options "$base^{commit}") ||
    die "unknown base after pre-create hook: $base"
  printf '%s\n' "$commit" > "$receipt/base.tmp"
  mv -f "$receipt/base.tmp" "$receipt/base"
  git -C "$main" worktree add -q --lock --reason "$reason" -b "$branch" "$dir" "$commit" 4>&- 5>&- 6>&- ||
    status=$?
  if [ -f "$dir/.git" ]; then
    admin=$(git -C "$dir" rev-parse --absolute-git-dir)
    if [ -f "$admin/locked" ] && [ "$(cat "$admin/locked")" = "$reason" ]; then
      printf '%s\n' "${receipt##*/}" > "$admin/st-native-create.tmp"
      mv -f "$admin/st-native-create.tmp" "$admin/st-native-create"
      git -C "$main" worktree unlock "$dir"
    fi
  fi
  return "$status"
}

# For the native client: create and bootstrap without tmux or prompts. Stdout
# carries only the worktree path, printed once it exists; a non-zero exit with
# a path means setup failed and the worktree was kept.
cmd_create() {
  local branch="" base="" repo_arg="" new_only=0 plan=0 trust=0 expected="" receipt="" pinned=""
  exec 3>&1 1>&2 </dev/null
  while [ $# -gt 0 ]; do
    case $1 in
      --new-only) new_only=1; shift;;
      --plan) plan=1; shift;;
      --trust-status) trust=1; shift;;
      --expected-path) expected=$2; shift 2;;
      --receipt) receipt=$2; shift 2;;
      --base-commit) pinned=$2; shift 2;;
      --from) base=$2; shift 2;;
      --repo) repo_arg=$2; shift 2;;
      -*) die "unknown flag: $1";;
      *) branch=$1; shift;;
    esac
  done
  if [ "$plan" = 1 ] || [ "$trust" = 1 ]; then
    local main
    main=$(require_repo "${repo_arg:-.}")
    if [ "$trust" = 1 ]; then
      if [ ! -f "$main/.supertree" ]; then printf 'unconfigured\n' >&3
      elif config_trusted "$main" "$main/.supertree"; then printf 'trusted\n' >&3
      else printf 'needs_review\n' >&3; fi
      return
    fi
    git -C "$main" check-ref-format --branch "$branch" >/dev/null 2>&1 || die 'invalid branch'
    printf '%s\n' "$(short_tree_dir "$(repo_key "$main")" "$(branch_key "$branch")")" >&3
    return
  fi
  [ -n "$branch" ] || die "usage: st _create <branch> [--from <base>] [--repo <path>]"
  if [ -n "$receipt" ]; then
    [ "$new_only" = 1 ] && [ -n "$expected" ] && [ -n "$base" ] && [ -d "$receipt" ] || die 'invalid create receipt'
    # Publish completion even when bootstrap exits with a failure. The parent
    # daemon can disappear while this shell finishes an already issued create.
    st_create_receipt=$receipt
    trap 'create_receipt_exit "$?" "$st_create_receipt"' EXIT
  fi
  create_tree "$branch" "$base" "$repo_arg" 0 "$new_only" "$expected" "$receipt" "$pinned"
  printf '%s\n' "$created_dir" >&3
  # Setup and hooks must not inherit the path channel; a background job that
  # kept it open would make the caller wait forever.
  exec 3>&-
  if [ -n "$receipt" ]; then
    bootstrap "$created_main" "$created_dir" "$created_repo" "$branch" "$created_idx" 4>&- 5>&- 6>&-
  else
    bootstrap "$created_main" "$created_dir" "$created_repo" "$branch" "$created_idx"
  fi
}

create_receipt_exit() {
  local code=$1 receipt=$2
  rm -f "${trusted_config_snapshot:-}"
  printf '%s\n' "$code" > "$receipt/exit.tmp"
  mv -f "$receipt/exit.tmp" "$receipt/exit"
}

cmd_trust() {
  local main file show=0 snapshot
  case ${1:-} in --show) show=1; shift;; esac
  [ $# -eq 0 ] || die "usage: st trust [--show]"
  main=$(require_repo .)
  file="$main/.supertree"
  [ -f "$file" ] || die "no .supertree in $main"
  if [ "$show" = 1 ]; then trust_view "$main" "$file"; return 0; fi
  # Trust exactly the bytes fingerprinted, even if the file changes meanwhile.
  snapshot=$(mktemp)
  cp "$file" "$snapshot"
  trust_config "$main" "$snapshot"
  rm -f "$snapshot"
  ui_ok trusted "$(ui_path "$file"); changes will require trusting it again"
}

cmd_ls() {
  local rows
  rows=$(tree_rows --git | order_by_repo)
  if [ ! -t 1 ]; then
    [ -z "$rows" ] || printf '%s\n' "$rows" | awk -F '\t' '{
      open = $1 != "closed"
      print $3 "/" $4 "\t" (open ? "open" : "closed") "\t" (open ? $1 : "-") "\t" \
        ($9 > 0 ? "modified" : "clean") "\t" $5
    }'
    return 0
  fi
  [ -n "$rows" ] || { ui_info "no trees yet — run st new <branch> inside a repo"; return 0; }
  ls_grid "$rows"
}

ls_grid() {
  local rows=$1 width=14 group='' main mark_width changes changes_color changes_width
  local status repo rname branch kind path sess rank dirty unpushed
  local total=0 need=0 run=0 finished=0 closed=0
  while IFS=$'\t' read -r status repo rname branch kind path sess rank dirty unpushed; do
    [ $(( ${#branch} + 4 )) -le "$width" ] || width=$(( ${#branch} + 4 ))
  done <<ROWS
$rows
ROWS

  while IFS=$'\t' read -r status repo rname branch kind path sess rank dirty unpushed; do
    if [ "$repo" != "$group" ]; then
      group=$repo
      main=$(main_worktree "$path")
      printf '  %s%s%s%s  %s%s\n' "$UI_REPO$UI_B" "$rname" "$UI_R" "$UI_DIM" "$(ui_path "${main:-$path}")" "$UI_R"
    fi
    printf '    %s%s%s%s' "$(ui_status "$status" 11)" "$UI_B" "$branch" "$UI_R"
    mark_width=0
    if [ "$kind" = main ]; then
      printf ' %s%s%s' "$UI_DIM" "$G_MAIN" "$UI_R"
      mark_width=2
    fi
    printf '%*s' $(( width - ${#branch} - mark_width )) ''
    if [ "$dirty" -gt 0 ]; then
      changes="$G_DIRTY$dirty" changes_color=$UI_WARN changes_width=$((1 + ${#dirty}))
    else
      changes=clean changes_color=$UI_DIM changes_width=5
    fi
    if [ "$unpushed" -eq 0 ]; then
      printf '%s%s%s\n' "$changes_color" "$changes" "$UI_R"
    else
      printf '%s%s%s%*s%s%s%s%s\n' "$changes_color" "$changes" "$UI_R" $((6 - changes_width)) '' \
        "$UI_WARN" "$G_AHEAD" "$unpushed" "$UI_R"
    fi
    total=$((total + 1))
    case $status in
      input) need=$((need + 1));;
      running) run=$((run + 1));;
      done) finished=$((finished + 1));;
      *) closed=$((closed + 1));;
    esac
  done <<ROWS
$rows
ROWS

  printf '\n  %s%s trees%s' "$UI_DIM" "$total" "$UI_R"
  [ "$need" = 0 ] || printf '%s · %s%s %s need you%s' "$UI_DIM" "$UI_IN" "$G_IN" "$need" "$UI_R"
  [ "$run" = 0 ] || printf '%s · %s%s %s%s' "$UI_DIM" "$UI_RUN" "$G_RUN" "$run" "$UI_R"
  [ "$finished" = 0 ] || printf '%s · %s%s %s' "$UI_DIM" "$UI_R" "$G_DONE" "$finished"
  [ "$closed" = 0 ] || printf '%s · %s closed%s' "$UI_DIM" "$closed" "$UI_R"
  printf '\n'
}

cmd_status() {
  local s all trees
  trees=$(list_trees)
  all=$(printf '%s\n' "$trees" | cut -f4)
  if [ $# -gt 0 ]; then
    s=$(resolve_session "$1" "$trees") || ui_fail "no tree matching: $1" "st ls  ·  M-w"
  elif [ -n "${TMUX:-}" ]; then
    s=$(current_session)
    case $'\n'"$all"$'\n' in
      *$'\n'"$s"$'\n'*) ;;
      *) die "$s is not a supertree session";;
    esac
  else
    die "usage: st status <tree>  (omit tree inside tmux)"
  fi
  if [ -t 1 ]; then
    printf '%s  %s\n' "$(label_for_session "$s" "$trees")" "$(ui_status "$(agent_status "$s")")"
    return 0
  fi
  printf '%s\t%s\n' "$(label_for_session "$s" "$trees")" "$(agent_status "$s")"
}

cmd_rm() {
  local branch="" force=0 yes=0 repo_arg="" check=0 native=0
  while [ $# -gt 0 ]; do
    case $1 in
      --force|-f) force=1; shift;;
      --yes|-y) yes=1; shift;;
      # --check runs the guards and stops before anything is removed.
      --check) check=1; shift;;
      # --native (used by st native) refuses instead of closing a tmux session,
      # because its confirmation only listed native programs.
      --native) native=1; shift;;
      --repo) repo_arg=$2; shift 2;;
      *) branch=$1; shift;;
    esac
  done
  [ -n "$branch" ] || die "usage: st rm <branch> [--force] [--yes]"

  local main repo slug dir sess report current old_sess current_sess='' label fate
  main=$(require_repo "${repo_arg:-.}")
  repo=$(repo_key "$main")
  slug=$(branch_key "$branch")
  dir=$(branch_worktree "$main" "$branch" || true)
  [ -n "$dir" ] && managed_tree "$main" "$branch" "$dir" "$repo" "$slug" || die "no managed worktree for $branch"
  sess=$(tree_session "$repo" "$branch")
  [ -d "$dir" ] || die "no worktree for $branch at $dir"
  [ "$dir" != "$main" ] || die "cannot remove the main worktree"
  local old_repo old_slug
  old_repo=$(basename "$main")
  old_slug=$(slugify "$branch")
  old_sess=$(sess_name "$old_repo" "$old_slug")
  if [ "$old_sess" != "$sess" ] &&
     [ "$dir" -ef "$(tree_dir "$old_repo" "$old_slug")" ] &&
     tmux has-session -t "=$old_sess" 2>/dev/null; then
    die "an older session for $branch is still open; close it before removing the tree"
  fi
  if [ "$native" = 1 ] && [ -n "$sess" ] && tmux has-session -t "=$sess" 2>/dev/null; then
    die "$branch has an open tmux session; close it with 'st down $branch' first"
  fi

  check_removal_state "$dir" "$branch"
  label="$old_repo/$branch"
  report=$(tree_dirty_report "$dir") || die "$report"
  if [ "$force" = 0 ] && [ -n "$report" ]; then
    if [ "$UI_ROWS" = 1 ]; then
      ui_title "$label has work that exists only here"
      show_unsaved_work "$dir"
      printf '\n' >&2
    else
      printf '%s\n' "$report" >&2
    fi
    # Exit 3 tells the picker this refusal can be overridden with force.
    ui_fail "refusing to remove $branch — commit/push, or pass --force" "st rm $branch --force" 3
  fi
  [ "$check" = 0 ] || return 0
  native_guard "$dir"

  fate=keep
  if branch_merged "$main" "$branch"; then fate=delete; fi
  if [ "$UI_ROWS" = 1 ]; then
    ui_title "Remove $label"
    ui_info session close
    ui_info checkout "remove $(ui_path "$dir")"
    if [ "$fate" = delete ]; then ui_info branch "delete (merged)"
    else ui_info branch "keep (not merged)"; fi
    if [ "$force" = 1 ] && [ -n "$report" ]; then
      show_unsaved_work "$dir"
      ui_warn lost "these changes and commits go away for good"
      ui_type_confirm "$branch" || ui_abort
    elif [ "$yes" = 0 ]; then
      ui_ask 'proceed?' n || ui_abort
    fi
  else
    printf 'will remove:\n  tree      %s\n  session   close\n  checkout  remove\n  branch    %s\n' "$label" "$fate" >&2
    [ "$yes" = 1 ] || ui_ask 'proceed?' n || die "aborted"
  fi

  current=$(branch_worktree "$main" "$branch" || true)
  [ "$current" = "$dir" ] || die "worktree for $branch changed; refusing to remove $dir"

  [ "$native" = 1 ] || [ -z "${TMUX:-}" ] || current_sess=$(current_session)
  if [ "$force" = 1 ]; then git -C "$main" worktree remove --force "$dir"
  else git -C "$main" worktree remove "$dir"; fi
  if [ -n "$sess" ] && [ "$native" = 0 ]; then
    evacuate_clients "$sess"
    # Killing our own session kills this process, so close it only after cleanup.
    if [ "$sess" != "$current_sess" ]; then tmux kill-session -t "=$sess" 2>/dev/null || true; fi
  fi
  git -C "$main" branch -d "$branch" >/dev/null 2>&1 || ui_warn branch "$branch kept (not merged)"
  clear_tree_state "$repo" "$slug" "$sess"
  ui_ok removed "$(basename "$main")/$branch"
  if [ -n "$sess" ] && [ "$native" = 0 ] && [ "$sess" = "$current_sess" ]; then tmux kill-session -t "=$sess" 2>/dev/null || true; fi
}

# Programs started by `st native` live outside tmux; removing their checkout
# would strand them in a deleted directory. Older st-next builds lack the guard.
native_guard() { # dir
  local binary=$st_bin_dir/st-next out
  [ "$ST_VERSION" = dev ] || binary=$st_lib_dir/st-next
  [ -x "$binary" ] || return 0
  out=$(ST_STATE=$ST_STATE "$binary" native guard --directory "$1" 2>&1) && return 0
  case $out in
    *'native guard: '*) die "${out#*native guard: }";;
  esac
  return 0
}

# Check before stopping native programs. A locked tree would refuse the
# eventual Git removal, and removing a rebase would lose its reflog.
check_removal_state() {
  local git_dir
  git_dir=$(git -C "$1" rev-parse --absolute-git-dir 2>/dev/null) || die "cannot inspect Git state for $2"
  [ ! -e "$git_dir/locked" ] || die "$2 is locked; unlock the worktree before removing it"
  if [ -e "$git_dir/rebase-merge" ] || [ -e "$git_dir/rebase-apply" ] || [ -e "$git_dir/BISECT_START" ]; then
    die "$2 is mid rebase or bisect; finish or abort it first"
  fi
}

# Picker and sidebar rows carry a tree's path, not its branch.
remove_tree_at() { # dir [--force] [--yes]
  local dir=$1 branch main
  [ -d "$dir" ] || ui_fail "already removed: $(ui_path "$dir")"
  main=$(main_worktree "$dir")
  branch=$(tree_branch "$dir")
  [ -n "$branch" ] ||
    ui_fail "$(basename "$dir") is a detached checkout, not a tree st can delete" "git -C $(ui_path "$main") worktree remove $(ui_path "$dir")"
  [ "$dir" != "$main" ] ||
    ui_fail "$(basename "$main")/$branch $G_MAIN is the main checkout and can't be deleted" "st down $branch  to close its session"
  cmd_rm "$branch" --repo "$main" "${@:2}"
}

# Same test as `git branch -d`: merged into its upstream, or into HEAD when it
# has none. https://git-scm.com/docs/git-branch#Documentation/git-branch.txt--d
branch_merged() {
  local main=$1 branch=$2 target
  target=$(git -C "$main" rev-parse --abbrev-ref "$branch@{u}" 2>/dev/null) || target=HEAD
  git -C "$main" merge-base --is-ancestor "refs/heads/$branch" "$target" 2>/dev/null
}

show_unsaved_work() {
  local dir=$1 dirty unpushed n
  dirty=$(git -C "$dir" status --porcelain 2>/dev/null || true)
  unpushed=$(unpushed_log "$dir")
  if [ -n "$dirty" ]; then
    n=$(printf '%s\n' "$dirty" | wc -l | tr -d ' ')
    ui_warn uncommitted "$n file$([ "$n" = 1 ] || printf s)"
    printf '%s\n' "$dirty" | ui_list 5
  fi
  if [ -n "$unpushed" ]; then
    n=$(printf '%s\n' "$unpushed" | wc -l | tr -d ' ')
    ui_warn unpushed "$n commit$([ "$n" = 1 ] || printf s)"
    printf '%s\n' "$unpushed" | ui_list 5
  fi
}

tree_dirty_report() {
  local dir=$1 dirty unpushed
  # The picker also treats a nonempty report as a reason to skip this tree.
  if ! dirty=$(git -C "$dir" status --porcelain 2>/dev/null) ||
     ! unpushed=$(checked_unpushed_log "$dir" %s); then
    printf 'cannot check for uncommitted or unpushed work in %s\n' "$dir"
    return 1
  fi
  [ -z "$dirty" ] || printf 'uncommitted changes:\n%s\n' "$dirty"
  [ -z "$unpushed" ] || printf 'unpushed commits:\n%s\n' "$unpushed"
}

clear_tree_state() {
  local repo=$1 slug=$2 sess=$3
  rm -f "$ST_STATE/idx/$repo/$slug" "$ST_STATE/seen/$repo/$slug" "$ST_STATE/seen/$repo/$slug".*
  [ ! -f "$ST_STATE/recent" ] || rewrite_recent "$sess" 0
  if declare -F sidebar_forget >/dev/null; then sidebar_forget "$sess"; fi
}

cmd_remove_all() {
  local force=0 root dir main branch sess repo slug current other found tmp j trees
  local current_sess='' close_current=0
  local -a dirs=() mains=() branches=() sessions=() kinds=()
  case ${1:-} in --force|-f) force=1; shift;; esac
  [ $# -eq 0 ] || die "usage: st remove all [--force]"
  [ -d "$ST_WORKTREE_ROOT" ] || { info "no worktrees under $ST_WORKTREE_ROOT"; return 0; }
  root=$(cd "$ST_WORKTREE_ROOT" && pwd -P)
  [ "$root" != / ] && [ "$root" != "$HOME" ] || die "unsafe worktree root: $root"

  trees=$(list_trees)
  for dir in "$root"/* "$root"/*/*; do
    [ -d "$dir" ] && [ ! -L "$dir" ] && [ ! -L "$dir/.git" ] &&
      { [ -f "$dir/.git" ] || [ -d "$dir/.git" ]; } || continue
    [ "$(git -C "$dir" rev-parse --show-toplevel 2>/dev/null || true)" = "$dir" ] || continue
    main=$(main_worktree "$dir")
    [ -n "$main" ] || continue
    branch=$(tree_branch "$dir")
    if [ "$main" = "$dir" ]; then
      # Do not list a nested checkout twice when its parent is a repository.
      case $dir in "$root"/*/*)
        [ -e "$(dirname "$dir")/.git" ] && continue;;
      esac
      sess=''
      if [ -n "$branch" ] && grep -qxF "$dir" "$ST_REPOS" 2>/dev/null; then
        sess=$(tree_session "$(repo_key "$dir")" "$branch" "$trees")
      fi
      dirs+=("$dir"); mains+=("$main"); branches+=("$branch")
      sessions+=("$sess"); kinds+=(repo)
    else
      if [ -n "$branch" ]; then
        [ "$(branch_worktree "$main" "$branch" || true)" = "$dir" ] ||
          die "worktree changed while listing: $dir"
      fi
      repo=$(repo_key "$main")
      sess=$(tree_session "$repo" "${branch:-(detached)}" "$trees")
      dirs+=("$dir"); mains+=("$main"); branches+=("$branch")
      sessions+=("$sess"); kinds+=(worktree)
    fi
  done
  [ ${#dirs[@]} -gt 0 ] || { info "no Git checkouts under $root"; return 0; }

  printf 'will remove from %s:\n' "$root" >&2
  local i
  for ((i=0; i<${#dirs[@]}; i++)); do
    if [ "${kinds[i]}" = worktree ]; then
      printf '  %-10s %s/%s\n' worktree "$(basename "${mains[i]}")" "${branches[i]:-(detached)}" >&2
    else
      printf '  %-10s %s\n' repository "${dirs[i]}" >&2
    fi
  done
  for ((i=0; i<${#dirs[@]}; i++)); do
    dir=${dirs[i]}
    if [ "${kinds[i]}" = repo ] && [ "$force" = 0 ]; then
      die "standalone repositories require --force (their history would be deleted)"
    fi
    if [ "${kinds[i]}" = repo ]; then
      while IFS= read -r other; do
        [ "$other" = "$dir" ] && continue
        found=0
        for ((j=0; j<${#dirs[@]}; j++)); do
          [ "${dirs[j]}" = "$other" ] && [ "${kinds[j]}" = worktree ] && found=1
        done
        [ "$found" = 1 ] || die "refusing to delete $dir; linked worktree outside removal list: $other"
      done < <(git -C "$dir" worktree list --porcelain | sed -n 's/^worktree //p')
    fi
    native_guard "$dir"
    check_removal_state "$dir" "$(basename "${mains[i]}")/${branches[i]:-(detached)}"
    if [ "$force" = 0 ] && [ -n "$(tree_dirty_report "$dir")" ]; then
      die "refusing to remove $(basename "${mains[i]}")/${branches[i]:-(detached)} with uncommitted or unpushed work; pass --force"
    fi
  done
  ui_ask 'proceed?' n || die "aborted"
  [ -z "${TMUX:-}" ] || current_sess=$(current_session)

  # Linked worktrees must go first when a standalone repo under the root owns
  # one of them. Revalidate each candidate before touching it.
  local kind
  for kind in worktree repo; do
    for ((i=0; i<${#dirs[@]}; i++)); do
      [ "${kinds[i]}" = "$kind" ] || continue
      dir=${dirs[i]}; main=${mains[i]}; branch=${branches[i]}; sess=${sessions[i]}
      [ -d "$dir" ] && [ ! -L "$dir" ] &&
        [ "$(main_worktree "$dir")" = "$main" ] ||
        die "checkout changed; refusing to remove $dir"
      native_guard "$dir"
      if [ "$kind" = worktree ]; then
        repo=$(repo_key "$main")
        if [ -n "$branch" ]; then
          current=$(branch_worktree "$main" "$branch" || true)
          [ "$current" = "$dir" ] || die "worktree changed; refusing to remove $dir"
        fi
        if [ "$force" = 1 ]; then git -C "$main" worktree remove --force "$dir"
        else git -C "$main" worktree remove "$dir"; fi
        if [ -n "$sess" ]; then
          evacuate_clients "$sess"
          if [ "$sess" = "$current_sess" ]; then close_current=1
          else tmux kill-session -t "=$sess" 2>/dev/null || true; fi
        fi
        [ -z "$branch" ] || git -C "$main" branch -d "$branch" >/dev/null 2>&1 ||
          ui_warn branch "$branch kept (not merged)"
        clear_tree_state "$repo" "$(branch_key "${branch:-(detached)}")" "$sess"
      else
        rm -rf -- "$dir"
        if [ -n "$sess" ]; then
          evacuate_clients "$sess"
          if [ "$sess" = "$current_sess" ]; then close_current=1
          else tmux kill-session -t "=$sess" 2>/dev/null || true; fi
        fi
        if [ -f "$ST_REPOS" ]; then
          tmp=$(mktemp "$ST_STATE/.repos.XXXXXX")
          grep -vxF -- "$dir" "$ST_REPOS" > "$tmp" || true
          mv "$tmp" "$ST_REPOS"
        fi
      fi
      if [ "$kind" = worktree ]; then
        ui_ok removed "$(basename "$main")/${branch:-(detached)}"
      else
        ui_ok removed "$dir"
      fi
    done
  done
  if [ "$close_current" = 1 ]; then
    tmux kill-session -t "=$current_sess" 2>/dev/null || true
  fi
}

cmd_remove() {
  [ "${1:-}" = all ] || die "usage: st remove all [--force]"
  shift
  cmd_remove_all "$@"
}


st_register_command '_create' cmd_create ''
st_register_command 'new' cmd_new 'create a worktree and open its session' 'new <branch> [--from <base>] [--bare]'
st_register_command 'trust' cmd_trust 'trust a reviewed .supertree config (--show: what changed)' 'trust [--show]'
st_register_command 'ls' cmd_ls 'every tree grouped by repo, waiting ones first'
st_register_command 'status' cmd_status 'show agent status' 'status [tree]'
st_register_command 'rm' cmd_rm 'remove a worktree and its session' 'rm <branch> [--force] [--yes]'
st_register_command 'remove' cmd_remove 'remove Git checkouts under the worktree root' 'remove all [--force]'
