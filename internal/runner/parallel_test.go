package runner

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
)

// waitFor is a branch that says it started, then waits for another branch to
// say the same. Run one after the other, the first would wait in vain.
func waitFor(self, other string) string {
	return `touch "` + self + `.ready"
i=0
while [ ! -e "` + other + `.ready" ]; do
  i=$((i+1)); [ "$i" -gt 100 ] && { echo "` + other + ` never started" >&2; exit 1; }
  sleep 0.05
done`
}

func stage(t *testing.T, result RunResult, name string) protocol.StageResult {
	t.Helper()
	for _, stage := range result.Stages {
		if stage.Name == name {
			return stage
		}
	}
	t.Fatalf("no stage %s in %+v", name, result.Stages)
	return protocol.StageResult{}
}

func TestAGroupsBranchesRunSideBySide(t *testing.T) {
	request := stepsRequest(
		Step{Name: "plan", Run: `echo "depth=full" >> "$MACHINIST_OUTPUT"`},
		Step{Name: "review", Parallel: []Step{
			{Name: "blind", Run: waitFor("blind", "edge") + `
echo "verdict=ok" >> "$MACHINIST_OUTPUT"
echo '{"tokens":100,"cost":0.5}' > "$MACHINIST_USAGE"
echo "blind says hello"`},
			{Name: "edge", Run: waitFor("edge", "blind") + `
echo "verdict=risky" >> "$MACHINIST_OUTPUT"
echo '{"tokens":7,"cost":0.25}' > "$MACHINIST_USAGE"
echo "edge says hello"`},
			{Name: "gap", If: "steps.plan.outputs.depth == 'quick'", Run: `exit 9`},
		}},
		Step{Name: "triage", If: "steps.review.outcome == 'success' && steps.edge.outputs.verdict == 'risky'", Run: `cat "$MACHINIST_DIR/steps.json" > steps.json`},
	)
	workspace := prepare(t, request)
	data := t.TempDir()
	result := RunSteps(t.Context(), request, workspace, data)
	if result.State != StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
	names := []string{}
	for _, stage := range result.Stages {
		names = append(names, stage.Name+"/"+stage.Kind+"/"+stage.Group)
	}
	if got := strings.Join(names, " "); got != "plan/step/ review/group/ blind/step/review edge/step/review gap/step/review triage/step/" {
		t.Fatalf("stages = %s", got)
	}
	blind, edge, gap := stage(t, result, "blind"), stage(t, result, "edge"), stage(t, result, "gap")
	if blind.Outputs["verdict"] != "ok" || edge.Outputs["verdict"] != "risky" {
		t.Fatalf("outputs: blind %v, edge %v", blind.Outputs, edge.Outputs)
	}
	if blind.Tokens == nil || *blind.Tokens != 100 || edge.Tokens == nil || *edge.Tokens != 7 {
		t.Fatalf("each branch keeps its own usage: blind %+v, edge %+v", blind, edge)
	}
	if gap.State != protocol.StageSkipped || gap.Outcome != protocol.StageOutcomeConditionFalse {
		t.Fatalf("gap = %+v", gap)
	}
	if group := stage(t, result, "review"); group.State != string(StateSucceeded) || group.Tokens != nil {
		t.Fatalf("group = %+v", group)
	}
	if triage := stage(t, result, "triage"); triage.State != string(StateSucceeded) {
		t.Fatalf("triage = %+v", triage)
	}
	body, err := os.ReadFile(filepath.Join(workspace.Directory, "steps.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Steps map[string]struct {
			Outcome string            `json:"outcome"`
			Outputs map[string]string `json:"outputs"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(body, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Steps["review"].Outcome != "success" || saved.Steps["blind"].Outputs["verdict"] != "ok" || saved.Steps["gap"].Outcome != "skipped" {
		t.Fatalf("steps.json = %s", body)
	}
	// Every event a branch logs names it, so its output stays its own.
	output := map[string]string{}
	for _, event := range readEvents(t, filepath.Join(data, "runs", request.RunID, "events.jsonl")) {
		if event.Step == "blind" && event.Group != "review" {
			t.Fatalf("a branch's event does not name its group: %+v", event)
		}
		if event.Type == "process.output" {
			text, _ := base64.StdEncoding.DecodeString(event.Data)
			output[event.Step] += string(text)
		}
	}
	if !strings.Contains(output["blind"], "blind says hello") || strings.Contains(output["blind"], "edge") || !strings.Contains(output["edge"], "edge says hello") {
		t.Fatalf("output by step = %q", output)
	}
}

func TestABranchThatFailsStopsTheOthers(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "plan", Run: `true`},
		Step{Name: "review", Parallel: []Step{
			{Name: "slow", Run: `sleep 30`},
			{Name: "broken", Run: `sleep 0.2; echo "no diff to review" >&2; exit 3`},
		}},
		Step{Name: "triage", Run: `true`},
	))
	if result.State != StateFailed || result.FailedStep != "review" {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Error, "step review: broken: ") || !strings.Contains(result.Error, "no diff to review") {
		t.Fatalf("error = %q", result.Error)
	}
	slow := stage(t, result, "slow")
	if slow.State != string(StateCancelled) || slow.Detail != "Stopped because broken failed." {
		t.Fatalf("slow = %+v", slow)
	}
	if slow.DurationMillis > 10_000 {
		t.Fatalf("slow ran %dms; it should have been stopped", slow.DurationMillis)
	}
	if triage := stage(t, result, "triage"); triage.State != protocol.StageSkipped {
		t.Fatalf("triage = %+v", triage)
	}
}

func TestABranchWithContinueOnErrorLetsTheGroupGoOn(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "review", Parallel: []Step{
			{Name: "blind", Run: `sleep 0.3; echo "found=2" >> "$MACHINIST_OUTPUT"`},
			{Name: "edge", ContinueOnError: true, Run: `exit 4`},
		}},
		Step{Name: "triage", If: "steps.review.outcome == 'failure' && steps.edge.outcome == 'failure' && steps.blind.outputs.found == '2'", Run: `true`},
	))
	if result.State != StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
	if group := stage(t, result, "review"); group.Outcome != protocol.StageOutcomeContinued {
		t.Fatalf("group = %+v", group)
	}
	if edge := stage(t, result, "edge"); edge.Outcome != protocol.StageOutcomeContinued {
		t.Fatalf("edge = %+v", edge)
	}
	if blind := stage(t, result, "blind"); blind.State != string(StateSucceeded) {
		t.Fatalf("blind was stopped: %+v", blind)
	}
	if triage := stage(t, result, "triage"); triage.State != string(StateSucceeded) {
		t.Fatalf("triage = %+v", triage)
	}
}

func TestAGroupWhoseConditionIsFalseSkipsEveryBranch(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "plan", Run: `echo "mode=small" >> "$MACHINIST_OUTPUT"`},
		Step{Name: "review", If: "steps.plan.outputs.mode == 'full'", Parallel: []Step{
			{Name: "blind", Run: `exit 1`},
			{Name: "edge", Run: `exit 1`},
		}},
		Step{Name: "after", If: "steps.review.outcome == 'skipped' && steps.blind.outcome == 'skipped'", Run: `true`},
	))
	if result.State != StateSucceeded || stage(t, result, "after").State != string(StateSucceeded) {
		t.Fatalf("result = %+v", result)
	}
	for _, name := range []string{"review", "blind", "edge"} {
		if got := stage(t, result, name); got.State != protocol.StageSkipped || got.Outcome != protocol.StageOutcomeConditionFalse {
			t.Fatalf("%s = %+v", name, got)
		}
	}
}

func TestAGroupWithEveryBranchSkippedIsSkipped(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "review", Parallel: []Step{
			{Name: "blind", If: "inputs.depth == 'full'", Run: `exit 1`},
			{Name: "edge", If: "inputs.depth == 'full'", Run: `exit 1`},
		}},
		Step{Name: "after", If: "steps.review.outcome == 'skipped'", Run: `true`},
	))
	if result.State != StateSucceeded || stage(t, result, "after").State != string(StateSucceeded) {
		t.Fatalf("result = %+v", result)
	}
}

func TestABranchCanStopTheRunOnceTheGroupEnds(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "review", Parallel: []Step{
			{Name: "blind", Run: `echo "Nothing to review." > "$MACHINIST_STOP"`},
			{Name: "edge", Run: `sleep 0.3; echo "done=yes" >> "$MACHINIST_OUTPUT"`},
		}},
		Step{Name: "triage", Run: `exit 1`},
	))
	if result.State != StateSucceeded || result.Report == nil || result.Report.Summary != "Nothing to review." {
		t.Fatalf("result = %+v", result)
	}
	if edge := stage(t, result, "edge"); edge.State != string(StateSucceeded) || edge.Outputs["done"] != "yes" {
		t.Fatalf("edge = %+v", edge)
	}
	if triage := stage(t, result, "triage"); triage.Outcome != protocol.StageOutcomeStopped || triage.Detail != "Stopped by blind." {
		t.Fatalf("triage = %+v", triage)
	}
}

func TestABranchCanAskAPersonOnceTheGroupEnds(t *testing.T) {
	result, _ := run(t, stepsRequest(
		Step{Name: "review", Parallel: []Step{
			{Name: "blind", Run: `echo "Is the new endpoint public?" > "$MACHINIST_ASK"`},
			{Name: "edge", Run: `sleep 0.3; echo "done=yes" >> "$MACHINIST_OUTPUT"`},
		}},
		Step{Name: "triage", Run: `exit 1`},
	))
	if result.State != StateSucceeded || result.Report == nil || result.Report.Outcome != protocol.OutcomeNeedsInput || result.Report.Summary != "Is the new endpoint public?" {
		t.Fatalf("result = %+v", result)
	}
	if triage := stage(t, result, "triage"); triage.Outcome != protocol.StageOutcomeStopped {
		t.Fatalf("triage = %+v", triage)
	}
}

func TestAGroupHidesItsPathsFromEveryBranch(t *testing.T) {
	bare := initBareRemote(t)
	result, _ := run(t, stepsRequest(
		Step{Name: "checkout", Run: checkoutScript(bare)},
		Step{Name: "notes", Run: commitNotes},
		Step{Name: "review", Hide: []string{".notes"}, Parallel: []Step{
			{Name: "blind", Run: `test ! -e .notes`},
			{Name: "edge", Run: `test ! -e .notes/plan.md`},
		}},
		Step{Name: "check", Run: `grep -q "secret plan" .notes/plan.md`},
	))
	if result.State != StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
}

func TestARunThatFailedInAGroupResumesFromTheGroup(t *testing.T) {
	bare := initBareRemote(t)
	steps := []Step{
		{Name: "checkout", Run: checkoutScript(bare)},
		{Name: "plan", Run: `echo "plan" > plan.txt && echo "mode=full" >> "$MACHINIST_OUTPUT"`},
		{Name: "review", Parallel: []Step{
			{Name: "blind", If: "steps.plan.outputs.mode == 'full'", Run: `test -e fixed.txt`},
			{Name: "edge", Run: `true`},
		}},
	}
	first, _ := run(t, stepsRequest(steps...))
	if first.State != StateFailed || first.FailedStep != "review" || first.Checkpoint == nil || first.Checkpoint.FailedStep != "review" {
		t.Fatalf("first = %+v", first)
	}
	// The retry runs the whole group again, with plan's outputs restored.
	request := stepsRequest(steps[0], steps[1], Step{Name: "review", Parallel: []Step{
		{Name: "blind", If: "steps.plan.outputs.mode == 'full'", Run: `test -e plan.txt`},
		{Name: "edge", Run: `true`},
	}})
	request.ResumeFromStep = "review"
	request.Checkpoint = first.Checkpoint
	second, _ := run(t, request)
	if second.State != StateSucceeded {
		t.Fatalf("second = %+v", second)
	}
	if blind := stage(t, second, "blind"); blind.State != string(StateSucceeded) {
		t.Fatalf("blind = %+v (the restored plan outputs should let it run)", blind)
	}
	if plan := stage(t, second, "plan"); plan.Outcome != protocol.StageOutcomeResumed {
		t.Fatalf("plan = %+v", plan)
	}
}
