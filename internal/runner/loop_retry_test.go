package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

// A run cancelled in a loop's second time round keeps what it did, as a
// failed one does: it saves a checkpoint, and a retry from one of the loop's
// steps goes on that time round without doing the first one again.
func TestARunCancelledInALoopResumesTheTimeRoundItStoppedIn(t *testing.T) {
	bare := initBareRemote(t)
	steps := func() []Step {
		return []Step{
			{Name: "checkout", Run: checkoutScript(bare)},
			{Name: "batches", Loop: &Loop{Max: 5, Until: "steps.file.outputs.remaining == '0'", Steps: []Step{
				// The second time round waits the first time it runs, until the
				// run is cancelled.
				{Name: "plan", Run: `
echo "$MACHINIST_ITERATION" >> "$MACHINIST_DIR/planned.txt"
if [ "$MACHINIST_ITERATION" = 2 ] && [ ! -e "$MACHINIST_DIR/waited" ]; then
  touch "$MACHINIST_DIR/waited"
  sleep 60
fi
`},
				{Name: "file", Run: `
echo "$MACHINIST_ITERATION" >> "$MACHINIST_DIR/filed.txt"
echo "remaining=$((3 - MACHINIST_ITERATION))" >> "$MACHINIST_OUTPUT"
`},
			}}},
		}
	}
	request := stepsRequest(steps()...)
	request.Keep = []string{"planned.txt", "filed.txt", "waited"}
	workspace := prepare(t, request)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(filepath.Join(workspace.Control, "waited")); err == nil {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	cancelled := RunSteps(ctx, request, workspace, t.TempDir())
	if cancelled.State != StateCancelled || cancelled.FailedStep != "batches" || cancelled.Checkpoint == nil {
		t.Fatalf("cancelled run = %+v", cancelled)
	}
	if cancelled.Checkpoint.FailedStep != "batches" {
		t.Fatalf("checkpoint step = %q", cancelled.Checkpoint.FailedStep)
	}

	resumed := stepsRequest(steps()...)
	resumed.Keep = request.Keep
	resumed.ResumeFromStep = "plan"
	resumed.Checkpoint = cancelled.Checkpoint
	result, resumedWorkspace := run(t, resumed)
	if result.State != StateSucceeded {
		t.Fatalf("resumed run = %+v", result)
	}
	for file, want := range map[string]string{"planned.txt": "1 2 2 3", "filed.txt": "1 2 3"} {
		body, err := os.ReadFile(filepath.Join(resumedWorkspace.Control, file))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(strings.Fields(string(body)), " "); got != want {
			t.Errorf("%s = %q, want %q", file, got, want)
		}
	}
}

// A run cancelled during checkout has nothing to keep.
func TestARunCancelledInCheckoutSavesNoCheckpoint(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	request := stepsRequest(Step{Name: "checkout", Run: "sleep 5"}, Step{Name: "plan", Run: "true"})
	result := RunSteps(ctx, request, prepare(t, request), t.TempDir())
	if result.State != StateCancelled || result.Checkpoint != nil {
		t.Fatalf("result = %+v", result)
	}
}
