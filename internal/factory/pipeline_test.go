package factory

import (
	"io/fs"
	"strings"
	"testing"
)

func TestLoadPipelinesDirectoryAndLegacyPresetsFallback(t *testing.T) {
	t.Run("pipelines directory only", func(t *testing.T) {
		dir := writeFiles(t, map[string]string{
			"pipelines/default.yaml": defaultPreset,
			"pipelines/fast.yaml":    "description: Fast pipeline.\nextends: default\n",
			"automations/nightly.md": "---\nschedule: \"0 6 * * 1\"\ntimezone: UTC\nrepo: owner/repo\npipeline: fast\n---\nCheck the repo.\n",
		})
		loaded, err := Load(dir)
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if p, ok := loaded.Pipeline("default"); !ok || p.Name != "default" {
			t.Fatalf("Pipeline(default) = %+v, %v", p, ok)
		}
		if p, ok := loaded.Pipeline("fast"); !ok || p.Extends != "default" {
			t.Fatalf("Pipeline(fast) = %+v, %v", p, ok)
		}
		if len(loaded.Automations) != 1 || loaded.Automations[0].Preset != "fast" {
			t.Fatalf("Automations = %+v", loaded.Automations)
		}
		if err := loaded.Validate("default", []string{"owner/repo"}); err != nil {
			t.Fatalf("Validate() error = %v", err)
		}
	})

	t.Run("merges disjoint pipelines and legacy presets including extends", func(t *testing.T) {
		dir := writeFiles(t, map[string]string{
			"presets/default.yaml": defaultPreset,
			"pipelines/fast.yaml":  "description: Fast pipeline extending legacy preset.\nextends: default\n",
		})
		loaded, err := Load(dir)
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if _, ok := loaded.Pipeline("default"); !ok {
			t.Fatal("missing default pipeline from presets/")
		}
		fast, ok := loaded.Pipeline("fast")
		if !ok || fast.Extends != "default" || len(fast.Steps) != 2 {
			t.Fatalf("fast = %+v, ok=%v", fast, ok)
		}
	})

	t.Run("rejects duplicate name defined in both pipelines and presets", func(t *testing.T) {
		dir := writeFiles(t, map[string]string{
			"pipelines/default.yaml": defaultPreset,
			"presets/default.yaml":   defaultPreset,
		})
		_, err := Load(dir)
		if err == nil || !strings.Contains(err.Error(), `duplicate pipeline "default"`) || !strings.Contains(err.Error(), "pipelines/default.yaml") || !strings.Contains(err.Error(), "presets/default.yaml") {
			t.Fatalf("Load() err = %v, want duplicate pipeline error naming both files", err)
		}
	})

	t.Run("rejects TOML file in pipelines directory", func(t *testing.T) {
		dir := writeFiles(t, map[string]string{
			"pipelines/old.toml": "[[steps]]\nname = \"b\"\nrun = \"true\"\n",
		})
		_, err := Load(dir)
		if err == nil || !strings.Contains(err.Error(), "is TOML, and Machinist now reads YAML") {
			t.Fatalf("Load() err = %v, want TOML error", err)
		}
	})
}

func TestTriggerOnMergeAndAutomationPipelineAliasesAndConflicts(t *testing.T) {
	t.Run("accepts pipeline key in trigger, on_merge, and automation front matter", func(t *testing.T) {
		dir := writeFiles(t, map[string]string{
			"pipelines/deploy.yaml": `description: Deploy target.
inputs:
  environment:
    description: Target env
steps:
  - name: deploy
    run: echo deploy
`,
			"pipelines/notify.yaml": `description: Notify target.
steps:
  - name: notify
    run: echo notify
`,
			"pipelines/default.yaml": `description: Default pipeline using pipeline key.
on_merge:
  - pipeline: deploy
    vars:
      environment: staging
  - preset: notify
steps:
  - name: build
    run: echo build
  - name: trigger-deploy
    trigger:
      pipeline: deploy
      vars:
        environment: prod
`,
			"automations/nightly.md": `---
schedule: "0 6 * * *"
timezone: UTC
repo: owner/repo
pipeline: default
---
Run nightly pipeline.
`,
		})
		loaded, err := Load(dir)
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		def := loaded.Presets["default"]
		if len(def.OnMerge) != 2 || def.OnMerge[0].Preset != "deploy" || def.OnMerge[1].Preset != "notify" {
			t.Fatalf("OnMerge = %+v", def.OnMerge)
		}
		if got := def.Steps[1].Trigger; got == nil || got.Preset != "deploy" || got.Vars["environment"] != "prod" {
			t.Fatalf("Trigger = %+v", got)
		}
		if len(loaded.Automations) != 1 || loaded.Automations[0].Preset != "default" {
			t.Fatalf("Automations = %+v", loaded.Automations)
		}
	})

	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name: "trigger sets both pipeline and preset (different values)",
			files: map[string]string{
				"pipelines/target.yaml": "description: Target.\nsteps:\n  - name: work\n    run: true\n",
				"pipelines/default.yaml": `description: Bad.
steps:
  - name: kick
    trigger:
      pipeline: target
      preset: other
`,
			},
			want: "trigger cannot set both pipeline and preset",
		},
		{
			name: "trigger sets both preset and pipeline (same value)",
			files: map[string]string{
				"pipelines/target.yaml": "description: Target.\nsteps:\n  - name: work\n    run: true\n",
				"pipelines/default.yaml": `description: Bad.
steps:
  - name: kick
    trigger:
      preset: target
      pipeline: target
`,
			},
			want: "trigger cannot set both pipeline and preset",
		},
		{
			name: "on_merge sets both pipeline and preset",
			files: map[string]string{
				"pipelines/target.yaml": "description: Target.\nsteps:\n  - name: work\n    run: true\n",
				"pipelines/default.yaml": `description: Bad.
on_merge:
  pipeline: target
  preset: target
steps:
  - name: work
    run: true
`,
			},
			want: "on_merge cannot set both pipeline and preset",
		},
		{
			name: "automation front matter sets both pipeline and preset",
			files: map[string]string{
				"pipelines/default.yaml": "description: Default.\nsteps:\n  - name: work\n    run: true\n",
				"automations/nightly.md": "---\nrepo: owner/repo\npipeline: default\npreset: default\n---\nGo.\n",
			},
			want: "cannot set both pipeline and preset",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeFiles(t, tc.files))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load() err = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestShippedFactoryBuilds(t *testing.T) {
	shipped := Shipped()
	if _, err := fs.Stat(shipped, "pipelines/default.yaml"); err != nil {
		t.Fatalf("Shipped() missing pipelines/default.yaml: %v", err)
	}
	source, err := ReadFS(shipped)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := Build(source)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := loaded.Preset("default"); !ok {
		t.Fatal("the starter factory has no default pipeline")
	}
	for _, path := range []string{"agents/implement.md", "scripts/checkout.sh", "prompts/merge-policy.md"} {
		if loaded.Files[path] == "" {
			t.Fatalf("the starter factory has no %s", path)
		}
	}
}
