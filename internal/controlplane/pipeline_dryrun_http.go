package controlplane

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/owainlewis/machinist/internal/engine"
	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/runner"
)

// draftName is what a pipeline that has no name yet is called in a dry run.
const draftName = "draft"

type dryRunRequest struct {
	// Name is the pipeline as saved, which the spec replaces for the dry run;
	// empty for a new pipeline.
	Name     string               `json:"name"`
	Spec     factory.PipelineSpec `json:"spec"`
	Inputs   map[string]string    `json:"inputs"`
	Scenario runner.Scenario      `json:"scenario"`
}

// dryRunNeeds is what a runner needs to take the pipeline, and whether one
// that is online now has it.
type dryRunNeeds struct {
	Harnesses []string `json:"harnesses"`
	Labels    []string `json:"labels"`
	// Features are the runner features the pipeline uses; runners from before
	// a feature never take it.
	Features []string `json:"features"`
	Online   int      `json:"online"`
	// MissingHarnesses and MissingLabels are what the closest online runner
	// lacks. Both are empty when one can take the job, or none is online.
	MissingHarnesses []string `json:"missing_harnesses"`
	MissingLabels    []string `json:"missing_labels"`
}

type dryRunResponse struct {
	runner.DryRunResult
	// Pipeline is the pipeline as a job would run it, with what it extends
	// filled in, for the editor to draw.
	Pipeline []presetStepView  `json:"pipeline"`
	Inputs   map[string]string `json:"inputs"`
	Needs    dryRunNeeds       `json:"needs"`
}

// dryRunPipeline checks a pipeline as it is being edited, unsaved, and walks
// it with the job's inputs and what the scenario supposes each step does. It
// changes nothing and runs nothing.
func (s *Server) dryRunPipeline(w http.ResponseWriter, r *http.Request, _ string) {
	var request dryRunRequest
	if !decodeJSON(w, r, maxFactoryRequestBytes, &request) {
		return
	}
	if s.store == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("there is no database"))
		return
	}
	stored, err := readStoredFactory(r.Context(), s.store)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	name := cmp.Or(strings.TrimSpace(request.Name), draftName)
	draft := newFactoryDraft(stored, "")
	if err := draft.putPipeline(name, request.Spec); err != nil {
		writeFactoryError(w, err)
		return
	}
	built, err := factory.Build(draft.source)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	preset, ok := built.Preset(name)
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Errorf("pipeline %s is not found", name))
		return
	}
	inputs, err := preset.ResolveVars(request.Inputs)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	steps := make([]runner.Step, len(preset.Steps))
	for index, step := range preset.Steps {
		steps[index] = preset.EffectiveStep(step)
	}
	result, err := runner.DryRun(steps, inputs, request.Scenario)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	needs := dryRunNeeds{
		Harnesses: orEmpty(built.Needs(preset)),
		Labels:    orEmpty(engine.EffectiveRunsOn(preset, nil)),
		Features:  orEmpty(built.RequiredFeatures(preset)),
	}
	if runners, _, err := s.store.Fleet(r.Context()); err == nil {
		online := s.onlineRunners(runners)
		needs.Online = len(online)
		missingH, missingL := missingRequirements(online, needs.Harnesses, needs.Labels)
		needs.MissingHarnesses, needs.MissingLabels = orEmpty(missingH), orEmpty(missingL)
	}
	if inputs == nil {
		inputs = map[string]string{}
	}
	pipeline := make([]presetStepView, len(steps))
	for index, step := range steps {
		pipeline[index] = presetStepViewOf(built, step)
	}
	writeJSON(w, http.StatusOK, dryRunResponse{DryRunResult: result, Pipeline: pipeline, Inputs: inputs, Needs: needs})
}
