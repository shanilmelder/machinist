package factory

import (
	"slices"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
)

const rulesPipeline = `description: Strict rules for every agent.
rules: [security, prompts/rules.md, security]
steps:
  - name: plan
    agent: implement
  - name: wait
    gate: Go?
  - name: both
    parallel:
      - name: a
        run: a.sh
      - name: b
        agent: publish
`

func rulesFiles(pipeline string) map[string]string {
	files := briefedFiles(pipeline)
	files["prompts/rules.md"] = "Run headless.\n"
	files["prompts/security.md"] = "Never print a secret.\n"
	return files
}

func TestAPipelinesRulesGoToEachOfItsAgentAndRunSteps(t *testing.T) {
	loaded, err := Load(writeFiles(t, rulesFiles(rulesPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	preset, _ := loaded.Preset("briefed")
	want := []string{"security", "rules"}
	if preset.Rules == nil || !slices.Equal(*preset.Rules, want) {
		t.Fatalf("preset rules = %v", preset.Rules)
	}
	plan, wait, both := preset.Steps[0], preset.Steps[1], preset.Steps[2]
	if plan.Rules == nil || !slices.Equal(*plan.Rules, want) || wait.Rules != nil {
		t.Fatalf("plan = %+v, wait = %+v", plan, wait)
	}
	for _, branch := range both.Parallel {
		if branch.Rules == nil || !slices.Equal(*branch.Rules, want) {
			t.Fatalf("branch %s rules = %v", branch.Name, branch.Rules)
		}
	}
	if got := preset.RequiredFeatures(); !slices.Contains(got, protocol.FeatureRules) {
		t.Fatalf("RequiredFeatures() = %v", got)
	}

	// A pipeline that names no rules needs no new runner.
	plain, err := Load(writeFiles(t, rulesFiles(strings.Replace(rulesPipeline, "rules: [security, prompts/rules.md, security]\n", "", 1))))
	if err != nil {
		t.Fatal(err)
	}
	preset, _ = plain.Preset("briefed")
	if preset.Rules != nil || preset.Steps[0].Rules != nil || slices.Contains(preset.RequiredFeatures(), protocol.FeatureRules) {
		t.Fatalf("preset = %+v, features = %v", preset, preset.RequiredFeatures())
	}
}

func TestExtendsKeepsReplacesAndClearsRules(t *testing.T) {
	files := rulesFiles(rulesPipeline)
	files["presets/keeps.yaml"] = "description: Same rules.\nextends: briefed\n"
	files["presets/replaces.yaml"] = "description: Only rules.\nextends: briefed\nrules: [rules]\n"
	files["presets/clears.yaml"] = "description: No rules.\nextends: briefed\nrules: []\n"
	loaded, err := Load(writeFiles(t, files))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{"keeps": {"security", "rules"}, "replaces": {"rules"}, "clears": {}} {
		preset, _ := loaded.Preset(name)
		if preset.Rules == nil || !slices.Equal(*preset.Rules, want) || preset.Steps[0].Rules == nil || !slices.Equal(*preset.Steps[0].Rules, want) {
			t.Fatalf("%s rules = %v, step = %v, want %q", name, preset.Rules, preset.Steps[0].Rules, want)
		}
	}
}

func TestARulesPromptMustBeThere(t *testing.T) {
	for _, tc := range []struct{ rules, want string }{
		{"rules: [missing]", "rules: there is no prompt missing; add prompts/missing.md"},
		{"rules: [../secrets]", `rules: "../secrets" is not the name of a prompt`},
	} {
		_, err := Load(writeFiles(t, rulesFiles(strings.Replace(rulesPipeline, "rules: [security, prompts/rules.md, security]", tc.rules, 1))))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v, want %q", tc.rules, err, tc.want)
		}
	}
}

func TestPipelineSpecRoundTripsRules(t *testing.T) {
	spec, err := ParsePipelineSpec("briefed", rulesPipeline)
	if err != nil {
		t.Fatal(err)
	}
	body, err := spec.YAML()
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParsePipelineSpec("briefed", body)
	if err != nil || again.Rules == nil || !slices.Equal(*again.Rules, []string{"security", "prompts/rules.md", "security"}) {
		t.Fatalf("again = %v, %v", again.Rules, err)
	}
	none, _ := ParsePipelineSpec("none", "description: x\nrules: []\nsteps: [{name: a, run: a.sh}]\n")
	body, _ = none.YAML()
	if again, err := ParsePipelineSpec("none", body); err != nil || again.Rules == nil || len(*again.Rules) != 0 {
		t.Fatalf("an empty rules list did not survive: %q, %v", body, err)
	}
}
