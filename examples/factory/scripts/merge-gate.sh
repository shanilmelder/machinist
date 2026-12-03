#!/bin/sh
# Judge whether the pull request is safe to auto-merge under the merge policy.
# Runs without GitHub tokens so the judge is strictly local and read-only.
# Skips branches with no commits beyond the base branch or unaccepted reviews.
#
# A verdict machinist cannot read gets one more try. If the second is
# unreadable too, the pull request is left for a person: nothing merges on a
# verdict nobody could read.
set -e
verdict="$MACHINIST_DIR/merge-gate.json"
rm -f "$verdict"
base_ref="${MACHINIST_BASE_REF:-origin/HEAD}"
ahead=$(git rev-list --count "$base_ref..HEAD")
if [ "$ahead" = 0 ]; then
  exit 0
fi
if [ -f "$MACHINIST_DIR/review.json" ] && [ "$(machinist verdict)" != accepted ]; then
  exit 0
fi

judge() {
  env -u GH_TOKEN -u GITHUB_TOKEN machinist agent merge-gate
}

judge
if ! problem=$(machinist gate 2>&1 > /dev/null); then
  echo "merge-gate: the verdict could not be read: $problem" >&2
  if [ -f "$verdict" ]; then
    echo "merge-gate: merge-gate.json held:" >&2
    head -c 4000 "$verdict" >&2
    echo >&2
  fi
  echo "merge-gate: asking the judge once more" >&2
  rm -f "$verdict"
  judge
  if ! problem=$(machinist gate 2>&1 > /dev/null); then
    echo "merge-gate: the verdict still could not be read: $problem" >&2
    echo "merge-gate: leaving the pull request for a person to review" >&2
    printf '%s\n' '{"decision": "human_review", "risk": "high", "reason": "The merge gate did not write a readable verdict, so a person must review this change before it merges."}' > "$verdict"
  fi
fi
machinist gate --tripwire --base "$base_ref"
