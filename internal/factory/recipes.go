package factory

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"

	machinistexamples "github.com/owainlewis/machinist/examples"
	"github.com/owainlewis/machinist/internal/harness"
)

// Recipe is a pipeline Machinist comes with, to start a new one from.
type Recipe struct {
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Spec        PipelineSpec `json:"spec"`
	// Agents are the agents the recipe comes with, for a factory that does
	// not have them yet.
	Agents map[string]AgentSpec `json:"agents,omitempty"`
}

// Recipes reads the recipes in examples/pipelines, by name.
func Recipes() ([]Recipe, error) {
	return readRecipes(machinistexamples.Files, "pipelines")
}

func readRecipes(fsys fs.FS, directory string) ([]Recipe, error) {
	sub, err := fs.Sub(fsys, directory)
	if err != nil {
		return nil, err
	}
	bundled := map[string]AgentSpec{}
	if err := eachFile(sub, "agents", ".md", func(name, body string) error {
		agent, err := harness.ParseAgent(name, body)
		if err != nil {
			return err
		}
		bundled[name] = AgentSpec{Harness: agent.Harness, Model: agent.Model, Command: agent.Program, Prompt: agent.Prompt}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("recipe agent: %w", err)
	}
	entries, err := fs.ReadDir(sub, ".")
	if err != nil {
		return nil, err
	}
	var recipes []Recipe
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".yaml")
		if !ok || !entry.Type().IsRegular() {
			continue
		}
		body, err := readFile(sub, entry.Name())
		if err != nil {
			return nil, err
		}
		spec, err := ParsePipelineSpec(name, body)
		if err != nil {
			return nil, fmt.Errorf("recipe %s: %w", name, err)
		}
		recipe := Recipe{Name: name, Description: spec.Description, Spec: spec}
		for _, top := range spec.Steps {
			for _, step := range top.Commands() {
				if agent, ok := bundled[step.Agent]; ok {
					if recipe.Agents == nil {
						recipe.Agents = map[string]AgentSpec{}
					}
					recipe.Agents[step.Agent] = agent
				}
			}
		}
		recipes = append(recipes, recipe)
	}
	slices.SortFunc(recipes, func(a, b Recipe) int { return strings.Compare(a.Name, b.Name) })
	return recipes, nil
}
