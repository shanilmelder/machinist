package factory

import (
	"slices"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
)

const polishPipeline = `description: Fix until the reviewer accepts, within a budget.
budget:
  cost: 5
  tokens: 2000000
steps:
  - name: plan
    agent: implement
  - name: polish
    if: steps.plan.outcome == 'success'
    continue_on_error: true
    loop:
      max: 3
      until: steps.rereview.outputs.verdict == 'accepted'
      steps:
        - name: fix
          if: steps.polish.outputs.iteration == '1' || steps.rereview.outputs.verdict != 'accepted'
          agent: implement
          task: briefs/fix.md
          hide: [.notes]
        - name: rereview
          agent: publish
          timeout: 10m
  - name: publish
    if: steps.polish.outcome == 'success'
    run: publish.sh
`

func TestALoopRunsItsStepsUntilItsCondition(t *testing.T) {
	loaded, err := Load(writeFiles(t, briefedFiles(polishPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	preset, _ := loaded.Preset("briefed")
	polish := preset.Steps[1]
	if polish.Loop == nil || polish.Loop.Max != 3 || polish.Loop.Until != "steps.rereview.outputs.verdict == 'accepted'" || !polish.ContinueOnError || polish.If == "" {
		t.Fatalf("polish = %+v", polish)
	}
	fix, rereview := polish.Loop.Steps[0], polish.Loop.Steps[1]
	if fix.Task != "briefs/fix.md" || !slices.Equal(fix.Hide, []string{".notes"}) || rereview.TimeoutMillis != 10*60*1000 {
		t.Fatalf("fix = %+v, rereview = %+v", fix, rereview)
	}
	if preset.Budget == nil || preset.Budget.Cost != 5 || preset.Budget.Tokens != 2000000 {
		t.Fatalf("budget = %+v", preset.Budget)
	}
	want := []string{protocol.FeatureControlFlow, protocol.FeatureLoops, protocol.FeatureTaskAndHide}
	if got := preset.RequiredFeatures(); !slices.Equal(got, want) {
		t.Fatalf("RequiredFeatures() = %v, want %v", got, want)
	}
	if got := loaded.StepAgents(preset.EffectiveStep(polish)); len(got) != 2 {
		t.Fatalf("StepAgents(polish) = %+v", got)
	}
	overridden := preset.WithOverride("codex", "")
	if overridden.Steps[1].Loop.Steps[1].Harness != "codex" || overridden.Budget == nil {
		t.Fatalf("override = %+v", overridden.Steps[1].Loop)
	}
	if _, ok := runner.FindStep(preset.Steps, "rereview"); !ok {
		t.Fatal("FindStep(rereview) found nothing")
	}
}

func TestLoopsAreCheckedWhenAPipelineIsSaved(t *testing.T) {
	cases := []struct {
		name, from, to, want string
	}{
		{"no max", "      max: 3\n", "", "loop.max is how many times the loop may run, 1 to 10"},
		{"too many times", "max: 3", "max: 11", "1 to 10"},
		{"no until", "      until: steps.rereview.outputs.verdict == 'accepted'\n", "", "loop.until is required"},
		{"a bad until", "until: steps.rereview.outputs.verdict == 'accepted'", `until: steps.rereview.outputs.verdict = "accepted"`, "loop.until"},
		{"until reads a later step", "until: steps.rereview.outputs.verdict == 'accepted'", "until: steps.publish.outcome == 'success'", "step polish: loop.until: steps.publish.outcome names no earlier step"},
		{"a gate last in the loop", "        - name: rereview\n          agent: publish\n          timeout: 10m", "        - name: rereview\n          gate:\n            message: Go?", "a gate cannot be the last of loop polish's steps"},
		{"a trigger in the loop", "        - name: rereview\n          agent: publish\n          timeout: 10m", "        - name: rereview\n          trigger:\n            pipeline: briefed", "a loop's step is an agent, run or gate step, not a trigger"},
		{"a loop in the loop", "        - name: rereview\n          agent: publish\n          timeout: 10m", "        - name: rereview\n          loop:\n            max: 2\n            until: 'true'\n            steps:\n              - name: x\n                run: x", "cannot hold a group or a loop"},
		{"a loop with a command", "    continue_on_error: true\n    loop:", "    continue_on_error: true\n    run: echo\n    loop:", "cannot have agent, run, gate or trigger"},
		{"a loop with a timeout", "    continue_on_error: true\n    loop:", "    continue_on_error: true\n    timeout: 1h\n    loop:", "on the loop's steps, not the loop"},
		{"a loop step named like a step", "        - name: fix", "        - name: plan", "step plan is listed twice"},
		{"an empty budget", "budget:\n  cost: 5\n  tokens: 2000000\n", "budget: {}\n", "budget: give it tokens, cost, or both"},
		{"a negative budget", "  cost: 5\n", "  cost: -1\n", "budget: cost must be a number of dollars"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(polishPipeline, tc.from) {
				t.Fatalf("fixture has no %q", tc.from)
			}
			_, err := Load(writeFiles(t, briefedFiles(strings.Replace(polishPipeline, tc.from, tc.to, 1))))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestALoopStepCanReadItselfAndLaterLoopSteps(t *testing.T) {
	body := strings.Replace(polishPipeline, "if: steps.polish.outputs.iteration == '1' || steps.rereview.outputs.verdict != 'accepted'", "if: steps.fix.outcome != 'failure'", 1)
	if _, err := Load(writeFiles(t, briefedFiles(body))); err != nil {
		t.Fatal(err)
	}
}

func TestExtendsReplacesALoopAndChangesTheBudget(t *testing.T) {
	files := briefedFiles(polishPipeline)
	files["presets/quick.yaml"] = `description: One more try, for less.
extends: briefed
budget:
  cost: 1.5
steps:
  - name: polish
    loop:
      max: 1
      until: steps.rereview.outcome == 'success'
      steps:
        - name: rereview
          agent: publish
  - name: publish
    if: ""
`
	files["presets/strict.yaml"] = "description: Running out fails the job.\nextends: briefed\nsteps:\n  - name: polish\n    continue_on_error: false\n"
	loaded, err := Load(writeFiles(t, files))
	if err != nil {
		t.Fatal(err)
	}
	quick, _ := loaded.Preset("quick")
	if loop := quick.Steps[1].Loop; loop.Max != 1 || len(loop.Steps) != 1 || quick.Steps[1].ContinueOnError {
		t.Fatalf("quick polish = %+v", quick.Steps[1])
	}
	if quick.Budget.Cost != 1.5 || quick.Budget.Tokens != 2000000 {
		t.Fatalf("quick budget = %+v", quick.Budget)
	}
	strict, _ := loaded.Preset("strict")
	if polish := strict.Steps[1]; polish.ContinueOnError || polish.Loop.Max != 3 {
		t.Fatalf("strict polish = %+v", polish)
	}
	base, _ := loaded.Preset("briefed")
	if !base.Steps[1].ContinueOnError || len(base.Steps[1].Loop.Steps) != 2 {
		t.Fatalf("base changed: %+v", base.Steps[1])
	}
}

func TestPipelineSpecRoundTripsALoopAndABudget(t *testing.T) {
	spec, err := ParsePipelineSpec("briefed", polishPipeline)
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParsePipelineSpec("briefed", mustYAML(t, spec))
	if err != nil {
		t.Fatal(err)
	}
	loop := again.Steps[1].Loop
	if loop == nil || loop.Max != 3 || len(loop.Steps) != 2 || again.Budget == nil || *again.Budget.Cost != 5 {
		t.Fatalf("spec = %+v", again)
	}
	if got := len(again.Steps[1].Commands()); got != 3 {
		t.Fatalf("Commands() = %d", got)
	}
}

// A gate among a loop's steps pauses the job each time round, and needs a
// runner that resumes a loop from it.
func TestALoopCanWaitAtAGateEachTimeRound(t *testing.T) {
	pipeline := strings.Replace(polishPipeline, "        - name: rereview\n", "        - name: approve\n          gate:\n            message: Go on?\n            details: fix.md\n            timeout: 24h\n        - name: rereview\n", 1)
	loaded, err := Load(writeFiles(t, briefedFiles(pipeline)))
	if err != nil {
		t.Fatal(err)
	}
	preset, _ := loaded.Preset("briefed")
	approve := preset.Steps[1].Loop.Steps[1]
	if approve.Gate == nil || approve.Gate.Message != "Go on?" || approve.Gate.Details != "fix.md" || approve.Gate.TimeoutMillis != 24*60*60*1000 {
		t.Fatalf("approve = %+v", approve)
	}
	if !slices.Contains(preset.RequiredFeatures(), protocol.FeatureLoopGates) {
		t.Fatalf("RequiredFeatures() = %v, want %s", preset.RequiredFeatures(), protocol.FeatureLoopGates)
	}
	if overridden := preset.WithOverride("codex", ""); overridden.Steps[1].Loop.Steps[1].Harness != "" {
		t.Fatalf("a gate took a harness: %+v", overridden.Steps[1].Loop.Steps[1])
	}
}
