package factory

import (
	"slices"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
)

const briefedPipeline = `description: A brief per agent, with the notes kept out of sight.
steps:
  - name: implement
    agent: implement
    task: orch/briefs/implement.md
    hide: [.machinist/orchestrator/, notes.md]
  - name: test
    hide: [.machinist/orchestrator]
    run: make test
  - name: publish
    agent: publish
`

func briefedFiles(pipeline string) map[string]string {
	files := validFactory()
	files["agents/implement.md"] = "---\nharness: claude\n---\nImplement it.\n"
	files["agents/publish.md"] = "---\nharness: claude\n---\nOpen the pull request.\n"
	files["presets/briefed.yaml"] = pipeline
	return files
}

func TestATaskBecomesTheAgentsTaskFile(t *testing.T) {
	loaded, err := Load(writeFiles(t, briefedFiles(briefedPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	preset, _ := loaded.Preset("briefed")
	implement, test, publish := preset.Steps[0], preset.Steps[1], preset.Steps[2]
	if implement.Run != `machinist agent implement --task-file "$MACHINIST_DIR/orch/briefs/implement.md"` || implement.Task != "orch/briefs/implement.md" {
		t.Fatalf("implement = %+v", implement)
	}
	if !slices.Equal(implement.Hide, []string{".machinist/orchestrator", "notes.md"}) {
		t.Fatalf("implement hide = %v (a trailing / is dropped)", implement.Hide)
	}
	if test.Run != "make test" || !slices.Equal(test.Hide, []string{".machinist/orchestrator"}) {
		t.Fatalf("test = %+v", test)
	}
	if publish.Run != "machinist agent publish" || publish.Task != "" || publish.Hide != nil {
		t.Fatalf("publish = %+v", publish)
	}
	if got := preset.RequiredFeatures(); !slices.Equal(got, []string{protocol.FeatureTaskAndHide}) {
		t.Fatalf("RequiredFeatures() = %v", got)
	}
	// The harness override keeps both.
	if overridden := preset.WithOverride("codex", ""); overridden.Steps[0].Task == "" || len(overridden.Steps[0].Hide) != 2 {
		t.Fatalf("WithOverride = %+v", overridden.Steps[0])
	}
}

func TestTaskAndHideAreCheckedWhenAPipelineIsSaved(t *testing.T) {
	cases := []struct {
		name, from, to, want string
	}{
		{"task on a run step", "    run: make test", "    task: brief.md\n    run: make test", "step test: task is only for agent steps"},
		{"task leaves the directory", "task: orch/briefs/implement.md", "task: ../secrets.md", "must be a relative path"},
		{"absolute task", "task: orch/briefs/implement.md", "task: /etc/passwd", "must be a relative path"},
		{"task with a space", "task: orch/briefs/implement.md", "task: my brief.md", "must be a relative path"},
		{"hide with a glob", "hide: [.machinist/orchestrator]", "hide: ['*.md']", "must be a relative path"},
		{"hide leaves the workspace", "hide: [.machinist/orchestrator]", "hide: [../other]", "must be a relative path"},
		{"too many hidden", "hide: [.machinist/orchestrator]", "hide: [a, b, c, d, e, f, g, h, i, j, k, l, m, n, o, p, q]", "more than 16 paths"},
		{"hide on a gate", "  - name: publish\n    agent: publish", "  - name: wait\n    gate: Go?\n    hide: [notes.md]\n  - name: publish\n    agent: publish", "hide is only for agent and run steps"},
		{"task on a gate", "  - name: publish\n    agent: publish", "  - name: wait\n    gate: Go?\n    task: brief.md\n  - name: publish\n    agent: publish", "task is only for agent steps"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(briefedPipeline, tc.from) {
				t.Fatalf("fixture has no %q", tc.from)
			}
			_, err := Load(writeFiles(t, briefedFiles(strings.Replace(briefedPipeline, tc.from, tc.to, 1))))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestExtendsChangesAndClearsTaskAndHide(t *testing.T) {
	files := briefedFiles(briefedPipeline)
	files["presets/child.yaml"] = `description: Other briefs, nothing hidden from the tests.
extends: briefed
steps:
  - name: implement
    task: orch/briefs/other.md
  - name: test
    hide: []
  - name: publish
    task: orch/briefs/publish.md
    hide: [notes.md]
`
	files["presets/plain.yaml"] = `description: Implement with a script.
extends: briefed
steps:
  - name: implement
    run: implement.sh
`
	files["presets/cleared.yaml"] = `description: The whole job for every agent.
extends: briefed
steps:
  - name: implement
    task: ""
`
	loaded, err := Load(writeFiles(t, files))
	if err != nil {
		t.Fatal(err)
	}
	child, _ := loaded.Preset("child")
	if child.Steps[0].Run != `machinist agent implement --task-file "$MACHINIST_DIR/orch/briefs/other.md"` || len(child.Steps[0].Hide) != 2 {
		t.Fatalf("child implement = %+v", child.Steps[0])
	}
	if child.Steps[1].Hide != nil {
		t.Fatalf("child test hide = %v, want cleared", child.Steps[1].Hide)
	}
	if child.Steps[2].Task != "orch/briefs/publish.md" || !slices.Equal(child.Steps[2].Hide, []string{"notes.md"}) {
		t.Fatalf("child publish = %+v", child.Steps[2])
	}
	plain, _ := loaded.Preset("plain")
	if plain.Steps[0].Run != "implement.sh" || plain.Steps[0].Task != "" || len(plain.Steps[0].Hide) != 2 {
		t.Fatalf("plain implement = %+v (a run step drops the task, keeps hide)", plain.Steps[0])
	}
	cleared, _ := loaded.Preset("cleared")
	if cleared.Steps[0].Run != "machinist agent implement" || cleared.Steps[0].Task != "" {
		t.Fatalf("cleared implement = %+v", cleared.Steps[0])
	}
	// The base is unchanged.
	base, _ := loaded.Preset("briefed")
	if base.Steps[0].Task != "orch/briefs/implement.md" || base.Steps[1].Hide == nil {
		t.Fatalf("base changed: %+v", base.Steps)
	}
}

func TestATaskOnABaseRunStepIsRefused(t *testing.T) {
	files := briefedFiles(briefedPipeline)
	files["presets/child.yaml"] = "description: Brief the tests.\nextends: briefed\nsteps:\n  - name: test\n    task: brief.md\n"
	if _, err := Load(writeFiles(t, files)); err == nil || !strings.Contains(err.Error(), "step test: task is only for agent steps") {
		t.Fatalf("error = %v", err)
	}
}

func TestPipelineSpecRoundTripsTaskAndHide(t *testing.T) {
	body := briefedPipeline + "  - name: cleared\n    task: \"\"\n    hide: []\n    run: echo\n"
	spec, err := ParsePipelineSpec("briefed", body)
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParsePipelineSpec("briefed", mustYAML(t, spec))
	if err != nil {
		t.Fatal(err)
	}
	first, last := again.Steps[0], again.Steps[len(again.Steps)-1]
	if first.Task == nil || *first.Task != "orch/briefs/implement.md" || first.Hide == nil || len(*first.Hide) != 2 {
		t.Fatalf("first = %+v", first)
	}
	if last.Task == nil || *last.Task != "" || last.Hide == nil || len(*last.Hide) != 0 {
		t.Fatalf("cleared step lost its set-but-empty fields: task %v hide %v", last.Task, last.Hide)
	}
}

func mustYAML(t *testing.T, spec PipelineSpec) string {
	t.Helper()
	body, err := spec.YAML()
	if err != nil {
		t.Fatal(err)
	}
	return body
}
