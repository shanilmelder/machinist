package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A run that fails in a loop's second time round can be retried from one of
// the loop's steps: it goes on that time round, not the first, and what the
// earlier time rounds did stays done.
func TestARunThatFailedInALoopResumesTheTimeRoundItFailedIn(t *testing.T) {
	bare := initBareRemote(t)
	steps := func() []Step {
		return []Step{
			{Name: "checkout", Run: checkoutScript(bare)},
			{Name: "batches", Loop: &Loop{Max: 5, Until: "steps.file.outputs.remaining == '0'", Steps: []Step{
				{Name: "plan", Run: `echo "$MACHINIST_ITERATION" >> "$MACHINIST_DIR/planned.txt"`},
				// The second time round fails the first time it runs.
				{Name: "check", Run: `
tries=$(cat "$MACHINIST_DIR/tries.txt" 2> /dev/null || echo 0)
echo $((tries + 1)) > "$MACHINIST_DIR/tries.txt"
if [ "$MACHINIST_ITERATION" = 2 ] && [ "$tries" = 1 ]; then exit 2; fi
`},
				{Name: "file", Run: `
echo "$MACHINIST_ITERATION" >> "$MACHINIST_DIR/filed.txt"
echo "remaining=$((3 - MACHINIST_ITERATION))" >> "$MACHINIST_OUTPUT"
`},
			}}},
		}
	}
	request := stepsRequest(steps()...)
	request.Keep = []string{"planned.txt", "tries.txt", "filed.txt"}
	failed, _ := run(t, request)
	if failed.State != StateFailed || failed.FailedStep != "batches" || failed.Checkpoint == nil {
		t.Fatalf("first run = %+v", failed)
	}
	if !strings.Contains(failed.Error, "check (time 2)") {
		t.Fatalf("error = %q", failed.Error)
	}

	resumed := stepsRequest(steps()...)
	resumed.Keep = request.Keep
	resumed.ResumeFromStep = "plan"
	resumed.Checkpoint = failed.Checkpoint
	result, workspace := run(t, resumed)
	if result.State != StateSucceeded {
		t.Fatalf("resumed run = %+v", result)
	}
	for file, want := range map[string]string{"planned.txt": "1 2 2 3", "filed.txt": "1 2 3"} {
		body, err := os.ReadFile(filepath.Join(workspace.Control, file))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(strings.Fields(string(body)), " "); got != want {
			t.Errorf("%s = %q, want %q", file, got, want)
		}
	}
}
