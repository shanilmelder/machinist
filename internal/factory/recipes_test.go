package factory

import (
	"slices"
	"testing"
)

func TestTheRecipesComeWithTheBinary(t *testing.T) {
	recipes, err := Recipes()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, recipe := range recipes {
		names = append(names, recipe.Name)
		if recipe.Description == "" {
			t.Fatalf("recipe %s = %+v", recipe.Name, recipe)
		}
	}
	for _, want := range []string{"cross-model-review", "plan-to-issues", "review-until-accepted", "spec-and-build"} {
		if !slices.Contains(names, want) {
			t.Fatalf("recipes = %v, want %s among them", names, want)
		}
	}
	for _, recipe := range recipes {
		if recipe.Name == "spec-and-build" {
			if _, ok := recipe.Agents["spec"]; !ok {
				t.Fatalf("spec-and-build agents = %v, want spec", recipe.Agents)
			}
		}
	}
}

func TestPlanToIssuesComesWithItsPlannerAndBuilds(t *testing.T) {
	recipes, err := Recipes()
	if err != nil {
		t.Fatal(err)
	}
	for _, recipe := range recipes {
		if recipe.Name != "plan-to-issues" {
			continue
		}
		if planner, ok := recipe.Agents["planner"]; !ok || slices.Contains(planner.Tools, "Bash") || slices.Contains(planner.Tools, "Edit") {
			t.Fatalf("planner = %+v, want one that cannot run commands or edit", planner)
		}
		source, err := ReadFS(Shipped())
		if err != nil {
			t.Fatal(err)
		}
		for name, agent := range recipe.Agents {
			source.Agents[name] = agent
		}
		source.Pipelines[recipe.Name] = recipe.Spec
		if _, err := Build(source); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatal("there is no plan-to-issues recipe")
}
