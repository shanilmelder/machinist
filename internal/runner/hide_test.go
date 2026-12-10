package runner

import (
	"strings"
	"testing"
)

// commitNotes is a step that commits notes the orchestrator keeps, which the
// steps after it hide.
const commitNotes = `
mkdir -p .notes/jobs
echo "secret plan" > .notes/plan.md
echo "old job" > .notes/jobs/one.md
git add .notes
git commit -q -m "Add notes"
`

func TestAHiddenPathIsGoneWhileTheStepRunsAndBackAfter(t *testing.T) {
	bare := initBareRemote(t)
	result, _ := run(t, stepsRequest(
		Step{Name: "checkout", Run: checkoutScript(bare)},
		Step{Name: "notes", Run: commitNotes},
		Step{Name: "work", Hide: []string{".notes"}, Run: `
test ! -e .notes/plan.md
test ! -e .notes
echo "feature" > feature.txt
git add -A
git commit -q -m "Add feature"
`},
		Step{Name: "check", Run: `
grep -q "secret plan" .notes/plan.md
grep -q "old job" .notes/jobs/one.md
# The step's git add -A did not delete the hidden files.
test -z "$(git diff --name-only HEAD~1 HEAD -- .notes)"
git ls-files --error-unmatch .notes/plan.md > /dev/null
test "$(git config --get core.sparseCheckout)" != true
`},
	))
	if result.State != StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
}

func TestHiddenPathsComeBackAfterAStepFails(t *testing.T) {
	bare := initBareRemote(t)
	result, _ := run(t, stepsRequest(
		Step{Name: "checkout", Run: checkoutScript(bare)},
		Step{Name: "notes", Run: commitNotes},
		Step{Name: "work", Hide: []string{".notes/plan.md"}, ContinueOnError: true, Run: `test ! -e .notes/plan.md && test -e .notes/jobs/one.md && exit 3`},
		Step{Name: "check", Run: `grep -q "secret plan" .notes/plan.md`},
	))
	if result.State != StateSucceeded || result.Stages[2].Outcome != "continued" {
		t.Fatalf("result = %+v", result)
	}
}

func TestHidingWorksInALinkedWorktree(t *testing.T) {
	bare := initBareRemote(t)
	// As checkout-worktree.sh does: a clone the runner keeps, and the
	// workspace as a worktree of it.
	checkout := `
cache="$MACHINIST_DIR/cache"
git clone --quiet '` + bare + `' "$cache"
git -C "$cache" worktree add --quiet "$PWD" -b "$MACHINIST_BRANCH"
`
	result, _ := run(t, stepsRequest(
		Step{Name: "checkout", Run: checkout},
		Step{Name: "notes", Run: commitNotes},
		Step{Name: "work", Hide: []string{".notes"}, Run: `test ! -e .notes/plan.md && test -e "$MACHINIST_DIR/cache/README.md"`},
		Step{Name: "check", Run: `grep -q "secret plan" .notes/plan.md && test -e "$MACHINIST_DIR/cache/README.md"`},
	))
	if result.State != StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
}

func TestHidingRefusesChangesThatAreNotCommitted(t *testing.T) {
	bare := initBareRemote(t)
	result, _ := run(t, stepsRequest(
		Step{Name: "checkout", Run: checkoutScript(bare)},
		Step{Name: "notes", Run: commitNotes + `echo "draft" > .notes/draft.md`},
		Step{Name: "work", Hide: []string{".notes"}, Run: `echo must not run >&2; exit 99`},
	))
	if result.State != StateFailed || result.FailedStep != "work" {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Error, "commit the changes to .notes first") || !strings.Contains(result.Error, "draft.md") {
		t.Fatalf("error = %q", result.Error)
	}
}

func TestHidingNeedsAGitCheckout(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "work", Hide: []string{".notes"}, Run: `true`},
	))
	if result.State != StateFailed || !strings.Contains(result.Error, "put the step after checkout") {
		t.Fatalf("result = %+v", result)
	}
}

func TestHidingRefusesAWorkspaceThatIsAlreadySparse(t *testing.T) {
	bare := initBareRemote(t)
	result, _ := run(t, stepsRequest(
		Step{Name: "checkout", Run: checkoutScript(bare) + ` && git sparse-checkout set --no-cone '/*'`},
		Step{Name: "work", Hide: []string{"README.md"}, Run: `true`},
	))
	if result.State != StateFailed || !strings.Contains(result.Error, "already uses a sparse checkout") {
		t.Fatalf("result = %+v", result)
	}
}
