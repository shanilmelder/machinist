package runner

import (
	"fmt"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
)

func TestPauseStopsBeforeNextStepAndResumesThere(t *testing.T) {
	bare := initBareRemote(t)
	flags := t.TempDir()
	req1 := stepsRequest(
		Step{Name: "checkout", Run: checkoutScript(bare)},
		// The step pauses the job while it runs, as a person would.
		Step{Name: "draft", Run: fmt.Sprintf(`
echo "drafted" > draft.txt
printf 'Kept the draft short.\n' > "$MACHINIST_DIR/assumptions.md"
touch %q/%s
`, flags, PauseFile)},
		Step{Name: "finish", Run: `echo "must not run while paused" >&2; exit 99`},
	)
	req1.PauseRequested = PauseFlag(flags)

	res1, _ := run(t, req1)
	if res1.State != StatePaused {
		t.Fatalf("res1.State = %q, want %q (err=%q)", res1.State, StatePaused, res1.Error)
	}
	if res1.PausedStep != "finish" {
		t.Fatalf("res1.PausedStep = %q, want finish", res1.PausedStep)
	}
	if res1.Checkpoint == nil || res1.Checkpoint.FailedStep != "finish" {
		t.Fatalf("res1.Checkpoint = %+v, want one for finish", res1.Checkpoint)
	}
	if res1.Checkpoint.ControlFiles["assumptions.md"] != "Kept the draft short.\n" {
		t.Fatalf("assumptions.md = %q", res1.Checkpoint.ControlFiles["assumptions.md"])
	}
	if res1.Stages[1].State != string(StateSucceeded) || res1.Stages[2].State != protocol.StageSkipped {
		t.Fatalf("res1.Stages = %+v", res1.Stages)
	}

	req2 := stepsRequest(
		Step{Name: "checkout", Run: checkoutScript(bare)},
		Step{Name: "draft", Run: `echo "draft must be skipped on resume" >&2; exit 99`},
		Step{Name: "finish", Run: `
grep -q drafted draft.txt
grep -q "Kept the draft short." "$MACHINIST_DIR/assumptions.md"
printf 'Finished after resume.\n' > "$MACHINIST_DIR/result.md"
`},
	)
	req2.ResumeFromStep = res1.PausedStep
	req2.Checkpoint = res1.Checkpoint

	res2, _ := run(t, req2)
	if res2.State != StateSucceeded {
		t.Fatalf("res2 = %+v", res2)
	}
	if res2.Report == nil || res2.Report.Summary != "Finished after resume." {
		t.Fatalf("res2.Report = %+v", res2.Report)
	}
	if res2.Stages[1].Outcome != protocol.StageOutcomeResumed || res2.Stages[2].State != string(StateSucceeded) {
		t.Fatalf("res2.Stages = %+v", res2.Stages)
	}
}

func TestPauseWaitsUntilAfterCheckout(t *testing.T) {
	bare := initBareRemote(t)
	req := stepsRequest(
		Step{Name: "setup", Run: `true`},
		Step{Name: "checkout", Run: checkoutScript(bare)},
		Step{Name: "work", Run: `true`},
	)
	asked := 0
	req.PauseRequested = func() bool {
		asked++
		return true
	}

	res, _ := run(t, req)
	// Nothing before checkout can be resumed, so the run goes on to the
	// first step after it and pauses there.
	if res.State != StatePaused || res.PausedStep != "work" {
		t.Fatalf("res = %+v", res)
	}
	if res.Stages[0].State != string(StateSucceeded) || res.Stages[1].State != string(StateSucceeded) {
		t.Fatalf("stages = %+v", res.Stages)
	}
	if asked != 1 {
		t.Fatalf("PauseRequested asked %d times, want once", asked)
	}
}

func TestRunWithoutPauseRequestRunsEveryStep(t *testing.T) {
	bare := initBareRemote(t)
	req := stepsRequest(
		Step{Name: "checkout", Run: checkoutScript(bare)},
		Step{Name: "work", Run: `printf 'done\n' > "$MACHINIST_DIR/result.md"`},
	)
	req.PauseRequested = func() bool { return false }

	res, _ := run(t, req)
	if res.State != StateSucceeded || res.Checkpoint != nil {
		t.Fatalf("res = %+v", res)
	}
}
