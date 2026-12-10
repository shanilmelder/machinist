package runner

import (
	"fmt"
	"strings"
	"testing"
)

// dryPipeline is a pipeline like the one docs/factory.md shows: plan, a review
// group, a loop that fixes until the reviewer accepts, and a gate.
func dryPipeline() []Step {
	return []Step{
		{Name: "plan", Run: "plan"},
		{Name: "review", Parallel: []Step{
			{Name: "blind", Run: "blind"},
			{Name: "docs", Run: "docs", If: "inputs.docs == 'yes'", ContinueOnError: true},
		}},
		{Name: "polish", If: "steps.blind.outputs.verdict != 'clean'", ContinueOnError: true, Loop: &Loop{Max: 3, Until: "steps.rereview.outputs.verdict == 'accepted'", Steps: []Step{
			{Name: "fix", Run: "fix"},
			{Name: "rereview", Run: "rereview"},
		}}},
		{Name: "ship", Gate: &Gate{Message: "Ship?"}},
		{Name: "publish", If: "steps.polish.outcome != 'failure'", Run: "publish"},
	}
}

// trace is a dry run's steps, one line each, as name[#round]=result.
func trace(result DryRunResult) string {
	var lines []string
	for _, step := range result.Steps {
		name := step.Name
		if step.Iteration > 0 {
			name = fmt.Sprintf("%s#%d", name, step.Iteration)
		}
		lines = append(lines, name+"="+step.Result)
	}
	return strings.Join(lines, " ") + " | " + result.End + " " + result.At
}

func TestADryRunFollowsConditionsGroupsAndLoops(t *testing.T) {
	cases := []struct {
		name     string
		inputs   map[string]string
		scenario Scenario
		want     string
	}{
		{
			"everything succeeds, and the reviewer accepts the second time",
			map[string]string{"docs": "no"},
			Scenario{"rereview": {Outputs: map[string]string{"verdict": "revise"}}, "rereview#2": {Outputs: map[string]string{"verdict": "accepted"}}},
			"plan=runs review=runs blind=runs docs=skipped polish=runs fix#1=runs rereview#1=runs fix#2=runs rereview#2=runs ship=runs publish=runs | succeeded ",
		},
		{
			"a clean review skips the loop",
			nil,
			Scenario{"blind": {Outputs: map[string]string{"verdict": "clean"}}},
			"plan=runs review=runs blind=runs docs=skipped polish=skipped fix=skipped rereview=skipped ship=runs publish=runs | succeeded ",
		},
		{
			"a loop that runs out goes on, and the condition after it sees the failure",
			nil,
			Scenario{},
			"plan=runs review=runs blind=runs docs=skipped polish=continues fix#1=runs rereview#1=runs fix#2=runs rereview#2=runs fix#3=runs rereview#3=runs ship=runs publish=skipped | succeeded ",
		},
		{
			"a failing branch fails the group and the run",
			map[string]string{"docs": "yes"},
			Scenario{"blind": {Outcome: "failure"}},
			"plan=runs review=fails blind=fails docs=not_reached polish=not_reached ship=not_reached publish=not_reached | failed review",
		},
		{
			"a branch with continue_on_error does not",
			map[string]string{"docs": "yes"},
			Scenario{"docs": {Outcome: "failure"}, "rereview": {Outputs: map[string]string{"verdict": "accepted"}}},
			"plan=runs review=continues blind=runs docs=continues polish=runs fix#1=runs rereview#1=runs ship=runs publish=runs | succeeded ",
		},
		{
			"a step in a loop stops the run",
			nil,
			Scenario{"fix#2": {Stop: true}},
			"plan=runs review=runs blind=runs docs=skipped polish=stops fix#1=runs rereview#1=runs fix#2=stops ship=not_reached publish=not_reached | stopped fix",
		},
		{
			"a denied gate fails the run",
			nil,
			Scenario{"polish": {}, "rereview": {Outputs: map[string]string{"verdict": "accepted"}}, "ship": {Outcome: "failure"}},
			"plan=runs review=runs blind=runs docs=skipped polish=runs fix#1=runs rereview#1=runs ship=fails publish=not_reached | failed ship",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := DryRun(dryPipeline(), tc.inputs, tc.scenario)
			if err != nil {
				t.Fatal(err)
			}
			if got := trace(result); got != tc.want {
				t.Fatalf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}
