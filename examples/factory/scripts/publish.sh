#!/bin/sh
# Push the branch, then have agents/publish.md open the pull request, or
# agents/publish-azure-devops.md on Azure DevOps, which has no gh. A push
# GitHub rejects fails the step with GitHub's answer, so the job fails and the
# merge step never runs. A branch with no commits beyond the base branch
# needed no change, so nothing is pushed.
set -e
base_ref="${MACHINIST_BASE_REF:-origin/HEAD}"
ahead=$(git rev-list --count "$base_ref..HEAD")
if [ "$ahead" = 0 ]; then
  [ -s "$MACHINIST_DIR/result.md" ] || echo "The work needed no change." > "$MACHINIST_DIR/result.md"
  exit 0
fi
machinist push
if [ "${MACHINIST_FORGE:-}" = azure-devops ]; then
  machinist agent publish-azure-devops
else
  machinist agent publish
fi
