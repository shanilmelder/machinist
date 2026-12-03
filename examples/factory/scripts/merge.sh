#!/bin/sh
# Hand the job's pull request to the control plane, which merges it once its
# checks pass. This is code, not an agent, and it ends at once, so the runner
# never waits on CI.
#
# It merges only when github.auto_merge is on, the merge gate approved the
# change as low risk, and every check passed. --without-review: the default
# pipeline has no review step, so no review.json is fine. --require-gate: a
# missing or invalid merge-gate.json keeps the pull request open.
#
# Extra arguments pass through to machinist merge. Run it as
# MACHINIST_AUTO_MERGE=false merge.sh to open pull requests without merging.
set -e
exec machinist merge --without-review --require-gate "$@"
