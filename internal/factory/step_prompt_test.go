package factory

import (
	"slices"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
)

const promptedPipeline = `description: One agent, a different job in each step.
steps:
  - name: plan
    agent: implement
    prompt: |
      Plan the change. Write the plan to plan.md.
  - name: test
    run: make test
    prompt: Fix what fails.
  - name: publish
    agent: publish
`

func TestAStepsPromptGoesToItsAgents(t *testing.T) {
	loaded, err := Load(writeFiles(t, briefedFiles(promptedPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	preset, _ := loaded.Preset("briefed")
	plan, test, publish := preset.Steps[0], preset.Steps[1], preset.Steps[2]
	if plan.Prompt != "Plan the change. Write the plan to plan.md." || plan.Run != "machinist agent implement" {
		t.Fatalf("plan = %+v", plan)
	}
	if test.Prompt != "Fix what fails." || publish.Prompt != "" {
		t.Fatalf("test = %+v, publish = %+v", test, publish)
	}
	if got := preset.RequiredFeatures(); !slices.Equal(got, []string{protocol.FeatureStepPrompt}) {
		t.Fatalf("RequiredFeatures() = %v", got)
	}
}

func TestAStepsPromptIsChecked(t *testing.T) {
	cases := []struct {
		name, from, to, want string
	}{
		{"on a gate", "  - name: publish\n    agent: publish", "  - name: wait\n    gate: Go?\n    prompt: Be quick.\n  - name: publish\n    agent: publish", "step wait: prompt is only for agent and run steps"},
		{"on a group", "  - name: publish\n    agent: publish", "  - name: both\n    prompt: Be quick.\n    parallel:\n      - name: a\n        run: a.sh\n      - name: b\n        run: b.sh\n  - name: publish\n    agent: publish", "put task, prompt, image, services and continue_on_error on the branches"},
		{"too long", "prompt: Fix what fails.", "prompt: " + strings.Repeat("x", 33<<10), "prompt must be under 32 KiB"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(promptedPipeline, tc.from) {
				t.Fatalf("fixture has no %q", tc.from)
			}
			_, err := Load(writeFiles(t, briefedFiles(strings.Replace(promptedPipeline, tc.from, tc.to, 1))))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestExtendsChangesAndClearsAStepsPrompt(t *testing.T) {
	files := briefedFiles(promptedPipeline)
	files["presets/child.yaml"] = `description: Plan less, test quietly.
extends: briefed
steps:
  - name: plan
    prompt: Plan in three lines.
  - name: test
    prompt: ""
  - name: publish
    prompt: Open it as a draft.
`
	loaded, err := Load(writeFiles(t, files))
	if err != nil {
		t.Fatal(err)
	}
	child, _ := loaded.Preset("child")
	if got := []string{child.Steps[0].Prompt, child.Steps[1].Prompt, child.Steps[2].Prompt}; !slices.Equal(got, []string{"Plan in three lines.", "", "Open it as a draft."}) {
		t.Fatalf("child prompts = %q", got)
	}
	if base, _ := loaded.Preset("briefed"); base.Steps[0].Prompt == "" {
		t.Fatal("the base step lost its prompt")
	}
}

func TestPipelineSpecRoundTripsAStepsPrompt(t *testing.T) {
	spec, err := ParsePipelineSpec("briefed", promptedPipeline)
	if err != nil {
		t.Fatal(err)
	}
	body, err := spec.YAML()
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParsePipelineSpec("briefed", body)
	if err != nil || again.Steps[0].Prompt == nil || *again.Steps[0].Prompt != "Plan the change. Write the plan to plan.md.\n" {
		t.Fatalf("again = %+v, %v", again.Steps[0], err)
	}
}
