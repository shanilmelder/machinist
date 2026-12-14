package factory

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
	"go.yaml.in/yaml/v3"
)

const keepPipeline = `description: Keep the orchestrator's folder across a resume.
keep: [orch, orch/, notes/state.md]
steps:
  - name: plan
    agent: implement
`

func TestKeepIsReadAndNeedsARunnerThatKeeps(t *testing.T) {
	loaded, err := Load(writeFiles(t, briefedFiles(keepPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	preset, _ := loaded.Preset("briefed")
	if want := []string{"orch", "notes/state.md"}; !slices.Equal(preset.Keep, want) {
		t.Fatalf("keep = %v, want %v", preset.Keep, want)
	}
	if !slices.Contains(preset.RequiredFeatures(), protocol.FeatureKeep) {
		t.Fatalf("RequiredFeatures() = %v", preset.RequiredFeatures())
	}
	if copied := preset.WithOverride("claude", "opus"); !slices.Equal(copied.Keep, preset.Keep) {
		t.Fatalf("WithOverride keep = %v", copied.Keep)
	}

	plain, err := Load(writeFiles(t, briefedFiles(strings.Replace(keepPipeline, "keep: [orch, orch/, notes/state.md]\n", "", 1))))
	if err != nil {
		t.Fatal(err)
	}
	preset, _ = plain.Preset("briefed")
	if preset.Keep != nil || slices.Contains(preset.RequiredFeatures(), protocol.FeatureKeep) {
		t.Fatalf("keep = %v, features = %v", preset.Keep, preset.RequiredFeatures())
	}
}

func TestKeepRefusesBadPaths(t *testing.T) {
	for name, keep := range map[string]string{
		"parent":       "[../orch]",
		"absolute":     "[/etc]",
		"dot segment":  "[orch/./x]",
		"empty":        `[""]`,
		"space":        `["my notes"]`,
		"scripts":      "[scripts]",
		"under agents": "[agents/x.md]",
		"steps file":   "[steps.json]",
		"prompt":       "[prompt.md]",
		"too many":     "[a, b, c, d, e, f, g, h, i]",
	} {
		t.Run(name, func(t *testing.T) {
			pipeline := strings.Replace(keepPipeline, "[orch, orch/, notes/state.md]", keep, 1)
			if _, err := Load(writeFiles(t, briefedFiles(pipeline))); err == nil || !strings.Contains(err.Error(), "keep") {
				t.Fatalf("keep %s: err = %v", keep, err)
			}
		})
	}
}

func TestExtendsKeepsReplacesAndClearsKeep(t *testing.T) {
	files := briefedFiles(keepPipeline)
	files["presets/inherits.yaml"] = "description: Same.\nextends: briefed\n"
	files["presets/replaces.yaml"] = "description: Other.\nextends: briefed\nkeep: [briefs]\n"
	files["presets/clears.yaml"] = "description: None.\nextends: briefed\nkeep: []\n"
	loaded, err := Load(writeFiles(t, files))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{"inherits": {"orch", "notes/state.md"}, "replaces": {"briefs"}, "clears": nil} {
		preset, _ := loaded.Preset(name)
		if !slices.Equal(preset.Keep, want) {
			t.Fatalf("%s keep = %v, want %v", name, preset.Keep, want)
		}
		if needs := slices.Contains(preset.RequiredFeatures(), protocol.FeatureKeep); needs != (len(want) > 0) {
			t.Fatalf("%s features = %v", name, preset.RequiredFeatures())
		}
	}
}

// The spec the API and the store keep round-trips keep, set or cleared.
func TestPipelineSpecRoundTripsKeep(t *testing.T) {
	for _, body := range []string{`{"keep":["orch","notes"]}`, `{"keep":[]}`, `{}`} {
		var spec PipelineSpec
		if err := json.Unmarshal([]byte(body), &spec); err != nil {
			t.Fatal(err)
		}
		again, err := json.Marshal(spec)
		if err != nil {
			t.Fatal(err)
		}
		if string(again) != body {
			t.Fatalf("json %s became %s", body, again)
		}
		out, err := yaml.Marshal(spec)
		if err != nil {
			t.Fatal(err)
		}
		var back PipelineSpec
		if err := yaml.Unmarshal(out, &back); err != nil {
			t.Fatal(err)
		}
		if (spec.Keep == nil) != (back.Keep == nil) || (spec.Keep != nil && !slices.Equal(*spec.Keep, *back.Keep)) {
			t.Fatalf("yaml %s lost keep: %s", body, out)
		}
	}
}
