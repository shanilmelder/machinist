package controlplane

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/protocol"
)

// A pipeline's kept paths are saved, listed, refused when unsafe, and make a
// dry run say the pipeline needs a runner that keeps them.
func TestPipelineKeepRoundTripsThroughTheAPI(t *testing.T) {
	f := newFactoryFixture(t)
	keep := []string{"orch", "notes/state.md"}
	spec := factory.PipelineSpec{
		Description: "Keep the briefs across a resume.",
		Keep:        &keep,
		Steps:       []factory.StepSpec{{Name: "build", Agent: "implement"}},
	}
	f.mustCall(t, http.MethodPost, "/api/v1/pipelines", map[string]any{"name": "kept", "spec": spec}, http.StatusCreated)

	pipelines, _ := f.pipelines(t)
	got := pipelines["kept"].Definition
	if got == nil || got.Spec.Keep == nil || !slices.Equal(*got.Spec.Keep, keep) {
		t.Fatalf("definition = %+v", got)
	}
	var listed struct {
		Pipelines []struct {
			Name string   `json:"name"`
			Keep []string `json:"keep"`
		} `json:"pipelines"`
	}
	if err := json.Unmarshal(f.mustCall(t, http.MethodGet, "/api/v1/pipelines", nil, http.StatusOK), &listed); err != nil {
		t.Fatal(err)
	}
	for _, pipeline := range listed.Pipelines {
		if pipeline.Name == "kept" && !slices.Equal(pipeline.Keep, keep) {
			t.Fatalf("listed keep = %v", pipeline.Keep)
		}
	}

	var dry struct {
		Needs struct {
			Features []string `json:"features"`
		} `json:"needs"`
	}
	if err := json.Unmarshal(f.mustCall(t, http.MethodPost, "/api/v1/pipelines/dry-run", map[string]any{"name": "kept", "spec": spec}, http.StatusOK), &dry); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(dry.Needs.Features, protocol.FeatureKeep) {
		t.Fatalf("dry run features = %v", dry.Needs.Features)
	}

	bad := []string{"scripts"}
	spec.Keep = &bad
	body := f.mustCall(t, http.MethodPut, "/api/v1/pipelines/kept", map[string]any{"version": 1, "spec": spec}, http.StatusBadRequest)
	if !strings.Contains(string(body), "keep") {
		t.Fatalf("refusal = %s", body)
	}
}
