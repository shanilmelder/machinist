package controlplane

import (
	"maps"
	"net/http"
	"slices"

	"github.com/owainlewis/machinist/internal/factory"
)

// recipeView is a recipe as the gallery shows it, against the factory as it
// is now.
type recipeView struct {
	factory.Recipe
	// Adds names the agents the recipe comes with that the factory does not
	// have; starting from it adds them.
	Adds []string `json:"adds"`
	// Needs says what the recipe refers to that neither the factory nor the
	// recipe has, such as "pipeline staged-deploy".
	Needs []string `json:"needs"`
}

func (s *Server) listRecipes(w http.ResponseWriter, r *http.Request, _ string) {
	recipes, err := factory.Recipes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	stored, _ := s.storedForView(r.Context())
	source := stored.source
	views := make([]recipeView, 0, len(recipes))
	for _, recipe := range recipes {
		view := recipeView{Recipe: recipe, Adds: []string{}, Needs: []string{}}
		for _, name := range slices.Sorted(maps.Keys(recipe.Agents)) {
			if _, ok := source.Agents[name]; !ok {
				view.Adds = append(view.Adds, name)
			}
		}
		need := func(kind, name string, have bool) {
			item := kind + " " + name
			if name != "" && !have && !slices.Contains(view.Needs, item) {
				view.Needs = append(view.Needs, item)
			}
		}
		_, hasBase := source.Pipelines[recipe.Spec.Extends]
		need("pipeline", recipe.Spec.Extends, hasBase)
		if recipe.Spec.OnMerge != nil {
			for _, target := range *recipe.Spec.OnMerge {
				_, ok := source.Pipelines[target.Pipeline]
				need("pipeline", target.Pipeline, ok)
			}
		}
		for _, top := range recipe.Spec.Steps {
			_, hasBlock := source.Blocks[top.Uses]
			need("block", top.Uses, hasBlock)
			for _, step := range top.Commands() {
				_, hasAgent := source.Agents[step.Agent]
				_, bundled := recipe.Agents[step.Agent]
				need("agent", step.Agent, hasAgent || bundled)
				if step.Trigger != nil {
					_, ok := source.Pipelines[step.Trigger.Pipeline]
					need("pipeline", step.Trigger.Pipeline, ok)
				}
			}
		}
		views = append(views, view)
	}
	writeJSON(w, http.StatusOK, map[string]any{"recipes": views})
}
