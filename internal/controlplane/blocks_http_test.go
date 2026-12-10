package controlplane

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/owainlewis/machinist/internal/factory"
)

func TestBlocksAreMadeUsedRenamedAndDeleted(t *testing.T) {
	f := newFactoryFixture(t)
	block := factory.BlockSpec{
		Description: "Review twice, side by side.",
		Steps: []factory.StepSpec{
			{Name: "review", Parallel: &[]factory.StepSpec{{Name: "one", Agent: "implement"}, {Name: "two", Agent: "implement"}}},
		},
	}
	f.mustCall(t, http.MethodPost, "/api/v1/blocks", map[string]any{"name": "pair", "spec": block}, http.StatusCreated)
	f.mustCall(t, http.MethodPost, "/api/v1/blocks", map[string]any{"name": "pair", "spec": block}, http.StatusConflict)
	// A block that would not build is refused, with why.
	bad := factory.BlockSpec{Description: "Reads a pipeline's step.", Steps: []factory.StepSpec{{Name: "x", Run: "true", If: ptr("steps.build.outcome == 'success'")}}}
	f.mustCall(t, http.MethodPost, "/api/v1/blocks", map[string]any{"name": "bad", "spec": bad}, http.StatusBadRequest)

	pipeline := factory.PipelineSpec{Description: "Build and review.", Steps: []factory.StepSpec{
		{Name: "build", Run: "true"},
		{Name: "check", Uses: "pair"},
	}}
	f.mustCall(t, http.MethodPost, "/api/v1/pipelines", map[string]any{"name": "reviewed", "spec": pipeline}, http.StatusCreated)
	pipelines, _ := f.pipelines(t)
	if steps := pipelines["reviewed"].Steps; len(steps) != 2 || steps[1].Name != "check-review" {
		t.Fatalf("reviewed steps = %+v", steps)
	}

	// The list says where a block is used, and it cannot go while it is.
	var listed struct {
		Blocks []blockView `json:"blocks"`
	}
	if err := json.Unmarshal(f.mustCall(t, http.MethodGet, "/api/v1/blocks", nil, http.StatusOK), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Blocks) != 1 || listed.Blocks[0].Version != 1 || len(listed.Blocks[0].UsedBy) != 1 || listed.Blocks[0].UsedBy[0] != "reviewed → check" {
		t.Fatalf("blocks = %+v", listed.Blocks)
	}
	f.mustCall(t, http.MethodDelete, "/api/v1/blocks/pair", nil, http.StatusConflict)

	// Renaming a block takes the pipelines that use it along.
	f.mustCall(t, http.MethodPut, "/api/v1/blocks/pair", map[string]any{"name": "duo", "version": 1, "spec": block}, http.StatusOK)
	pipelines, _ = f.pipelines(t)
	if pipelines["reviewed"].Definition.Spec.Steps[1].Uses != "duo" {
		t.Fatalf("reviewed = %+v", pipelines["reviewed"].Definition.Spec)
	}

	// Renaming an agent reaches a block's branches too.
	var agents struct {
		Agents []struct {
			Name    string `json:"name"`
			Version int64  `json:"version"`
			factory.AgentSpec
		} `json:"agents"`
	}
	if err := json.Unmarshal(f.mustCall(t, http.MethodGet, "/api/v1/agents", nil, http.StatusOK), &agents); err != nil {
		t.Fatal(err)
	}
	for _, agent := range agents.Agents {
		if agent.Name == "implement" {
			f.mustCall(t, http.MethodPut, "/api/v1/agents/implement", map[string]any{"name": "builder", "version": agent.Version, "harness": agent.Harness, "model": agent.Model, "prompt": agent.Prompt}, http.StatusOK)
		}
	}
	if err := json.Unmarshal(f.mustCall(t, http.MethodGet, "/api/v1/blocks", nil, http.StatusOK), &listed); err != nil {
		t.Fatal(err)
	}
	if got := (*listed.Blocks[0].Spec.Steps[0].Parallel)[1].Agent; got != "builder" {
		t.Fatalf("branch agent = %q, want builder", got)
	}

	// Once nothing uses it, it can go.
	pipeline.Steps = pipeline.Steps[:1]
	f.mustCall(t, http.MethodPut, "/api/v1/pipelines/reviewed", map[string]any{"spec": pipeline}, http.StatusOK)
	f.mustCall(t, http.MethodDelete, "/api/v1/blocks/duo", nil, http.StatusNoContent)
}

func TestTheGallerySaysWhatEachRecipeAddsAndNeeds(t *testing.T) {
	f := newFactoryFixture(t)
	var listed struct {
		Recipes []recipeView `json:"recipes"`
	}
	if err := json.Unmarshal(f.mustCall(t, http.MethodGet, "/api/v1/recipes", nil, http.StatusOK), &listed); err != nil {
		t.Fatal(err)
	}
	byName := map[string]recipeView{}
	for _, recipe := range listed.Recipes {
		byName[recipe.Name] = recipe
	}
	if got := byName["spec-and-build"]; len(got.Adds) != 1 || got.Adds[0] != "spec" || len(got.Needs) != 0 {
		t.Fatalf("spec-and-build = adds %v, needs %v", got.Adds, got.Needs)
	}
	if got := byName["ship-and-deploy"]; len(got.Needs) != 1 || got.Needs[0] != "pipeline staged-deploy" {
		t.Fatalf("ship-and-deploy needs %v", got.Needs)
	}
	if got := byName["review-until-accepted"]; len(got.Adds)+len(got.Needs) != 0 || got.Spec.Steps[0].Loop == nil {
		t.Fatalf("review-until-accepted = %+v", got)
	}
}
