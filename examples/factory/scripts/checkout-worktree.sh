#!/bin/sh
# Check out the job's branch as a git worktree of a copy of the repository the
# runner keeps between jobs, so a job fetches only what changed since the last
# one instead of cloning the whole repository.
#
# The branch is the job's own: feature/<title>-<id>, or bug-fix/<title>-<id>
# for a bug fix. A job run again goes on from what its branch pushed.
#
# The copy lives under $MACHINIST_CACHE_DIR, which a local runner gives every
# step. Without it (sandboxed runners keep nothing between jobs), and for an
# empty repository, this does what checkout.sh does.
set -eu

if [ -z "${MACHINIST_CACHE_DIR:-}" ] || [ -n "$(ls -A .)" ]; then
  exec checkout.sh
fi

workspace=$(pwd)
cache="$MACHINIST_CACHE_DIR/git/$MACHINIST_REPO.git"
lock="$cache.lock"
mkdir -p "$(dirname "$cache")"

# One job at a time changes the copy. A lock left behind by a runner that
# stopped mid-checkout is taken over after ten minutes.
waited=0
until mkdir "$lock" 2> /dev/null; do
  if [ -n "$(find "$lock" -maxdepth 0 -mmin +10 2> /dev/null)" ]; then
    echo "checkout: taking over a stale lock on the $MACHINIST_REPO copy" >&2
    rm -rf "$lock"
    continue
  fi
  if [ "$waited" -eq 0 ]; then
    echo "checkout: waiting for another job to finish updating the $MACHINIST_REPO copy"
  fi
  waited=$((waited + 1))
  sleep 1
done
trap 'rmdir "$lock" 2> /dev/null || true' EXIT INT TERM

git_cache() { git --git-dir="$cache" "$@"; }

# The first job clones the copy, bare; later jobs fetch into it. Branches live
# under origin/, so the copy keeps no stale branches of its own.
update() {
  if ! git_cache rev-parse --git-dir > /dev/null 2>&1; then
    rm -rf "$cache"
    if [ "${MACHINIST_FORGE:-}" = azure-devops ]; then
      git clone --bare --quiet "$MACHINIST_REPO_URL" "$cache" || return 1
    else
      gh repo clone "$MACHINIST_REPO" "$cache" -- --bare --quiet || return 1
    fi
    git_cache config remote.origin.fetch "+refs/heads/*:refs/remotes/origin/*"
    git_cache for-each-ref --format='delete %(refname)' refs/heads | git_cache update-ref --stdin
  fi
  git_cache fetch --quiet --prune origin
}

delay="${MACHINIST_CLONE_RETRY_DELAY:-2}"
attempt=1
until update; do
  if [ "$attempt" -ge 3 ]; then
    echo "checkout: updating the copy of $MACHINIST_REPO failed 3 times" >&2
    exit 1
  fi
  echo "checkout: updating the copy failed (attempt $attempt of 3); retrying in ${delay}s" >&2
  sleep "$delay"
  attempt=$((attempt + 1))
  delay=$((delay * 2))
done
# Forget worktrees of finished jobs, whose workspaces the runner deleted.
git_cache worktree prune
git_cache remote set-head origin --auto > /dev/null 2>&1 || true

# An empty repository has nothing to branch from. checkout.sh gives it its
# first commit.
if ! git_cache rev-parse --verify --quiet refs/remotes/origin/HEAD > /dev/null; then
  rmdir "$lock"
  trap - EXIT INT TERM
  exec checkout.sh
fi

if [ -n "${MACHINIST_BASE_BRANCH:-}" ]; then
  base="origin/$MACHINIST_BASE_BRANCH"
  if ! git_cache rev-parse --verify --quiet "refs/remotes/$base" > /dev/null; then
    echo "checkout: target base branch '$MACHINIST_BASE_BRANCH' does not exist on origin" >&2
    exit 1
  fi
else
  base="origin/HEAD"
fi

# A branch already on GitHub is a job run again: go on from what it pushed.
if git_cache rev-parse --verify --quiet "refs/remotes/origin/$MACHINIST_BRANCH" > /dev/null; then
  start="origin/$MACHINIST_BRANCH"
else
  start="$base"
fi
git_cache worktree add --quiet --force -B "$MACHINIST_BRANCH" "$workspace" "$start"
if [ "$start" = "origin/$MACHINIST_BRANCH" ]; then
  git branch --quiet --set-upstream-to "origin/$MACHINIST_BRANCH"
fi

echo "checkout: $MACHINIST_BRANCH from $start ($(git_cache rev-parse --short "$start"))"
