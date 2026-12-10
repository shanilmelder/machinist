package factory

import (
	"slices"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
)

const reviewPipeline = `description: Review the change three ways at once.
inputs:
  depth:
    default: full
steps:
  - name: plan
    agent: implement
  - name: review
    if: steps.plan.outcome == 'success'
    hide: [.notes]
    parallel:
      - name: blind
        agent: implement
        task: briefs/blind.md
        timeout: 20m
      - name: edge
        agent: publish
        continue_on_error: true
      - name: gap
        if: inputs.depth == 'full'
        run: gap.sh
  - name: triage
    if: steps.review.outcome == 'success' && steps.edge.outputs.verdict == 'risky'
    run: triage.sh
`

func reviewFiles(pipeline string) map[string]string {
	return briefedFiles(pipeline)
}

func TestAGroupRunsItsBranches(t *testing.T) {
	loaded, err := Load(writeFiles(t, reviewFiles(reviewPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	preset, _ := loaded.Preset("briefed")
	review := preset.Steps[1]
	if review.Name != "review" || review.Run != "" || review.If == "" || !slices.Equal(review.Hide, []string{".notes"}) || len(review.Parallel) != 3 {
		t.Fatalf("review = %+v", review)
	}
	blind, edge, gap := review.Parallel[0], review.Parallel[1], review.Parallel[2]
	if blind.Run != `machinist agent implement --task-file "$MACHINIST_DIR/briefs/blind.md"` || blind.TimeoutMillis != 20*60*1000 {
		t.Fatalf("blind = %+v", blind)
	}
	if !edge.ContinueOnError || edge.Run != "machinist agent publish" {
		t.Fatalf("edge = %+v", edge)
	}
	if gap.If != "inputs.depth == 'full'" || gap.Run != "gap.sh" {
		t.Fatalf("gap = %+v", gap)
	}
	want := []string{protocol.FeatureControlFlow, protocol.FeatureParallel, protocol.FeatureTaskAndHide}
	if got := preset.RequiredFeatures(); !slices.Equal(got, want) {
		t.Fatalf("RequiredFeatures() = %v, want %v", got, want)
	}
	// The agents a group runs are its branches'.
	if got := loaded.StepAgents(preset.EffectiveStep(review)); len(got) != 2 || got[0].Name != "implement" || got[1].Name != "publish" {
		t.Fatalf("StepAgents(review) = %+v", got)
	}
	if found, ok := runner.FindStep(preset.Steps, "edge"); !ok || !found.ContinueOnError {
		t.Fatalf("FindStep(edge) = %+v, %v", found, ok)
	}
	// A run-level harness override reaches every branch.
	overridden := preset.WithOverride("codex", "")
	for _, branch := range overridden.Steps[1].Parallel {
		if branch.Harness != "codex" {
			t.Fatalf("branch %s harness = %q", branch.Name, branch.Harness)
		}
	}
}

func TestGroupsAreCheckedWhenAPipelineIsSaved(t *testing.T) {
	cases := []struct {
		name, from, to, want string
	}{
		{"one branch", "      - name: edge\n        agent: publish\n        continue_on_error: true\n      - name: gap\n        if: inputs.depth == 'full'\n        run: gap.sh\n", "", "a group has 2 to 8 branches, not 1"},
		{"a gate branch", "      - name: gap\n        if: inputs.depth == 'full'\n        run: gap.sh", "      - name: gap\n        gate: Go?", "a branch is an agent or run step"},
		{"a nested group", "      - name: gap\n        if: inputs.depth == 'full'\n        run: gap.sh", "      - name: gap\n        parallel:\n          - name: a\n            run: a\n          - name: b\n            run: b", "a branch cannot hold a group or a loop"},
		{"a branch hides", "        run: gap.sh", "        run: gap.sh\n        hide: [notes]", "hide them on the group"},
		{"an empty branch", "        if: inputs.depth == 'full'\n        run: gap.sh", "        if: inputs.depth == 'full'", "give a branch agent or run"},
		{"a group with a command", "    hide: [.notes]", "    hide: [.notes]\n    run: echo", "cannot have agent, run, gate or trigger"},
		{"a group with a timeout", "    hide: [.notes]", "    hide: [.notes]\n    timeout: 5m", "on the branches, not the group"},
		{"a group that goes on", "    hide: [.notes]", "    hide: [.notes]\n    continue_on_error: true", "on the branches, not the group"},
		{"a branch named like a step", "      - name: gap", "      - name: plan", "step plan is listed twice"},
		{"a branch reads a sibling", "        if: inputs.depth == 'full'", "        if: steps.blind.outcome == 'success'", "steps.blind.outcome names no earlier step; a branch can read only steps before its group"},
		{"a branch reads its group", "        if: inputs.depth == 'full'", "        if: steps.review.outcome == 'success'", "names no earlier step"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(reviewPipeline, tc.from) {
				t.Fatalf("fixture has no %q", tc.from)
			}
			_, err := Load(writeFiles(t, reviewFiles(strings.Replace(reviewPipeline, tc.from, tc.to, 1))))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestExtendsReplacesAGroupWhole(t *testing.T) {
	files := reviewFiles(reviewPipeline)
	files["presets/quick.yaml"] = `description: Two quick reviews, and lint beside them.
extends: briefed
steps:
  - name: review
    parallel:
      - name: blind
        agent: implement
      - name: edge
        run: make lint
  - name: smoke
    after: plan
    parallel:
      - name: unit
        run: make unit
      - name: e2e
        run: make e2e
`
	files["presets/serial.yaml"] = `description: Review in one step.
extends: briefed
steps:
  - name: review
    run: review.sh
  - name: triage
    if: ""
`
	files["presets/unconditional.yaml"] = `description: Always review.
extends: briefed
steps:
  - name: review
    if: ""
`
	loaded, err := Load(writeFiles(t, files))
	if err != nil {
		t.Fatal(err)
	}
	quick, _ := loaded.Preset("quick")
	names := []string{}
	for _, step := range runner.Flatten(quick.Steps) {
		names = append(names, step.Name)
	}
	if got := strings.Join(names, " "); got != "plan smoke unit e2e review blind edge triage" {
		t.Fatalf("quick steps = %s", got)
	}
	if review := quick.Steps[2]; review.If != "" || review.Hide != nil {
		t.Fatalf("a group replaces the base whole, condition and hide too: %+v", review)
	}
	serial, _ := loaded.Preset("serial")
	if review := serial.Steps[1]; review.Run != "review.sh" || review.Parallel != nil || review.Hide != nil {
		t.Fatalf("serial review = %+v", review)
	}
	unconditional, _ := loaded.Preset("unconditional")
	if review := unconditional.Steps[1]; review.If != "" || len(review.Parallel) != 3 || len(review.Hide) != 1 {
		t.Fatalf("unconditional review = %+v", review)
	}
	// The base is unchanged.
	base, _ := loaded.Preset("briefed")
	if len(base.Steps[1].Parallel) != 3 || base.Steps[1].If == "" {
		t.Fatalf("base changed: %+v", base.Steps[1])
	}
}

func TestExtendsCannotPutAStepsFieldsOnAGroup(t *testing.T) {
	files := reviewFiles(reviewPipeline)
	files["presets/child.yaml"] = "description: Longer reviews.\nextends: briefed\nsteps:\n  - name: review\n    timeout: 1h\n"
	if _, err := Load(writeFiles(t, files)); err == nil || !strings.Contains(err.Error(), "is a group") {
		t.Fatalf("error = %v", err)
	}
}

func TestPipelineSpecRoundTripsAGroup(t *testing.T) {
	spec, err := ParsePipelineSpec("briefed", reviewPipeline)
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParsePipelineSpec("briefed", mustYAML(t, spec))
	if err != nil {
		t.Fatal(err)
	}
	review := again.Steps[1]
	if review.Parallel == nil || len(*review.Parallel) != 3 || (*review.Parallel)[0].Task == nil || *(*review.Parallel)[0].Task != "briefs/blind.md" {
		t.Fatalf("review = %+v", review)
	}
	if got := len(review.Commands()); got != 4 {
		t.Fatalf("Commands() = %d", got)
	}
}
