package controlplane

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
)

func TestADryRunWalksAnUnsavedPipeline(t *testing.T) {
	f := newFactoryFixture(t)
	spec := factory.PipelineSpec{
		Description: "Fix until accepted.",
		Inputs:      map[string]factory.InputSpec{"depth": {Description: "How hard", Default: ptr("quick")}},
		Steps: []factory.StepSpec{
			{Name: "plan", Agent: "implement"},
			{Name: "polish", Loop: &factory.LoopSpec{Max: 3, Until: "steps.check.outputs.verdict == 'accepted'", Steps: []factory.StepSpec{
				{Name: "fix", Agent: "implement", If: ptr("inputs.depth == 'deep'")},
				{Name: "check", Run: "true"},
			}}},
		},
	}
	body := f.mustCall(t, http.MethodPost, "/api/v1/pipelines/dry-run", map[string]any{
		"spec":     spec,
		"inputs":   map[string]string{"depth": "deep"},
		"scenario": runner.Scenario{"check#2": {Outputs: map[string]string{"verdict": "accepted"}}},
	}, http.StatusOK)
	var got struct {
		runner.DryRunResult
		Pipeline []presetStepView  `json:"pipeline"`
		Inputs   map[string]string `json:"inputs"`
		Needs    dryRunNeeds       `json:"needs"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.End != "succeeded" || len(got.Steps) != 6 || got.Steps[5].Name != "check" || got.Steps[5].Iteration != 2 {
		t.Fatalf("dry run = %s", body)
	}
	if len(got.Pipeline) != 2 || got.Pipeline[1].Loop == nil || len(got.Pipeline[1].Loop.Steps) != 2 {
		t.Fatalf("pipeline = %+v", got.Pipeline)
	}
	if got.Inputs["depth"] != "deep" || !slices.Contains(got.Needs.Features, protocol.FeatureLoops) || len(got.Needs.Harnesses) == 0 {
		t.Fatalf("dry run = %s", body)
	}
	// Nothing was saved.
	if pipelines, _ := f.pipelines(t); len(pipelines) == 0 || pipelines[draftName].Name != "" {
		t.Fatalf("pipelines = %+v", pipelines)
	}

	// A pipeline that would not save, or inputs a job could not start with,
	// say why.
	bad := spec
	bad.Steps = []factory.StepSpec{{Name: "polish", Loop: &factory.LoopSpec{Max: 30, Until: "true", Steps: spec.Steps[1].Loop.Steps}}}
	f.mustCall(t, http.MethodPost, "/api/v1/pipelines/dry-run", map[string]any{"spec": bad}, http.StatusBadRequest)
	f.mustCall(t, http.MethodPost, "/api/v1/pipelines/dry-run", map[string]any{"spec": spec, "inputs": map[string]string{"nope": "x"}}, http.StatusBadRequest)
}
