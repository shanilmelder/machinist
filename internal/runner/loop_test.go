package runner

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
)

// rereview accepts on the given time round, and asks for changes before it.
func rereview(acceptOn int) string {
	return fmt.Sprintf(`if [ "$MACHINIST_ITERATION" -ge %d ]; then echo "verdict=accepted"; else echo "verdict=revise"; fi >> "$MACHINIST_OUTPUT"`, acceptOn)
}

func polish(max, acceptOn int) Step {
	return Step{Name: "polish", Loop: &Loop{
		Max:   max,
		Until: "steps.rereview.outputs.verdict == 'accepted'",
		Steps: []Step{
			{Name: "fix", If: "steps.polish.outputs.iteration == '1' || steps.rereview.outputs.verdict != 'accepted'", Run: `echo "fix $MACHINIST_ITERATION" >> fixes.txt`},
			{Name: "rereview", Run: rereview(acceptOn)},
		},
	}}
}

func stagesNamed(result RunResult, name string) []protocol.StageResult {
	var found []protocol.StageResult
	for _, stage := range result.Stages {
		if stage.Name == name {
			found = append(found, stage)
		}
	}
	return found
}

func TestALoopGoesRoundUntilItsConditionHolds(t *testing.T) {
	request := stepsRequest(
		polish(3, 2),
		Step{Name: "publish", If: "steps.polish.outcome == 'success' && steps.polish.outputs.iteration == '2'", Run: `cat fixes.txt > "$MACHINIST_DIR/result.md"`},
	)
	workspace := prepare(t, request)
	data := t.TempDir()
	result := RunSteps(t.Context(), request, workspace, data)
	if result.State != StateSucceeded || result.Report == nil || result.Report.Summary != "fix 1\nfix 2" {
		t.Fatalf("result = %+v", result)
	}
	shape := []string{}
	for _, stage := range result.Stages {
		shape = append(shape, fmt.Sprintf("%s/%s/%s/%d", stage.Name, stage.Kind, stage.Group, stage.Iteration))
	}
	if got := strings.Join(shape, " "); got != "polish/loop//0 fix/step/polish/1 rereview/step/polish/1 fix/step/polish/2 rereview/step/polish/2 publish/step//0" {
		t.Fatalf("stages = %s", got)
	}
	loop := result.Stages[0]
	if loop.State != string(StateSucceeded) || loop.Detail != "Done after 2 times: steps.rereview.outputs.verdict == 'accepted' held." {
		t.Fatalf("loop = %+v", loop)
	}
	if reviews := stagesNamed(result, "rereview"); reviews[0].Outputs["verdict"] != "revise" || reviews[1].Outputs["verdict"] != "accepted" {
		t.Fatalf("rereviews = %+v", reviews)
	}
	// Each time round's output is its own.
	seen := map[string]bool{}
	for _, event := range readEvents(t, filepath.Join(data, "runs", request.RunID, "events.jsonl")) {
		if event.Step == "fix" && event.Type == "step.started" {
			if event.Group != "polish" {
				t.Fatalf("event = %+v", event)
			}
			seen[fmt.Sprint(event.Iteration)] = true
		}
	}
	if !seen["1"] || !seen["2"] {
		t.Fatalf("fix started in rounds %v", seen)
	}
}

func TestALoopThatRunsOutFailsTheRun(t *testing.T) {
	result, _ := run(t, stepsRequest(polish(2, 5), Step{Name: "publish", Run: `true`}))
	if result.State != StateFailed || result.FailedStep != "polish" {
		t.Fatalf("result = %+v", result)
	}
	if result.Error != "step polish: Ran 2 times, and steps.rereview.outputs.verdict == 'accepted' never held." {
		t.Fatalf("error = %q", result.Error)
	}
	if len(stagesNamed(result, "rereview")) != 2 {
		t.Fatalf("stages = %+v", result.Stages)
	}
}

func TestALoopWithContinueOnErrorLetsTheRunGoOn(t *testing.T) {
	loop := polish(2, 5)
	loop.ContinueOnError = true
	result, _ := run(t, stepsRequest(loop, Step{Name: "escalate", If: "steps.polish.outcome == 'failure'", Run: `true`}))
	if result.State != StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
	if got := result.Stages[0]; got.Outcome != protocol.StageOutcomeContinued || !strings.Contains(got.Detail, "never held") {
		t.Fatalf("loop = %+v", got)
	}
	if got := stagesNamed(result, "escalate")[0]; got.State != string(StateSucceeded) {
		t.Fatalf("escalate = %+v", got)
	}
}

func TestAStepThatFailsInALoopFailsTheRun(t *testing.T) {
	result, _ := run(t, stepsRequest(Step{Name: "polish", Loop: &Loop{Max: 3, Until: "false", Steps: []Step{
		{Name: "fix", Run: `[ "$MACHINIST_ITERATION" -lt 2 ] || { echo "cannot fix" >&2; exit 2; }`},
	}}}))
	if result.State != StateFailed || result.FailedStep != "polish" || !strings.Contains(result.Error, "fix (time 2): ") || !strings.Contains(result.Error, "cannot fix") {
		t.Fatalf("result = %+v", result)
	}
}

func TestAStepCanStopTheRunFromInsideALoop(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "polish", Loop: &Loop{Max: 5, Until: "false", Steps: []Step{
			{Name: "fix", Run: `[ "$MACHINIST_ITERATION" -lt 2 ] || echo "Nothing left to fix." > "$MACHINIST_STOP"`},
			{Name: "rereview", Run: `true`},
		}}},
		Step{Name: "publish", Run: `exit 1`},
	))
	if result.State != StateSucceeded || result.Report == nil || result.Report.Summary != "Nothing left to fix." {
		t.Fatalf("result = %+v", result)
	}
	if got := len(stagesNamed(result, "rereview")); got != 1 {
		t.Fatalf("rereview ran %d times", got)
	}
	if got := stagesNamed(result, "publish")[0]; got.Detail != "Stopped by fix." {
		t.Fatalf("publish = %+v", got)
	}
}

func TestALoopThatDoesNotRunShowsItsStepsOnce(t *testing.T) {
	loop := polish(3, 1)
	loop.If = "false"
	result, _ := run(t, stepsRequest(loop))
	if result.State != StateSucceeded || len(result.Stages) != 3 || result.Stages[1].Iteration != 0 || result.Stages[1].Outcome != protocol.StageOutcomeConditionFalse {
		t.Fatalf("result = %+v", result)
	}
}

func usageStep(name string, tokens int64, cost float64) Step {
	return Step{Name: name, Run: fmt.Sprintf(`echo '{"tokens":%d,"cost":%g}' > "$MACHINIST_USAGE"`, tokens, cost)}
}

func TestARunStopsOnceItHasSpentItsBudget(t *testing.T) {
	request := stepsRequest(usageStep("plan", 600, 1.5), usageStep("build", 600, 2), usageStep("review", 10, 0.1))
	request.Budget = &Budget{Cost: 3}
	result, _ := run(t, request)
	if result.State != StateFailed || result.FailedStep != "review" || result.Error != "step review: the run has spent its budget of $3.00 ($3.50 so far)" {
		t.Fatalf("result = %+v", result)
	}
	request.Budget = &Budget{Tokens: 1000}
	result, _ = run(t, request)
	if result.FailedStep != "review" || !strings.Contains(result.Error, "budget of 1000 tokens (1200 so far)") {
		t.Fatalf("result = %+v", result)
	}
	request.Budget = &Budget{Tokens: 5000, Cost: 10}
	if result, _ = run(t, request); result.State != StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
}

func TestABudgetIsCheckedEachTimeRoundALoop(t *testing.T) {
	request := stepsRequest(Step{Name: "polish", Loop: &Loop{Max: 10, Until: "false", Steps: []Step{usageStep("fix", 100, 1)}}})
	request.Budget = &Budget{Cost: 2.5}
	result, _ := run(t, request)
	if result.State != StateFailed || result.FailedStep != "polish" || !strings.Contains(result.Error, "fix (time 4): the run has spent its budget of $2.50 ($3.00 so far)") {
		t.Fatalf("result = %+v", result)
	}
}
