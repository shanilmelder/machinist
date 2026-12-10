package factory

import (
	"slices"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
)

const flowPipeline = `description: Plan, then build in the way the plan chose.
inputs:
  environment:
    default: staging
steps:
  - name: plan
    run: echo "mode=small" >> "$MACHINIST_OUTPUT"
  - name: spec
    if: steps.plan.outputs.mode == 'full'
    run: echo spec
  - name: test
    continue_on_error: true
    run: go test ./...
  - name: approve
    if: inputs.environment == 'production'
    gate: Ship it?
  - name: notify
    if: steps.test.outcome == 'failure'
    trigger: notify
  - name: report
    run: echo done
`

func flowFiles(pipeline string) map[string]string {
	files := validFactory()
	files["presets/flow.yaml"] = pipeline
	files["presets/notify.yaml"] = "description: Tell the team.\nsteps:\n  - name: tell\n    run: echo told\n"
	return files
}

func TestStepsCarryConditionsAndContinueOnError(t *testing.T) {
	loaded, err := Load(writeFiles(t, flowFiles(flowPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	preset, _ := loaded.Preset("flow")
	byName := map[string]int{}
	for i, step := range preset.Steps {
		byName[step.Name] = i
	}
	steps := preset.Steps
	if got := steps[byName["spec"]].If; got != "steps.plan.outputs.mode == 'full'" {
		t.Fatalf("spec if = %q", got)
	}
	if !steps[byName["test"]].ContinueOnError || steps[byName["plan"]].ContinueOnError {
		t.Fatalf("continue_on_error = test %t, plan %t", steps[byName["test"]].ContinueOnError, steps[byName["plan"]].ContinueOnError)
	}
	if steps[byName["approve"]].If == "" || steps[byName["approve"]].Gate == nil {
		t.Fatalf("approve = %+v", steps[byName["approve"]])
	}
	if steps[byName["notify"]].If == "" || steps[byName["notify"]].Trigger == nil {
		t.Fatalf("notify = %+v", steps[byName["notify"]])
	}
	if got := preset.RequiredFeatures(); !slices.Equal(got, []string{protocol.FeatureControlFlow}) {
		t.Fatalf("RequiredFeatures() = %v", got)
	}
	if plain, _ := loaded.Preset("default"); len(plain.RequiredFeatures()) != 0 {
		t.Fatalf("default RequiredFeatures() = %v", plain.RequiredFeatures())
	}
	// The harness override path must keep both fields.
	overridden := preset.WithOverride("codex", "")
	if overridden.Steps[byName["spec"]].If == "" || !overridden.Steps[byName["test"]].ContinueOnError {
		t.Fatalf("WithOverride dropped control flow: %+v", overridden.Steps)
	}
}

func TestConditionsAreCheckedWhenAPipelineIsSaved(t *testing.T) {
	cases := []struct {
		name, from, to, want string
	}{
		{"bad syntax", "if: steps.plan.outputs.mode == 'full'", "if: steps.plan.outputs.mode = 'full'", "step spec: if: use =="},
		{"later step", "if: steps.plan.outputs.mode == 'full'", "if: steps.report.outcome == 'success'", "steps.report.outcome names no earlier step"},
		{"unknown step", "if: steps.plan.outputs.mode == 'full'", "if: steps.nope.outcome == 'success'", "steps.nope.outcome names no earlier step"},
		{"itself", "if: steps.plan.outputs.mode == 'full'", "if: steps.spec.outcome == 'success'", "steps.spec.outcome is this step"},
		{"undeclared input", "if: inputs.environment == 'production'", "if: inputs.region == 'eu'", "inputs.region is not an input of this pipeline"},
		{"continue on a gate", "    if: inputs.environment == 'production'\n    gate: Ship it?", "    continue_on_error: true\n    gate: Ship it?", "continue_on_error is only for agent and run steps"},
		{"continue on a trigger", "    if: steps.test.outcome == 'failure'\n    trigger: notify", "    continue_on_error: true\n    trigger: notify", "continue_on_error is only for agent and run steps"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(flowPipeline, tc.from) {
				t.Fatalf("fixture has no %q", tc.from)
			}
			_, err := Load(writeFiles(t, flowFiles(strings.Replace(flowPipeline, tc.from, tc.to, 1))))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestExtendsSetsAndClearsConditions(t *testing.T) {
	files := flowFiles(flowPipeline)
	files["presets/child.yaml"] = `description: Always write a spec, and stop on a failing test.
extends: flow
steps:
  - name: spec
    if: ""
  - name: test
    continue_on_error: false
  - name: report
    if: steps.spec.outcome == 'success'
  - name: lint
    after: test
    continue_on_error: true
    if: steps.test.outcome == 'success'
    run: make lint
`
	loaded, err := Load(writeFiles(t, files))
	if err != nil {
		t.Fatal(err)
	}
	child, _ := loaded.Preset("child")
	got := map[string]string{}
	var order []string
	for _, step := range child.Steps {
		order = append(order, step.Name)
		got[step.Name] = step.If
		if step.ContinueOnError {
			got[step.Name] += " +continue"
		}
	}
	want := map[string]string{
		"plan":    "",
		"spec":    "",
		"test":    "",
		"lint":    "steps.test.outcome == 'success' +continue",
		"approve": "inputs.environment == 'production'",
		"notify":  "steps.test.outcome == 'failure'",
		"report":  "steps.spec.outcome == 'success'",
	}
	for name, condition := range want {
		if got[name] != condition {
			t.Errorf("%s = %q, want %q", name, got[name], condition)
		}
	}
	if strings.Join(order, ",") != "plan,spec,test,lint,approve,notify,report" {
		t.Fatalf("order = %v", order)
	}
	// The base is unchanged.
	base, _ := loaded.Preset("flow")
	if base.Steps[1].If == "" || !base.Steps[2].ContinueOnError {
		t.Fatalf("base changed: %+v", base.Steps)
	}
}

func TestPipelineSpecRoundTripsControlFlow(t *testing.T) {
	spec, err := ParsePipelineSpec("flow", flowPipeline+"  - name: cleared\n    if: \"\"\n    run: echo\n")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Steps[1].If == nil || *spec.Steps[1].If != "steps.plan.outputs.mode == 'full'" {
		t.Fatalf("spec if = %v", spec.Steps[1].If)
	}
	if spec.Steps[2].ContinueOnError == nil || !*spec.Steps[2].ContinueOnError {
		t.Fatalf("test continue_on_error = %v", spec.Steps[2].ContinueOnError)
	}
	cleared := spec.Steps[len(spec.Steps)-1]
	if cleared.If == nil || *cleared.If != "" {
		t.Fatalf("cleared if = %v", cleared.If)
	}
	body, err := spec.YAML()
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParsePipelineSpec("flow", body)
	if err != nil {
		t.Fatal(err)
	}
	last := again.Steps[len(again.Steps)-1]
	if last.If == nil || *last.If != "" || again.Steps[2].ContinueOnError == nil {
		t.Fatalf("round trip lost fields:\n%s", body)
	}
}
