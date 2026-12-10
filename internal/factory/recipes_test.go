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
	for _, want := range []string{"cross-model-review", "review-until-accepted", "spec-and-build"} {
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
