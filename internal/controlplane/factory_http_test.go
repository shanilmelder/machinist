package controlplane

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/tickets"
)

// newFactoryFixture is a fixture whose pipelines come from the database, as
// they do in a running control plane: the starter factory imported on first
// start.
func newFactoryFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	cfg, loaded, err := LoadFactory(t.Context(), f.store, testConfig(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	server, err := New(cfg, f.store, loaded, "v1.2.3", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f.server = server
	f.http.Config.Handler = server.Handler()
	return f
}

type listedPipeline struct {
	Name       string `json:"name"`
	Steps      []struct{ Name, Run string }
	Definition *struct {
		Spec    factory.PipelineSpec `json:"spec"`
		Version int64                `json:"version"`
		UsedBy  []string             `json:"used_by"`
	} `json:"definition"`
}

func (f *fixture) pipelines(t *testing.T) (map[string]listedPipeline, string) {
	t.Helper()
	response, body := f.call(t, http.MethodGet, "/api/v1/pipelines", f.token, nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET pipelines = %d %s", response.StatusCode, body)
	}
	var listed struct {
		Pipelines []listedPipeline `json:"pipelines"`
		Default   string           `json:"default"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		t.Fatal(err)
	}
	byName := map[string]listedPipeline{}
	for _, pipeline := range listed.Pipelines {
		byName[pipeline.Name] = pipeline
	}
	return byName, listed.Default
}

func (f *fixture) mustCall(t *testing.T, method, path string, body any, want int) []byte {
	t.Helper()
	response, data := f.call(t, method, path, f.token, body)
	if response.StatusCode != want {
		t.Fatalf("%s %s = %d %s, want %d", method, path, response.StatusCode, data, want)
	}
	return data
}

func TestTheFactoryIsImportedOnceFromTheFolder(t *testing.T) {
	store := openTestStore(t)
	directory := t.TempDir()
	write := func(path, body string) {
		full := filepath.Join(directory, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("agents/impl.md", "---\nharness: claude\n---\nDo it.\n")
	write("pipelines/main.yaml", "description: Main.\nsteps:\n  - name: work\n    agent: impl\n  - name: ship\n    run: sh scripts/ship.sh\n")
	write("scripts/ship.sh", "#!/bin/sh\necho ship\n")
	write("prompts/rules.md", "Be careful.\n")
	write("automations/nightly.md", "---\nrepo: owner/repo\npipeline: main\nschedule: \"0 3 * * *\"\ntimezone: UTC\n---\nTidy up.\n")
	cfg := testConfig()
	cfg.Server.Factory = directory
	cfg.Server.DefaultPreset = ""
	cfg.Server.DefaultPipeline = "main"

	var log bytes.Buffer
	got, loaded, err := LoadFactory(t.Context(), store, cfg, &log)
	if err != nil {
		t.Fatal(err)
	}
	if got.Server.EffectiveDefaultPipeline() != "main" || loaded.Presets["main"].Steps[0].Run != "machinist agent impl" || loaded.Files["scripts/ship.sh"] == "" || loaded.Files["prompts/rules.md"] == "" || loaded.Files["agents/impl.md"] == "" {
		t.Fatalf("imported factory = %+v", loaded)
	}
	if automation, err := store.Automation(t.Context(), "nightly"); err != nil || automation.Pipeline != "main" || automation.Schedule != "0 3 * * *" || automation.CreatedBy != importActor {
		t.Fatalf("automation = %+v, %v", automation, err)
	}
	if !strings.Contains(log.String(), "imported 1 pipeline, 1 agent, 2 scripts and prompts and 1 automation from "+directory) {
		t.Fatalf("log = %q", log.String())
	}

	// The folder is not read again: changing or removing it changes nothing.
	if err := os.RemoveAll(directory); err != nil {
		t.Fatal(err)
	}
	cfg.Server.DefaultPipeline = "elsewhere"
	again, reloaded, err := LoadFactory(t.Context(), store, cfg, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if again.Server.EffectiveDefaultPipeline() != "main" || len(reloaded.Presets) != 1 {
		t.Fatalf("second start = %q, %+v", again.Server.EffectiveDefaultPipeline(), reloaded.Presets)
	}
}

func TestAFreshInstallStartsWithTheStarterFactory(t *testing.T) {
	f := newFactoryFixture(t)
	pipelines, def := f.pipelines(t)
	if def != "default" || pipelines["default"].Definition == nil || pipelines["default"].Definition.Version != 1 {
		t.Fatalf("default = %q, pipelines = %+v", def, pipelines)
	}
	if uses := pipelines["default"].Definition.UsedBy; len(uses) == 0 || uses[0] != "it is the default pipeline" {
		t.Fatalf("used_by = %v", uses)
	}
}

func TestPipelinesAreMadeEditedRenamedAndDeleted(t *testing.T) {
	f := newFactoryFixture(t)
	message := "Ship it?"
	spec := factory.PipelineSpec{
		Description: "Build then wait.",
		Inputs:      map[string]factory.InputSpec{"env": {Description: "Where to", Default: ptr("staging")}},
		Steps: []factory.StepSpec{
			{Name: "build", Agent: "implement", Timeout: "30m"},
			{Name: "approve", Gate: &factory.GateSpec{Message: &message}},
			{Name: "ship", Run: "true"},
		},
	}
	f.mustCall(t, http.MethodPost, "/api/v1/pipelines", map[string]any{"name": "careful", "spec": spec}, http.StatusCreated)
	f.mustCall(t, http.MethodPost, "/api/v1/pipelines", map[string]any{"name": "careful", "spec": spec}, http.StatusConflict)

	// Another pipeline starts careful, so a rename must follow into it.
	caller := factory.PipelineSpec{Description: "Calls careful.", Steps: []factory.StepSpec{{Name: "go", Trigger: &factory.TargetSpec{Pipeline: "careful"}}}}
	f.mustCall(t, http.MethodPost, "/api/v1/pipelines", map[string]any{"name": "caller", "spec": caller}, http.StatusCreated)

	pipelines, _ := f.pipelines(t)
	got := pipelines["careful"]
	if got.Definition == nil || got.Definition.Version != 1 || len(got.Steps) != 3 || got.Steps[0].Run != "machinist agent implement" {
		t.Fatalf("careful = %+v", got)
	}

	// Reordering the steps is a save of the new order.
	spec.Steps[0], spec.Steps[2] = spec.Steps[2], spec.Steps[0]
	f.mustCall(t, http.MethodPut, "/api/v1/pipelines/careful", map[string]any{"version": 1, "spec": spec}, http.StatusOK)
	pipelines, _ = f.pipelines(t)
	if steps := pipelines["careful"].Steps; steps[0].Name != "ship" || steps[1].Name != "approve" || steps[2].Name != "build" {
		t.Fatalf("steps after reorder = %+v", steps)
	}
	// A save made on top of an older version is refused.
	f.mustCall(t, http.MethodPut, "/api/v1/pipelines/careful", map[string]any{"version": 1, "spec": spec}, http.StatusConflict)

	// An invalid pipeline is refused with the reason, and nothing changes.
	bad := spec
	bad.Steps = []factory.StepSpec{{Name: "build", Agent: "nobody"}}
	body := f.mustCall(t, http.MethodPut, "/api/v1/pipelines/careful", map[string]any{"version": 2, "spec": bad}, http.StatusBadRequest)
	if !strings.Contains(string(body), `agent \"nobody\"`) {
		t.Fatalf("error = %s", body)
	}

	// Rename: the caller's trigger follows.
	f.mustCall(t, http.MethodPut, "/api/v1/pipelines/careful", map[string]any{"name": "cautious", "version": 2, "spec": spec}, http.StatusOK)
	pipelines, _ = f.pipelines(t)
	if _, ok := pipelines["careful"]; ok {
		t.Fatal("careful still exists after the rename")
	}
	if trigger := pipelines["caller"].Definition.Spec.Steps[0].Trigger; trigger == nil || trigger.Pipeline != "cautious" {
		t.Fatalf("caller's trigger = %+v", trigger)
	}

	// cautious is used by caller, so it cannot be deleted until caller is.
	body = f.mustCall(t, http.MethodDelete, "/api/v1/pipelines/cautious", nil, http.StatusConflict)
	if !strings.Contains(string(body), "pipeline caller starts it") {
		t.Fatalf("error = %s", body)
	}
	f.mustCall(t, http.MethodDelete, "/api/v1/pipelines/caller", nil, http.StatusNoContent)
	f.mustCall(t, http.MethodDelete, "/api/v1/pipelines/cautious", nil, http.StatusNoContent)
	f.mustCall(t, http.MethodDelete, "/api/v1/pipelines/cautious", nil, http.StatusNotFound)
}

func TestTheDefaultPipelineCanBeChangedAndFollowsARename(t *testing.T) {
	f := newFactoryFixture(t)
	if _, err := f.store.CreateAutomation(t.Context(), tickets.Automation{Name: "nightly", Repo: "owner/repo", Pipeline: "default", Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	body := f.mustCall(t, http.MethodDelete, "/api/v1/pipelines/default", nil, http.StatusConflict)
	if !strings.Contains(string(body), "it is the default pipeline") || !strings.Contains(string(body), "automation nightly") {
		t.Fatalf("error = %s", body)
	}

	pipelines, _ := f.pipelines(t)
	spec := pipelines["default"].Definition.Spec
	f.mustCall(t, http.MethodPut, "/api/v1/pipelines/default", map[string]any{"name": "standard", "spec": spec}, http.StatusOK)
	_, def := f.pipelines(t)
	if def != "standard" || f.server.state().config.Server.EffectiveDefaultPipeline() != "standard" {
		t.Fatalf("default after rename = %q", def)
	}
	if automation, _ := f.store.Automation(t.Context(), "nightly"); automation.Pipeline != "standard" {
		t.Fatalf("automation pipeline = %q", automation.Pipeline)
	}

	// A pipeline with required inputs cannot be the default.
	required := factory.PipelineSpec{Description: "Needs input.", Inputs: map[string]factory.InputSpec{"target": {}}, Steps: []factory.StepSpec{{Name: "work", Run: "true"}}}
	f.mustCall(t, http.MethodPost, "/api/v1/pipelines", map[string]any{"name": "picky", "spec": required}, http.StatusCreated)
	body = f.mustCall(t, http.MethodPut, "/api/v1/settings/default-pipeline", map[string]string{"name": "picky"}, http.StatusBadRequest)
	if !strings.Contains(string(body), "required inputs") {
		t.Fatalf("error = %s", body)
	}
	simple := factory.PipelineSpec{Description: "Simple.", Steps: []factory.StepSpec{{Name: "work", Run: "true"}}}
	f.mustCall(t, http.MethodPost, "/api/v1/pipelines", map[string]any{"name": "simple", "spec": simple}, http.StatusCreated)
	f.mustCall(t, http.MethodPut, "/api/v1/settings/default-pipeline", map[string]string{"name": "simple"}, http.StatusOK)
	if _, def := f.pipelines(t); def != "simple" {
		t.Fatalf("default = %q", def)
	}
}

func TestAgentsAreMadeEditedRenamedAndDeleted(t *testing.T) {
	f := newFactoryFixture(t)
	agent := map[string]any{"name": "reviewer", "harness": "codex", "model": "gpt-5-codex", "prompt": "Review the change."}
	f.mustCall(t, http.MethodPost, "/api/v1/agents", agent, http.StatusCreated)
	f.mustCall(t, http.MethodPost, "/api/v1/agents", map[string]any{"name": "broken", "harness": "nope", "prompt": "x"}, http.StatusBadRequest)

	spec := factory.PipelineSpec{Description: "Review.", Steps: []factory.StepSpec{{Name: "review", Agent: "reviewer"}}}
	f.mustCall(t, http.MethodPost, "/api/v1/pipelines", map[string]any{"name": "review", "spec": spec}, http.StatusCreated)

	agent["harness"], agent["model"], agent["version"] = "claude", "", 1
	f.mustCall(t, http.MethodPut, "/api/v1/agents/reviewer", agent, http.StatusOK)
	if got := f.server.state().factory.Agents["reviewer"]; got.Harness != "claude" || got.Model != "" {
		t.Fatalf("agent after edit = %+v", got)
	}

	// Renaming an agent renames the steps that run it.
	agent["name"], agent["version"] = "critic", 2
	f.mustCall(t, http.MethodPut, "/api/v1/agents/reviewer", agent, http.StatusOK)
	pipelines, _ := f.pipelines(t)
	if step := pipelines["review"].Definition.Spec.Steps[0]; step.Agent != "critic" {
		t.Fatalf("step agent after rename = %q", step.Agent)
	}

	body := f.mustCall(t, http.MethodDelete, "/api/v1/agents/critic", nil, http.StatusConflict)
	if !strings.Contains(string(body), "review → review") {
		t.Fatalf("error = %s", body)
	}
	f.mustCall(t, http.MethodDelete, "/api/v1/pipelines/review", nil, http.StatusNoContent)
	f.mustCall(t, http.MethodDelete, "/api/v1/agents/critic", nil, http.StatusNoContent)
}

func TestScriptsAndPromptsAreMadeEditedAndDeleted(t *testing.T) {
	f := newFactoryFixture(t)
	f.mustCall(t, http.MethodPost, "/api/v1/factory-files", map[string]any{"path": "scripts/lint.sh", "body": "#!/bin/sh\nmake lint\n"}, http.StatusCreated)
	f.mustCall(t, http.MethodPost, "/api/v1/factory-files", map[string]any{"path": "agents/sneaky.md", "body": "x"}, http.StatusBadRequest)
	f.mustCall(t, http.MethodPost, "/api/v1/factory-files", map[string]any{"path": "prompts/../x.md", "body": "x"}, http.StatusBadRequest)

	spec := factory.PipelineSpec{Description: "Lint.", Steps: []factory.StepSpec{{Name: "lint", Run: `sh "$MACHINIST_CONTROL/scripts/lint.sh"`}}}
	f.mustCall(t, http.MethodPost, "/api/v1/pipelines", map[string]any{"name": "lint", "spec": spec}, http.StatusCreated)

	f.mustCall(t, http.MethodPut, "/api/v1/factory-files/scripts/lint.sh", map[string]any{"version": 1, "body": "#!/bin/sh\nmake check\n"}, http.StatusOK)
	if body := f.server.state().factory.Files["scripts/lint.sh"]; body != "#!/bin/sh\nmake check\n" {
		t.Fatalf("script = %q", body)
	}
	var listed struct {
		Files []struct {
			Path    string   `json:"path"`
			Version int64    `json:"version"`
			UsedBy  []string `json:"used_by"`
		} `json:"files"`
	}
	if err := json.Unmarshal(f.mustCall(t, http.MethodGet, "/api/v1/factory-files", nil, http.StatusOK), &listed); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, file := range listed.Files {
		if file.Path == "scripts/lint.sh" {
			found = file.Version == 2 && len(file.UsedBy) == 1 && file.UsedBy[0] == "lint → lint"
		}
	}
	if !found {
		t.Fatalf("files = %+v", listed.Files)
	}
	f.mustCall(t, http.MethodDelete, "/api/v1/factory-files/scripts/lint.sh", nil, http.StatusConflict)
	f.mustCall(t, http.MethodDelete, "/api/v1/pipelines/lint", nil, http.StatusNoContent)
	f.mustCall(t, http.MethodDelete, "/api/v1/factory-files/scripts/lint.sh", nil, http.StatusNoContent)
}

func TestAnMCPServerIsMadeGivenToAnAgentAndKeptWhileInUse(t *testing.T) {
	f := newFactoryFixture(t)
	server := `{"type": "http", "url": "https://mcp.linear.app/mcp", "headers": {"Authorization": "Bearer ${LINEAR_API_KEY}"}}`
	f.mustCall(t, http.MethodPost, "/api/v1/factory-files", map[string]any{"path": "mcp/linear.json", "body": `{"type": "stdio"}`}, http.StatusBadRequest)
	f.mustCall(t, http.MethodPost, "/api/v1/factory-files", map[string]any{"path": "mcp/linear.json", "body": server}, http.StatusCreated)

	// An agent may name only a server that is there, and only on Claude Code.
	agent := map[string]any{"name": "triage", "harness": "claude", "tools": []string{"Read", "Grep"}, "mcp": []string{"sentry"}, "prompt": "Triage."}
	f.mustCall(t, http.MethodPost, "/api/v1/agents", agent, http.StatusBadRequest)
	agent["mcp"], agent["harness"] = []string{"linear"}, "codex"
	f.mustCall(t, http.MethodPost, "/api/v1/agents", agent, http.StatusBadRequest)
	agent["harness"] = "claude"
	f.mustCall(t, http.MethodPost, "/api/v1/agents", agent, http.StatusCreated)
	if got := f.server.state().factory.Agents["triage"]; !slices.Equal(got.Tools, []string{"Read", "Grep"}) || !slices.Equal(got.MCP, []string{"linear"}) {
		t.Fatalf("agent = %+v", got)
	}
	if file := f.server.state().factory.Files["agents/triage.md"]; !strings.Contains(file, "mcp: [linear]") {
		t.Fatalf("agent file = %q", file)
	}

	var listed struct {
		Agents []struct {
			Name  string   `json:"name"`
			Tools []string `json:"tools"`
			MCP   []string `json:"mcp"`
		} `json:"agents"`
	}
	if err := json.Unmarshal(f.mustCall(t, http.MethodGet, "/api/v1/agents", nil, http.StatusOK), &listed); err != nil {
		t.Fatal(err)
	}
	for _, view := range listed.Agents {
		if view.Name == "triage" && (!slices.Equal(view.MCP, []string{"linear"}) || len(view.Tools) != 2) {
			t.Fatalf("agent view = %+v", view)
		}
		if view.Name != "triage" && (view.Tools == nil || view.MCP == nil) {
			t.Fatalf("agent %s lists null tools or mcp", view.Name)
		}
	}

	// While an agent uses the server it is neither deleted nor renamed.
	f.mustCall(t, http.MethodDelete, "/api/v1/factory-files/mcp/linear.json", nil, http.StatusConflict)
	f.mustCall(t, http.MethodPut, "/api/v1/factory-files/mcp/linear.json", map[string]any{"path": "mcp/lin.json", "version": 1, "body": server}, http.StatusConflict)
	f.mustCall(t, http.MethodDelete, "/api/v1/agents/triage", nil, http.StatusNoContent)
	f.mustCall(t, http.MethodDelete, "/api/v1/factory-files/mcp/linear.json", nil, http.StatusNoContent)
}

func TestAScriptIsUsedWhereverItsNameIs(t *testing.T) {
	source := factory.Source{
		Pipelines: map[string]factory.PipelineSpec{"p": {Steps: []factory.StepSpec{
			{Name: "checkout", Run: "checkout.sh"},
			{Name: "other", Run: "checkout.sh.bak && my-checkout.sh"},
		}}},
		Files:  map[string]string{"scripts/publish.sh": "#!/bin/sh\nmerge-gate.sh --x\n"},
		Agents: map[string]factory.AgentSpec{"merge": {Prompt: "Follow prompts/merge-policy.md closely."}},
	}
	if uses := fileUses("scripts/checkout.sh", source); len(uses) != 1 || uses[0] != "p → checkout" {
		t.Fatalf("checkout.sh uses = %v", uses)
	}
	if uses := fileUses("scripts/merge-gate.sh", source); len(uses) != 1 || uses[0] != "scripts/publish.sh" {
		t.Fatalf("merge-gate.sh uses = %v", uses)
	}
	if uses := fileUses("prompts/merge-policy.md", source); len(uses) != 1 || uses[0] != "agent merge" {
		t.Fatalf("merge-policy.md uses = %v", uses)
	}
}

func TestAnIssueTemplatePromptIsUsedByTheInputThatNamesIt(t *testing.T) {
	text := func(value string) *string { return &value }
	source := factory.Source{Pipelines: map[string]factory.PipelineSpec{
		"plan":  {Inputs: map[string]factory.InputSpec{"template": {Default: text("feature")}}},
		"other": {Inputs: map[string]factory.InputSpec{"template": {Default: text("prompts/feature.md")}, "none": {}, "env": {Default: text("featured")}}},
	}}
	if uses := fileUses("prompts/feature.md", source); !slices.Equal(uses, []string{"other → input template", "plan → input template"}) {
		t.Fatalf("feature.md uses = %v", uses)
	}
	rules := []string{"security", "prompts/feature.md"}
	source.Pipelines["strict"] = factory.PipelineSpec{Rules: &rules}
	if uses := fileUses("prompts/feature.md", source); !slices.Equal(uses, []string{"strict → rules", "other → input template", "plan → input template"}) {
		t.Fatalf("feature.md uses = %v", uses)
	}
	// Inputs name prompts, not scripts.
	if uses := fileUses("scripts/feature", source); len(uses) != 0 {
		t.Fatalf("scripts/feature uses = %v", uses)
	}
}

func TestOnlyAdminsChangePipelines(t *testing.T) {
	f := newFactoryFixture(t)
	// A token that may run jobs, but is not an admin.
	operator := f.newScopedToken(t, "ci", tickets.ScopeRun)
	spec := factory.PipelineSpec{Description: "x", Steps: []factory.StepSpec{{Name: "w", Run: "true"}}}
	for _, call := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/pipelines", map[string]any{"name": "x", "spec": spec}},
		{http.MethodPut, "/api/v1/pipelines/default", map[string]any{"spec": spec}},
		{http.MethodDelete, "/api/v1/pipelines/default", nil},
		{http.MethodPut, "/api/v1/settings/default-pipeline", map[string]string{"name": "default"}},
		{http.MethodPost, "/api/v1/agents", map[string]any{"name": "a", "harness": "claude", "prompt": "p"}},
		{http.MethodDelete, "/api/v1/agents/implement", nil},
		{http.MethodPost, "/api/v1/factory-files", map[string]any{"path": "scripts/x", "body": "x"}},
		{http.MethodDelete, "/api/v1/factory-files/scripts/checkout.sh", nil},
	} {
		if response, body := f.call(t, call.method, call.path, operator, call.body); response.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s by a run token = %d %s, want 403", call.method, call.path, response.StatusCode, body)
		}
	}
	if response, _ := f.call(t, http.MethodGet, "/api/v1/pipelines", operator, nil); response.StatusCode != http.StatusOK {
		t.Fatalf("a run token reads pipelines: %d", response.StatusCode)
	}
}

func TestAnotherControlPlanesChangeIsPickedUp(t *testing.T) {
	f := newFactoryFixture(t)
	other, err := New(f.server.state().config, f.store, f.server.state().factory, "v1.2.3", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	spec := factory.PipelineSpec{Description: "New.", Steps: []factory.StepSpec{{Name: "w", Run: "true"}}}
	f.mustCall(t, http.MethodPost, "/api/v1/pipelines", map[string]any{"name": "fresh", "spec": spec}, http.StatusCreated)
	if _, ok := other.state().factory.Preset("fresh"); ok {
		t.Fatal("the other control plane has the pipeline before it looked")
	}
	if err := other.refreshFactory(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := other.state().factory.Preset("fresh"); !ok {
		t.Fatal("the other control plane did not pick up the new pipeline")
	}
}

func ptr[T any](value T) *T { return &value }

// replaceWithSource makes a draft hold exactly what a factory source holds.
func replaceWithSource(draft *factoryDraft, source factory.Source) error {
	for name := range draft.stored.source.Pipelines {
		draft.deletePipeline(name)
	}
	for name := range draft.stored.source.Agents {
		draft.deleteAgent(name)
	}
	for path := range draft.stored.source.Files {
		draft.deleteFile(path)
	}
	for name, spec := range source.Pipelines {
		if err := draft.putPipeline(name, spec); err != nil {
			return err
		}
	}
	for name, spec := range source.Agents {
		if err := draft.putAgent(name, spec); err != nil {
			return err
		}
	}
	for path, body := range source.Files {
		draft.putFile(path, body)
	}
	return nil
}

// saveFolder makes the pipelines, agents, scripts and prompts in the database
// what a factory folder holds, through the change an admin's edit makes.
func saveFolder(t *testing.T, server *Server, directory string) error {
	t.Helper()
	source, err := factory.ReadDir(directory)
	if err != nil {
		return err
	}
	return server.changeFactory(t.Context(), "test", func(draft *factoryDraft, _ config.Config) error {
		return replaceWithSource(draft, source)
	})
}

func TestAPipelinesVersionsCanBeListedAndRead(t *testing.T) {
	f := newFactoryFixture(t)
	spec := factory.PipelineSpec{Description: "First.", Steps: []factory.StepSpec{{Name: "build", Run: "true"}}}
	f.mustCall(t, http.MethodPost, "/api/v1/pipelines", map[string]any{"name": "kept", "spec": spec}, http.StatusCreated)
	spec.Description = "Second."
	f.mustCall(t, http.MethodPut, "/api/v1/pipelines/kept", map[string]any{"spec": spec, "version": 1}, http.StatusOK)

	var listed struct {
		Versions []pipelineVersionView `json:"versions"`
	}
	if err := json.Unmarshal(f.mustCall(t, http.MethodGet, "/api/v1/pipelines/kept/versions", nil, http.StatusOK), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Versions) != 2 || listed.Versions[0].Version != 2 || listed.Versions[0].Spec != nil || listed.Versions[0].UpdatedAt == nil {
		t.Fatalf("versions = %+v", listed.Versions)
	}
	var first pipelineVersionView
	if err := json.Unmarshal(f.mustCall(t, http.MethodGet, "/api/v1/pipelines/kept/versions/1", nil, http.StatusOK), &first); err != nil {
		t.Fatal(err)
	}
	if first.Spec == nil || first.Spec.Description != "First." {
		t.Fatalf("version 1 = %+v", first)
	}
	f.mustCall(t, http.MethodGet, "/api/v1/pipelines/kept/versions/7", nil, http.StatusNotFound)
	f.mustCall(t, http.MethodGet, "/api/v1/pipelines/kept/versions/x", nil, http.StatusBadRequest)
	f.mustCall(t, http.MethodGet, "/api/v1/pipelines/nope/versions", nil, http.StatusNotFound)
}
