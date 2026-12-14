#!/bin/sh
# Clone the job's repository into the workspace and switch to the job's branch.
# A job that is run again after a lost runner goes on from what it pushed.
# GitHub repositories clone with gh; Azure DevOps ones (MACHINIST_FORGE is
# azure-devops) clone with git, which the run's environment signs in.
set -e
delay="${MACHINIST_CLONE_RETRY_DELAY:-2}"
attempt=1
while true; do
  status=0
  if [ "${MACHINIST_FORGE:-}" = azure-devops ]; then
    git clone --quiet "$MACHINIST_REPO_URL" . || status=$?
  else
    gh repo clone "$MACHINIST_REPO" . -- --quiet || status=$?
  fi
  if [ "$status" -eq 0 ]; then
    break
  fi
  if [ "$attempt" -ge 3 ]; then
    exit "$status"
  fi
  echo "checkout: clone failed (attempt $attempt of 3); retrying in ${delay}s" >&2
  sleep "$delay"
  find . -maxdepth 1 ! -name . -exec rm -rf -- {} +
  attempt=$((attempt + 1))
  delay=$((delay * 2))
done
# An empty repository has no default branch to start the job's branch from,
# and no pull request can be opened into it. Give it an empty "Initial"
# commit on its default branch first. If another job got there first, use
# theirs.
if ! git rev-parse --verify --quiet HEAD > /dev/null; then
  if [ "${MACHINIST_FORGE:-}" = azure-devops ]; then
    default=$(git ls-remote --symref origin HEAD 2> /dev/null | sed -n 's|^ref: refs/heads/\(.*\)[[:space:]]HEAD$|\1|p')
  else
    default=$(gh repo view "$MACHINIST_REPO" --json defaultBranchRef --jq .defaultBranchRef.name 2> /dev/null || true)
  fi
  default="${default:-main}"
  git symbolic-ref HEAD "refs/heads/$default"
  git -c user.name="$(git config user.name || echo Machinist)" \
    -c user.email="$(git config user.email || echo machinist@users.noreply.github.com)" \
    commit --quiet --allow-empty -m "Initial"
  if git push --quiet origin "HEAD:refs/heads/$default"; then
    echo "checkout: $MACHINIST_REPO was empty; pushed an empty Initial commit to $default"
  else
    git fetch --quiet origin "+refs/heads/$default:refs/remotes/origin/$default"
    git reset --quiet --hard "origin/$default"
  fi
  git remote set-head origin "$default"
fi
if [ -n "${MACHINIST_BASE_BRANCH:-}" ]; then
  if ! git fetch --quiet origin "+refs/heads/$MACHINIST_BASE_BRANCH:refs/remotes/origin/$MACHINIST_BASE_BRANCH"; then
    echo "checkout: target base branch '$MACHINIST_BASE_BRANCH' does not exist on origin" >&2
    exit 1
  fi
fi
if git switch "$MACHINIST_BRANCH" 2> /dev/null; then
  exit 0
fi
if [ -n "${MACHINIST_BASE_BRANCH:-}" ]; then
  git switch --no-track -c "$MACHINIST_BRANCH" "origin/$MACHINIST_BASE_BRANCH"
else
  git switch -c "$MACHINIST_BRANCH"
fi
