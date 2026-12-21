package runner

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/flow"
	"github.com/owainlewis/machinist/internal/protocol"
)

func stageStates(stages []protocol.StageResult) []string {
	states := make([]string, len(stages))
	for i, stage := range stages {
		states[i] = stage.Name + ":" + stage.State
		if stage.Outcome != "" {
			states[i] += "/" + stage.Outcome
		}
	}
	return states
}

func TestAConditionChoosesWhichStepsRun(t *testing.T) {
	request := stepsRequest(
		Step{Name: "plan", Run: `echo "mode=small" >> "$MACHINIST_OUTPUT"; echo "why=it is one line" >> "$MACHINIST_OUTPUT"`},
		Step{Name: "spec", If: "steps.plan.outputs.mode == 'full'", Run: `echo spec ran > "$MACHINIST_DIR/spec-ran"`},
		Step{Name: "implement", If: "steps.plan.outputs.mode == 'small' && steps.spec.outcome == 'skipped'", Run: `echo implemented > "$MACHINIST_DIR/result.md"`},
		Step{Name: "deploy", If: "inputs.environment == 'production'", Run: `exit 1`},
	)
	request.Inputs = map[string]string{"environment": "staging"}
	result, workspace := run(t, request)
	if result.State != StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
	want := []string{"plan:succeeded", "spec:skipped/condition_false", "implement:succeeded", "deploy:skipped/condition_false"}
	if got := stageStates(result.Stages); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("stages = %v, want %v", got, want)
	}
	if got := result.Stages[0].Outputs; got["mode"] != "small" || got["why"] != "it is one line" {
		t.Fatalf("plan outputs = %v", got)
	}
	if detail := result.Stages[1].Detail; !strings.Contains(detail, "steps.plan.outputs.mode == 'full' was false") {
		t.Fatalf("spec detail = %q", detail)
	}
	if _, err := os.Stat(filepath.Join(workspace.Control, "spec-ran")); !os.IsNotExist(err) {
		t.Fatalf("spec ran: %v", err)
	}
	if result.Report == nil || result.Report.Summary != "implemented" {
		t.Fatalf("report = %+v", result.Report)
	}
}

func TestStepsReadEarlierOutcomesAndOutputsFromStepsJSON(t *testing.T) {
	result, workspace := run(t, stepsRequest(
		Step{Name: "plan", Run: `echo "mode=full" >> "$MACHINIST_OUTPUT"`},
		Step{Name: "read", Run: `cp "$MACHINIST_DIR/steps.json" "$MACHINIST_DIR/seen.json"`},
	))
	if result.State != StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
	body, err := os.ReadFile(filepath.Join(workspace.Control, "seen.json"))
	if err != nil {
		t.Fatal(err)
	}
	var seen struct {
		Steps map[string]flow.StepState `json:"steps"`
	}
	if err := json.Unmarshal(body, &seen); err != nil {
		t.Fatal(err)
	}
	if plan := seen.Steps["plan"]; plan.Outcome != flow.OutcomeSuccess || plan.Outputs["mode"] != "full" {
		t.Fatalf("steps.json = %s", body)
	}
}

func TestEachStepStartsWithEmptyOutputAndStopFiles(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "first", Run: `echo "a=1" >> "$MACHINIST_OUTPUT"`},
		Step{Name: "second", Run: `test ! -e "$MACHINIST_OUTPUT" && test ! -e "$MACHINIST_STOP" && echo "b=2" >> "$MACHINIST_OUTPUT"`},
	))
	if result.State != StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
	if got := result.Stages[1].Outputs; !maps.Equal(got, map[string]string{"b": "2"}) {
		t.Fatalf("second outputs = %v", got)
	}
}

func TestAMalformedOutputFileFailsTheStep(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "plan", Run: `echo "Mode=small" >> "$MACHINIST_OUTPUT"`},
		Step{Name: "after", Run: `true`},
	))
	if result.State != StateFailed || result.FailedStep != "plan" {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Stages[0].Error, "invalid name") {
		t.Fatalf("error = %q", result.Stages[0].Error)
	}
}

func TestContinueOnErrorRecordsTheFailureAndGoesOn(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "test", ContinueOnError: true, Run: `echo "failed=3" >> "$MACHINIST_OUTPUT"; echo "3 tests failed" >&2; exit 2`},
		Step{Name: "fix", If: "steps.test.outcome == 'failure'", Run: `echo "fixed $0" > /dev/null`},
		Step{Name: "celebrate", If: "steps.test.outcome == 'success'", Run: `exit 1`},
	))
	if result.State != StateSucceeded || result.FailedStep != "" {
		t.Fatalf("result = %+v", result)
	}
	want := []string{"test:failed/continued", "fix:succeeded", "celebrate:skipped/condition_false"}
	if got := stageStates(result.Stages); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("stages = %v, want %v", got, want)
	}
	if test := result.Stages[0]; test.Outputs["failed"] != "3" || !strings.Contains(test.Error, "3 tests failed") {
		t.Fatalf("test stage = %+v", test)
	}
}

func TestWithoutContinueOnErrorAFailureStillEndsTheRun(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "test", Run: `exit 2`},
		Step{Name: "fix", If: "steps.test.outcome == 'failure'", Run: `true`},
	))
	if result.State != StateFailed || result.FailedStep != "test" {
		t.Fatalf("result = %+v", result)
	}
	if result.Stages[1].State != protocol.StageSkipped || result.Stages[1].Outcome != "" {
		t.Fatalf("fix stage = %+v", result.Stages[1])
	}
}

func TestAStepCanStopTheRunEarly(t *testing.T) {
	result, workspace := run(t, stepsRequest(
		Step{Name: "plan", Run: `echo "The request needs a person." > "$MACHINIST_STOP"`},
		Step{Name: "implement", Run: `echo ran > "$MACHINIST_DIR/implement-ran"`},
		Step{Name: "publish", Run: `exit 1`},
	))
	if result.State != StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
	want := []string{"plan:succeeded", "implement:skipped/stopped", "publish:skipped/stopped"}
	if got := stageStates(result.Stages); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("stages = %v, want %v", got, want)
	}
	if result.Stages[1].Detail != "Stopped by plan." {
		t.Fatalf("detail = %q", result.Stages[1].Detail)
	}
	if result.Report == nil || result.Report.Summary != "The request needs a person." || result.Report.Outcome != protocol.OutcomeNoChange {
		t.Fatalf("report = %+v", result.Report)
	}
	if _, err := os.Stat(filepath.Join(workspace.Control, "implement-ran")); !os.IsNotExist(err) {
		t.Fatalf("implement ran: %v", err)
	}
}

func TestAStoppedRunReportsResultFileWhenAStepWroteOne(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "plan", Run: `echo "Questions: which API?" > "$MACHINIST_DIR/result.md"; echo "needs a person" > "$MACHINIST_STOP"`},
		Step{Name: "implement", Run: `exit 1`},
	))
	if result.State != StateSucceeded || result.Report == nil || result.Report.Summary != "Questions: which API?" {
		t.Fatalf("result = %+v", result)
	}
}

func TestAStepCanAskAPersonAndStopTheRun(t *testing.T) {
	result, workspace := run(t, stepsRequest(
		Step{Name: "plan", Run: `echo "A long account of the repository." > "$MACHINIST_DIR/result.md"; echo "Should this wait for the skeleton story?" > "$MACHINIST_ASK"`},
		Step{Name: "implement", Run: `echo ran > "$MACHINIST_DIR/implement-ran"`},
	))
	if result.State != StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
	want := []string{"plan:succeeded", "implement:skipped/stopped"}
	if got := stageStates(result.Stages); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("stages = %v, want %v", got, want)
	}
	// The question is the summary, even over result.md: it is what the
	// person must answer.
	if result.Report == nil || result.Report.Outcome != protocol.OutcomeNeedsInput || result.Report.Summary != "Should this wait for the skeleton story?" {
		t.Fatalf("report = %+v", result.Report)
	}
	if _, err := os.Stat(filepath.Join(workspace.Control, "implement-ran")); !os.IsNotExist(err) {
		t.Fatalf("implement ran: %v", err)
	}
}

// A question that waits on other work names it in MACHINIST_WAIT_ON, and the
// report carries the numbers, so Machinist can answer once they are done.
func TestAQuestionCanNameTheWorkItWaitsOn(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "plan", Run: `printf '#16674\nAB#16679, 16674\n' > "$MACHINIST_WAIT_ON"; echo "Waits on the skeleton." > "$MACHINIST_ASK"`},
	))
	if result.Report == nil || result.Report.Outcome != protocol.OutcomeNeedsInput || !slices.Equal(result.Report.WaitsOn, []int{16674, 16679}) {
		t.Fatalf("report = %+v", result.Report)
	}
}

// What a step that asks nothing writes to MACHINIST_WAIT_ON is no wait, and a
// later step does not see it.
func TestAWaitWithoutAQuestionIsIgnored(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "plan", Run: `echo 16674 > "$MACHINIST_WAIT_ON"`},
		Step{Name: "implement", Run: `test ! -e "$MACHINIST_WAIT_ON" && echo "Which API?" > "$MACHINIST_ASK"`},
	))
	if result.Report == nil || result.Report.Outcome != protocol.OutcomeNeedsInput || len(result.Report.WaitsOn) != 0 {
		t.Fatalf("report = %+v", result.Report)
	}
}

func TestAQuestionSaysMoreThanAStopFromTheSameStep(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "plan", Run: `echo "Stopped." > "$MACHINIST_STOP"; echo "Which API?" > "$MACHINIST_ASK"`},
	))
	if result.Report == nil || result.Report.Outcome != protocol.OutcomeNeedsInput || result.Report.Summary != "Which API?" {
		t.Fatalf("report = %+v", result.Report)
	}
}

func TestAFailedStepsQuestionIsNotAsked(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "plan", Run: `echo "Which API?" > "$MACHINIST_ASK"; exit 1`},
	))
	if result.State != StateFailed || (result.Report != nil && result.Report.Outcome == protocol.OutcomeNeedsInput) {
		t.Fatalf("result = %+v", result)
	}
}

func TestAConditionThatCannotBeReadFailsItsStep(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "plan", Run: `true`},
		Step{Name: "spec", If: "steps.plan.outputs.mode = 'full'", Run: `true`},
	))
	if result.State != StateFailed || result.FailedStep != "spec" || !strings.Contains(result.Error, "use ==") {
		t.Fatalf("result = %+v", result)
	}
}

func TestConditionsCanSkipGatesAndTriggers(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "plan", Run: `echo "risky=false" >> "$MACHINIST_OUTPUT"`},
		Step{Name: "approve", If: "steps.plan.outputs.risky", Gate: &Gate{Message: "Go ahead?"}},
		Step{Name: "deploy", If: "steps.plan.outputs.risky", Trigger: &Trigger{Preset: "deploy"}},
		Step{Name: "notify", Trigger: &Trigger{Preset: "notify"}},
	))
	if result.State != StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
	want := []string{"plan:succeeded", "approve:skipped/condition_false", "deploy:skipped/condition_false", "notify:succeeded"}
	if got := stageStates(result.Stages); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("stages = %v, want %v", got, want)
	}
	if len(result.Triggers) != 1 || result.Triggers[0].Preset != "notify" {
		t.Fatalf("triggers = %+v", result.Triggers)
	}
}

func TestOutputsSurviveAGateAndResume(t *testing.T) {
	bare := initBareRemote(t)
	steps := func(planScript string) []Step {
		return []Step{
			{Name: "checkout", Run: checkoutScript(bare)},
			{Name: "plan", Run: planScript},
			{Name: "approve", Gate: &Gate{Message: "Go ahead?"}},
			{Name: "spec", If: "steps.plan.outputs.mode == 'full'", Run: `exit 1`},
			{Name: "implement", If: "steps.plan.outputs.mode == 'small'", Run: `echo "resumed with small" > "$MACHINIST_DIR/result.md"`},
		}
	}
	first, _ := run(t, stepsRequest(steps(`echo "mode=small" >> "$MACHINIST_OUTPUT"`)...))
	if first.State != StateWaiting || first.Checkpoint == nil {
		t.Fatalf("first = %+v", first)
	}
	if !strings.Contains(first.Checkpoint.ControlFiles[protocol.StepsFile], `"mode":"small"`) {
		t.Fatalf("checkpoint control files = %v", first.Checkpoint.ControlFiles)
	}

	resume := stepsRequest(steps(`echo "plan must not run again" >&2; exit 99`)...)
	resume.ResumeFromStep = "spec"
	resume.Checkpoint = first.Checkpoint
	second, _ := run(t, resume)
	if second.State != StateSucceeded {
		t.Fatalf("second = %+v", second)
	}
	want := []string{"checkout:succeeded", "plan:skipped/resumed", "approve:skipped/resumed", "spec:skipped/condition_false", "implement:succeeded"}
	if got := stageStates(second.Stages); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("stages = %v, want %v", got, want)
	}
	if second.Report == nil || second.Report.Summary != "resumed with small" {
		t.Fatalf("report = %+v", second.Report)
	}
}
