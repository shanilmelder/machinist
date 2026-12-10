package factory

import (
	"slices"
	"strings"
	"testing"
)

const reviewBlock = `description: Review side by side, then fix until the reviewer accepts.
steps:
  - name: review
    parallel:
      - name: blind
        agent: implement
      - name: docs
        if: inputs.docs == 'yes'
        run: docs.sh
  - name: polish
    if: steps.blind.outputs.verdict != 'clean'
    loop:
      max: 2
      until: steps.recheck.outputs.verdict == 'accepted'
      steps:
        - name: fix
          agent: implement
        - name: recheck
          agent: publish
`

const usesPipeline = `description: Build, review twice, publish.
inputs:
  docs:
    description: Check the docs too
    default: "no"
steps:
  - name: build
    agent: implement
  - name: first
    uses: review
  - name: second
    if: steps.first-polish.outcome == 'success'
    uses: review
  - name: publish
    if: steps.second-blind.outcome == 'success'
    agent: publish
`

func blockFiles(block, pipeline string) map[string]string {
	files := briefedFiles(pipeline)
	files["blocks/review.yaml"] = block
	return files
}

func names(steps []string) string { return strings.Join(steps, " ") }

func TestABlockTakesThePlaceOfTheStepThatUsesIt(t *testing.T) {
	loaded, err := Load(writeFiles(t, blockFiles(reviewBlock, usesPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	preset, _ := loaded.Preset("briefed")
	var got []string
	for _, step := range preset.Steps {
		got = append(got, step.Name)
	}
	if want := "build first-review first-polish second-review second-polish publish"; names(got) != want {
		t.Fatalf("steps = %s, want %s", names(got), want)
	}
	firstPolish := preset.Steps[2]
	if firstPolish.If != "steps.first-blind.outputs.verdict != 'clean'" || firstPolish.Loop.Until != "steps.first-recheck.outputs.verdict == 'accepted'" || firstPolish.Loop.Steps[1].Name != "first-recheck" {
		t.Fatalf("first-polish = %+v", firstPolish)
	}
	// The using step's condition holds for each of the block's steps.
	if got := preset.Steps[3].If; got != "(steps.first-polish.outcome == 'success')" {
		t.Fatalf("second-review if = %q", got)
	}
	if got := preset.Steps[4].If; got != "(steps.first-polish.outcome == 'success') && (steps.second-blind.outputs.verdict != 'clean')" {
		t.Fatalf("second-polish if = %q", got)
	}
	if branch := preset.Steps[1].Parallel[1]; branch.Name != "first-docs" || branch.If != "inputs.docs == 'yes'" {
		t.Fatalf("first-docs = %+v", branch)
	}
}

func TestBlocksAreCheckedOnTheirOwn(t *testing.T) {
	cases := []struct {
		name, from, to, want string
	}{
		{"a condition reads a pipeline's step", "if: steps.blind.outputs.verdict != 'clean'", "if: steps.build.outcome == 'success'", "block: review: step polish: if: steps.build.outcome names no earlier step"},
		{"an unknown agent", "        - name: fix\n          agent: implement", "        - name: fix\n          agent: nobody", "block: review"},
		{"no description", "description: Review side by side, then fix until the reviewer accepts.\n", "", "give it a description"},
		{"a block uses a block", "  - name: review\n    parallel:", "  - name: inner\n    uses: review\n  - name: review\n    parallel:", "a block cannot use another block"},
		{"placed steps", "  - name: polish\n", "  - name: polish\n    after: review\n", "before and after are for pipelines that extend another"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(reviewBlock, tc.from) {
				t.Fatalf("fixture has no %q", tc.from)
			}
			_, err := Load(writeFiles(t, blockFiles(strings.Replace(reviewBlock, tc.from, tc.to, 1), "description: Plain.\nsteps:\n  - name: build\n    agent: implement\n")))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestAStepThatUsesABlockIsCheckedWhereItIs(t *testing.T) {
	cases := []struct {
		name, from, to, want string
	}{
		{"an unknown block", "uses: review\n  - name: second", "uses: nothing\n  - name: second", "step first: there is no block named nothing"},
		{"more than a using step has", "  - name: first\n    uses: review", "  - name: first\n    uses: review\n    timeout: 5m", "has only name, if, before and after, not a timeout"},
		{"a name clash", "  - name: build\n    agent: implement", "  - name: first-review\n    agent: implement", "first-review"},
		{"a later step reads a block's step that is not there", "steps.second-blind.outcome", "steps.second-nope.outcome", "names no earlier step"},
		{"a branch uses a block", "  - name: build\n    agent: implement", "  - name: build\n    parallel:\n      - name: a\n        uses: review\n      - name: b\n        agent: implement", "only a pipeline's own steps can use a block"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(usesPipeline, tc.from) {
				t.Fatalf("fixture has no %q", tc.from)
			}
			_, err := Load(writeFiles(t, blockFiles(reviewBlock, strings.Replace(usesPipeline, tc.from, tc.to, 1))))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestABlockGoesWhereAnExtendingPipelinePutsIt(t *testing.T) {
	files := blockFiles(reviewBlock, "description: Build then publish.\ninputs:\n  docs:\n    description: Docs too\n    default: \"no\"\nsteps:\n  - name: build\n    agent: implement\n  - name: publish\n    agent: publish\n")
	files["presets/reviewed.yaml"] = "description: With a review.\nextends: briefed\nsteps:\n  - name: check\n    uses: review\n    after: build\n"
	files["presets/early.yaml"] = "description: Review first.\nextends: briefed\nsteps:\n  - name: check\n    uses: review\n    before: build\n"
	loaded, err := Load(writeFiles(t, files))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"reviewed": "build check-review check-polish publish",
		"early":    "check-review check-polish build publish",
	} {
		preset, _ := loaded.Preset(name)
		var got []string
		for _, step := range preset.Steps {
			got = append(got, step.Name)
		}
		if names(got) != want {
			t.Fatalf("%s steps = %s, want %s", name, names(got), want)
		}
	}
}

func TestABlockSpecRoundTrips(t *testing.T) {
	spec, err := ParseBlockSpec("review", reviewBlock)
	if err != nil {
		t.Fatal(err)
	}
	body, err := spec.YAML()
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseBlockSpec("review", body)
	if err != nil || len(again.Steps) != 2 || again.Steps[1].Loop.Max != 2 || !slices.Equal([]string{again.Steps[0].Name}, []string{"review"}) {
		t.Fatalf("again = %+v, %v", again, err)
	}
}

func TestWhereTheCanvasDrawsStepsIsKeptButNeverRun(t *testing.T) {
	const layout = "layout:\n  build:\n    x: 40\n    y: 120.5\n  \":start\":\n    x: 0\n    y: 0\n"
	loaded, err := Load(writeFiles(t, blockFiles(reviewBlock+layout, usesPipeline+layout)))
	if err != nil {
		t.Fatal(err)
	}
	if preset, _ := loaded.Preset("briefed"); len(preset.Steps) != 6 {
		t.Fatalf("steps = %d, want 6", len(preset.Steps))
	}
	spec, err := ParsePipelineSpec("briefed", usesPipeline+layout)
	if err != nil || spec.Layout["build"] != (Position{X: 40, Y: 120.5}) {
		t.Fatalf("layout = %+v, %v", spec.Layout, err)
	}
	for name, bad := range map[string]string{
		"off the canvas": "layout:\n  build:\n    x: 1e9\n    y: 0\n",
		"not a name":     "layout:\n  \"\":\n    x: 1\n    y: 0\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(writeFiles(t, blockFiles(reviewBlock, usesPipeline+bad)))
			if err == nil || !strings.Contains(err.Error(), "layout:") {
				t.Fatalf("error = %v", err)
			}
			_, err = Load(writeFiles(t, blockFiles(reviewBlock+bad, usesPipeline)))
			if err == nil || !strings.Contains(err.Error(), "block: review: layout:") {
				t.Fatalf("block error = %v", err)
			}
		})
	}
}
