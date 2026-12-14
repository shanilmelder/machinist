package factory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/owainlewis/machinist/internal/protocol"
)

// parseDirect reads a factory folder's pipelines straight from their YAML, as
// Machinist did before pipelines were stored as specs.
func parseDirect(t *testing.T, directories []string, source Source) map[string]Preset {
	t.Helper()
	loaded, err := Build(Source{Agents: source.Agents, Files: source.Files, Pipelines: map[string]PipelineSpec{"x": {Description: "x", Steps: []StepSpec{{Name: "x", Run: "true"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	raw := map[string]rawPreset{}
	for _, directory := range directories {
		for _, subdir := range []string{"pipelines", "presets", "."} {
			paths, _ := filepath.Glob(filepath.Join(directory, subdir, "*.yaml"))
			for _, path := range paths {
				body, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				name := strings.TrimSuffix(filepath.Base(path), ".yaml")
				preset, err := parsePreset(name, string(body), loaded.Agents)
				if err != nil {
					t.Fatalf("%s: %v", path, err)
				}
				raw[name] = preset
			}
		}
	}
	presets, err := resolvePresets(raw)
	if err != nil {
		t.Fatal(err)
	}
	return presets
}

// Every shipped and example pipeline survives being imported as a spec, and
// stored as JSON, exactly: the import loses nothing.
func TestImportedPipelinesMatchTheirFiles(t *testing.T) {
	for _, directory := range []string{
		filepath.Join("..", "..", "examples", "factory"),
		filepath.Join("..", "..", "examples", "pipelines"),
	} {
		t.Run(filepath.Base(directory), func(t *testing.T) {
			source := exampleSource(t, directory)
			want := parseDirect(t, []string{filepath.Join("..", "..", "examples", "factory"), directory}, source)
			if len(want) == 0 {
				t.Fatalf("%s has no pipelines", directory)
			}
			stored := Source{Agents: source.Agents, Files: source.Files, Pipelines: map[string]PipelineSpec{}}
			for name, spec := range source.Pipelines {
				body, err := json.Marshal(spec)
				if err != nil {
					t.Fatal(err)
				}
				var back PipelineSpec
				if err := json.Unmarshal(body, &back); err != nil {
					t.Fatal(err)
				}
				stored.Pipelines[name] = back
			}
			built, err := Build(stored)
			if err != nil {
				t.Fatal(err)
			}
			for name, preset := range want {
				got, ok := built.Presets[name]
				if !ok {
					t.Fatalf("pipeline %s is missing after import", name)
				}
				if !reflect.DeepEqual(comparable(got), comparable(preset)) {
					t.Fatalf("pipeline %s changed on import:\n got %+v\nwant %+v", name, got, preset)
				}
			}
		})
	}
}

// exampleSource reads a folder of example pipelines. examples/pipelines keeps
// its pipelines beside an agents folder rather than in pipelines/.
func exampleSource(t *testing.T, directory string) Source {
	t.Helper()
	source, err := ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(source.Pipelines) > 0 {
		return source
	}
	shipped, err := ReadFS(Shipped())
	if err != nil {
		t.Fatal(err)
	}
	for name, agent := range source.Agents {
		shipped.Agents[name] = agent
	}
	for path, body := range source.Files {
		if strings.HasPrefix(path, "mcp/") {
			shipped.Files[path] = body
		}
	}
	paths, _ := filepath.Glob(filepath.Join(directory, "*.yaml"))
	for _, path := range paths {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimSuffix(filepath.Base(path), ".yaml")
		spec, err := ParsePipelineSpec(name, string(body))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		shipped.Pipelines[name] = spec
	}
	return shipped
}

// comparable drops the memo Preset fills in lazily.
func comparable(p Preset) Preset {
	p.inheritedNonEmpty = nil
	p.nonEmptyComputed = false
	return p
}

func TestPipelineSpecReadsEveryShorthand(t *testing.T) {
	spec, err := ParsePipelineSpec("x", `description: d
extends: base
runs_on: []
on_merge:
  preset: deploy
  vars: {env: prod}
steps:
  - name: wait
    gate: Ship it?
  - name: next
    trigger: release
  - name: later
    after: wait
    trigger:
      pipeline: docs
      vars: null
  - name: noop
    trigger:
      vars: {}
`)
	if err != nil {
		t.Fatal(err)
	}
	if spec.RunsOn == nil || len(*spec.RunsOn) != 0 {
		t.Fatalf("runs_on: [] must stay set and empty, got %v", spec.RunsOn)
	}
	if spec.OnMerge == nil || len(*spec.OnMerge) != 1 || (*spec.OnMerge)[0].Pipeline != "deploy" || (*(*spec.OnMerge)[0].Vars)["env"] != "prod" {
		t.Fatalf("on_merge = %+v", spec.OnMerge)
	}
	if spec.Steps[0].Gate == nil || *spec.Steps[0].Gate.Message != "Ship it?" || spec.Steps[0].Gate.Timeout != nil {
		t.Fatalf("gate = %+v", spec.Steps[0].Gate)
	}
	if spec.Steps[1].Trigger == nil || spec.Steps[1].Trigger.Pipeline != "release" || spec.Steps[1].Trigger.Vars != nil {
		t.Fatalf("trigger = %+v", spec.Steps[1].Trigger)
	}
	if vars := spec.Steps[2].Trigger.Vars; vars == nil || len(*vars) != 0 {
		t.Fatalf("vars: null must stay set and empty, got %v", vars)
	}
	if vars := spec.Steps[3].Trigger.Vars; vars != nil {
		t.Fatalf("vars: {} changes nothing, so it is not kept, got %v", vars)
	}
	back, err := spec.YAML()
	if err != nil || !strings.Contains(back, "vars: null") {
		t.Fatalf("a cleared vars must be written as vars: null, got %q (%v)", back, err)
	}
	if _, err := ParsePipelineSpec("x", "description: d\nsteps:\n  - name: a\n    run: true\n    colour: red\n"); err == nil || !strings.Contains(err.Error(), "colour") {
		t.Fatalf("an unknown key must be refused, got %v", err)
	}
	if _, err := ParsePipelineSpec("x", "description: d\nsteps:\n  - name: a\n    trigger: {pipeline: a, preset: b}\n"); err == nil {
		t.Fatal("pipeline and preset together must be refused")
	}
}

func TestAgentSpecRoundTrips(t *testing.T) {
	spec := AgentSpec{Harness: "codex", Model: "gpt-5-codex", Command: "/opt/codex", Prompt: "\r\n  Review the change.\r\nThen stop.  \n"}
	body := spec.File()
	source := Source{
		Agents:    map[string]AgentSpec{"review": spec},
		Pipelines: map[string]PipelineSpec{"p": {Description: "d", Steps: []StepSpec{{Name: "review", Agent: "review"}}}},
	}
	built, err := Build(source)
	if err != nil {
		t.Fatal(err)
	}
	agent := built.Agents["review"]
	if agent.Harness != "codex" || agent.Model != "gpt-5-codex" || agent.Program != "/opt/codex" || agent.Prompt != "Review the change.\nThen stop." {
		t.Fatalf("agent = %+v", agent)
	}
	if built.Files["agents/review.md"] != body {
		t.Fatalf("runs carry agents/review.md = %q, want %q", built.Files["agents/review.md"], body)
	}
}

func TestAgentToolsAndMCPServersRoundTrip(t *testing.T) {
	spec := AgentSpec{Harness: "claude", Tools: []string{"Read", "Grep"}, MCP: []string{"linear"}, Prompt: "Triage."}
	body := spec.File()
	if !strings.Contains(body, "tools: [Read, Grep]\n") || !strings.Contains(body, "mcp: [linear]\n") {
		t.Fatalf("file = %q", body)
	}
	read, err := ReadFS(fstest.MapFS{
		"agents/triage.md": {Data: []byte(body)},
		"mcp/linear.json":  {Data: []byte(`{"type": "http", "url": "https://mcp.linear.app/mcp"}`)},
		"pipelines/p.yaml": {Data: []byte("description: d\nsteps:\n  - name: triage\n    agent: triage\n")},
		"mcp/ignored.txt":  {Data: []byte("not a server")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := read.Agents["triage"]; !slices.Equal(got.Tools, spec.Tools) || !slices.Equal(got.MCP, spec.MCP) {
		t.Fatalf("read agent = %+v", got)
	}
	if _, ok := read.Files["mcp/ignored.txt"]; ok || read.Files["mcp/linear.json"] == "" {
		t.Fatalf("files = %v", read.Files)
	}
	built, err := Build(read)
	if err != nil {
		t.Fatal(err)
	}
	if built.Files["agents/triage.md"] != body {
		t.Fatalf("runs carry %q, want %q", built.Files["agents/triage.md"], body)
	}
}

func TestAgentToolLimitsOnAServerRoundTrip(t *testing.T) {
	spec := AgentSpec{Harness: "claude", MCP: []string{"sentry", "linear"}, MCPTools: map[string][]string{"linear": {"get_issue"}}, Prompt: "Triage."}
	body := spec.File()
	if !strings.Contains(body, "mcp:\n    sentry: all\n    linear: [get_issue]\n") {
		t.Fatalf("file = %q", body)
	}
	servers := `{"type": "http", "url": "https://example.com/mcp"}`
	built, err := Build(Source{
		Agents:    map[string]AgentSpec{"triage": spec},
		Files:     map[string]string{"mcp/linear.json": servers, "mcp/sentry.json": servers},
		Pipelines: map[string]PipelineSpec{"p": {Description: "d", Steps: []StepSpec{{Name: "t", Agent: "triage"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	agent := built.Agents["triage"]
	if !slices.Equal(agent.MCP, spec.MCP) || !slices.Equal(agent.MCPTools["linear"], []string{"get_issue"}) {
		t.Fatalf("agent = %+v", agent)
	}
	if got := agentSpecOf(agent); got.File() != body {
		t.Fatalf("read back as %q", got.File())
	}
	spec.MCPTools["github"] = []string{"x"}
	if _, err := Build(Source{Agents: map[string]AgentSpec{"triage": spec}, Files: map[string]string{"mcp/linear.json": servers, "mcp/sentry.json": servers}, Pipelines: map[string]PipelineSpec{"p": {Description: "d", Steps: []StepSpec{{Name: "t", Agent: "triage"}}}}}); err == nil || !strings.Contains(err.Error(), "limits the tools of MCP server github, which it does not use") {
		t.Fatalf("err = %v", err)
	}
}

func TestAPipelineWithALimitedAgentNeedsAgentAccess(t *testing.T) {
	built, err := Build(Source{
		Agents: map[string]AgentSpec{
			"triage": {Harness: "claude", MCP: []string{"linear"}, Prompt: "Triage."},
			"impl":   {Harness: "claude", Prompt: "Do it."},
		},
		Files: map[string]string{"mcp/linear.json": `{"type": "http", "url": "https://mcp.linear.app/mcp"}`, "scripts/triage.sh": "machinist agent triage\n"},
		Pipelines: map[string]PipelineSpec{
			"open":    {Description: "d", Steps: []StepSpec{{Name: "work", Agent: "impl"}}},
			"direct":  {Description: "d", Steps: []StepSpec{{Name: "triage", Agent: "triage"}}},
			"grouped": {Description: "d", Steps: []StepSpec{{Name: "both", Parallel: &[]StepSpec{{Name: "a", Agent: "impl"}, {Name: "b", Run: "triage.sh"}}}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"open": false, "direct": true, "grouped": true} {
		features := built.RequiredFeatures(built.Presets[name])
		if slices.Contains(features, protocol.FeatureAgentAccess) != want {
			t.Errorf("%s: features = %q", name, features)
		}
	}
	if _, ok := built.RunFiles(nil)["mcp/linear.json"]; ok {
		t.Fatal("a runner from before agent access was sent an mcp/ file")
	}
	if _, ok := built.RunFiles(nil)["scripts/triage.sh"]; !ok {
		t.Fatal("RunFiles dropped a script")
	}
	if _, ok := built.RunFiles([]string{protocol.FeatureAgentAccess})["mcp/linear.json"]; !ok {
		t.Fatal("a runner with agent access was not sent the MCP server")
	}
}

func TestBuildRefusesWhatALoadWould(t *testing.T) {
	base := func() Source {
		return Source{
			Agents:    map[string]AgentSpec{"impl": {Harness: "claude", Prompt: "Do it."}},
			Pipelines: map[string]PipelineSpec{"p": {Description: "d", Steps: []StepSpec{{Name: "work", Agent: "impl"}}}},
			Files:     map[string]string{"scripts/go.sh": "#!/bin/sh\n"},
		}
	}
	for _, test := range []struct {
		name   string
		change func(*Source)
		want   string
	}{
		{"unknown agent", func(s *Source) { s.Pipelines["p"].Steps[0].Agent = "nope" }, `agent "nope"`},
		{"unknown harness", func(s *Source) { s.Agents["impl"] = AgentSpec{Harness: "gpt", Prompt: "x"} }, "harness must be one of"},
		{"empty prompt", func(s *Source) { s.Agents["impl"] = AgentSpec{Harness: "claude", Prompt: "  "} }, "prompt"},
		{"no pipelines", func(s *Source) { s.Pipelines = nil }, "no pipelines"},
		{"bad pipeline name", func(s *Source) { s.Pipelines["Bad Name"] = s.Pipelines["p"] }, "invalid name"},
		{"file outside scripts and prompts", func(s *Source) { s.Files["agents/x.md"] = "x" }, "scripts/<name>, prompts/<name>.md or mcp/<name>.json"},
		{"MCP server without .json", func(s *Source) { s.Files["mcp/linear"] = "{}" }, "mcp/<name>.json"},
		{"bad MCP server", func(s *Source) { s.Files["mcp/linear.json"] = `{"type": "stdio"}` }, "mcp/linear.json: a stdio server needs a command"},
		{"agent with a missing MCP server", func(s *Source) { s.Agents["impl"] = AgentSpec{Harness: "claude", MCP: []string{"linear"}, Prompt: "x"} }, "there is no MCP server linear; add mcp/linear.json"},
		{"limited agent switched to codex", func(s *Source) {
			s.Agents["impl"] = AgentSpec{Harness: "claude", Tools: []string{"Read"}, Prompt: "x"}
			s.Pipelines["p"].Steps[0].Harness = "codex"
		}, "pipeline: p: step work: agent impl sets tools or mcp"},
		{"prompt without .md", func(s *Source) { s.Files["prompts/rules"] = "x" }, "ends in .md"},
		{"gate and run", func(s *Source) {
			message := "ok?"
			s.Pipelines["p"] = PipelineSpec{Description: "d", Steps: []StepSpec{{Name: "w", Run: "true", Gate: &GateSpec{Message: &message}}}}
		}, "gate cannot be combined"},
		{"unknown trigger target", func(s *Source) {
			s.Pipelines["p"] = PipelineSpec{Description: "d", Steps: []StepSpec{{Name: "w", Trigger: &TargetSpec{Pipeline: "ghost"}}}}
		}, "ghost"},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := base()
			test.change(&source)
			if _, err := Build(source); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Build() err = %v, want %q", err, test.want)
			}
		})
	}
}

func TestAPipelineWhoseAgentsSignInWithOAuthNeedsARunnerThatTakesTokens(t *testing.T) {
	built, err := Build(Source{
		Agents: map[string]AgentSpec{
			"design": {Harness: "claude", MCP: []string{"figma", "linear"}, Prompt: "Build it."},
			"plain":  {Harness: "claude", Prompt: "Plan it."},
		},
		Files: map[string]string{
			"mcp/figma.json":  `{"type": "http", "url": "https://mcp.figma.com/mcp", "oauth": {}}`,
			"mcp/linear.json": `{"type": "http", "url": "https://mcp.linear.app/mcp", "headers": {"Authorization": "Bearer ${LINEAR_API_KEY}"}}`,
		},
		Pipelines: map[string]PipelineSpec{
			"design": {Description: "d", Steps: []StepSpec{{Name: "plan", Agent: "plain"}, {Name: "build", Agent: "design"}}},
			"plan":   {Description: "d", Steps: []StepSpec{{Name: "plan", Agent: "plain"}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	design, _ := built.Preset("design")
	if got := built.OAuthServers(design); !slices.Equal(got, []string{"figma"}) {
		t.Fatalf("OAuthServers = %v", got)
	}
	if got := built.RequiredFeatures(design); !slices.Contains(got, protocol.FeatureMCPOAuth) || !slices.Contains(got, protocol.FeatureAgentAccess) {
		t.Fatalf("RequiredFeatures = %v", got)
	}
	plan, _ := built.Preset("plan")
	if got := built.RequiredFeatures(plan); slices.Contains(got, protocol.FeatureMCPOAuth) || len(built.OAuthServers(plan)) != 0 {
		t.Fatalf("a pipeline without OAuth servers needs %v", got)
	}
}
