package factory

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
)

const imagedPipeline = `description: A .NET backend and a Node front end, tested end to end.
image: registry.example.com/team/node:22
steps:
  - name: backend
    run: dotnet test
    image: registry.example.com/team/dotnet:9
  - name: e2e
    run: npm run e2e
    services:
      - name: db
        image: postgres:17
        env:
          POSTGRES_PASSWORD: test
        port: 5432
        ready_timeout: 1m
      - name: api
        image: registry.example.com/team/dotnet:9
        run: dotnet run --project api
        port: 8080
        workspace: true
  - name: publish
    agent: publish
`

func TestStepsNameTheirImageAndServices(t *testing.T) {
	loaded, err := Load(writeFiles(t, briefedFiles(imagedPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	preset, _ := loaded.Preset("briefed")
	if preset.Image != "registry.example.com/team/node:22" {
		t.Fatalf("Image = %q", preset.Image)
	}
	backend, e2e, publish := preset.Steps[0], preset.Steps[1], preset.Steps[2]
	if backend.Image != "registry.example.com/team/dotnet:9" || e2e.Image != "" || publish.Image != "" || len(publish.Services) != 0 {
		t.Fatalf("steps = %+v", preset.Steps)
	}
	want := []runner.Service{
		{Name: "db", Image: "postgres:17", Env: map[string]string{"POSTGRES_PASSWORD": "test"}, Port: 5432, ReadyTimeoutMillis: time.Minute.Milliseconds()},
		{Name: "api", Image: "registry.example.com/team/dotnet:9", Run: "dotnet run --project api", Port: 8080, Workspace: true},
	}
	if !slices.EqualFunc(e2e.Services, want, func(a, b runner.Service) bool {
		return a.Name == b.Name && a.Image == b.Image && a.Run == b.Run && maps.Equal(a.Env, b.Env) && a.Port == b.Port && a.ReadyTimeoutMillis == b.ReadyTimeoutMillis && a.Workspace == b.Workspace
	}) {
		t.Fatalf("services = %+v", e2e.Services)
	}
	if got := preset.RequiredFeatures(); !slices.Contains(got, protocol.FeatureStepImages) || !slices.Contains(got, protocol.FeatureServices) {
		t.Fatalf("RequiredFeatures() = %v", got)
	}
	if got := preset.Images("registry.example.com/team/rust:1.92"); !slices.Equal(got, []string{"registry.example.com/team/node:22", "registry.example.com/team/dotnet:9", "postgres:17"}) {
		t.Fatalf("Images() = %v", got)
	}
	if got := preset.JobImage("registry.example.com/team/rust:1.92"); got != "registry.example.com/team/node:22" {
		t.Fatalf("JobImage() = %q, want the pipeline's", got)
	}
}

func TestAPipelineWithNoImageRunsInTheProjects(t *testing.T) {
	loaded, err := Load(writeFiles(t, briefedFiles(promptedPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	preset, _ := loaded.Preset("briefed")
	if got := preset.JobImage("registry.example.com/team/rust:1.92"); got != "registry.example.com/team/rust:1.92" {
		t.Fatalf("JobImage() = %q", got)
	}
	if got := preset.Images(""); len(got) != 0 {
		t.Fatalf("Images() = %v", got)
	}
}

func TestImagesAndServicesAreChecked(t *testing.T) {
	cases := []struct {
		name, from, to, want string
	}{
		{"a bad image", "image: registry.example.com/team/dotnet:9\n  - name: e2e", "image: --privileged\n  - name: e2e", "step backend: image"},
		{"an image on a gate", "  - name: publish\n    agent: publish", "  - name: wait\n    gate: Go?\n    image: rust:1\n  - name: publish\n    agent: publish", "step wait: image is only for agent and run steps"},
		{"services on a gate", "  - name: publish\n    agent: publish", "  - name: wait\n    gate: Go?\n    services:\n      - name: db\n        image: postgres:17\n  - name: publish\n    agent: publish", "step wait: services are only for agent and run steps"},
		{"a service name that is no host name", "      - name: db\n", "      - name: DB_1\n", "must be a host name"},
		{"a service listed twice", "      - name: api\n", "      - name: db\n", "services: db is listed twice"},
		{"a service with no image", "        image: postgres:17\n", "", "services: db: image is required"},
		{"a ready timeout with no port", "        port: 5432\n", "", "give it a port"},
		{"a port out of range", "        port: 5432\n", "        port: 70000\n", "port must be 1 to 65535"},
		{"a bad env name", "          POSTGRES_PASSWORD: test", "          1BAD: test", `"1BAD" is not a variable name`},
		{"a bad pipeline image", "image: registry.example.com/team/node:22\n", "image: \"not an image\"\n", "image:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(imagedPipeline, tc.from) {
				t.Fatalf("fixture has no %q", tc.from)
			}
			_, err := Load(writeFiles(t, briefedFiles(strings.Replace(imagedPipeline, tc.from, tc.to, 1))))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestBranchesThatRunAtOnceNeedTheirOwnServiceNames(t *testing.T) {
	pipeline := `description: Two suites at once.
steps:
  - name: suites
    parallel:
      - name: api
        run: make api-test
        services:
          - name: db
            image: postgres:17
      - name: web
        run: make web-test
        services:
          - name: db
            image: postgres:17
`
	_, err := Load(writeFiles(t, briefedFiles(pipeline)))
	if err == nil || !strings.Contains(err.Error(), "branches api and web both have a service db") {
		t.Fatalf("error = %v", err)
	}
	for _, field := range []string{"    image: rust:1\n", "    services: []\n"} {
		grouped := strings.Replace(pipeline, "    parallel:\n", field+"    parallel:\n", 1)
		if _, err := Load(writeFiles(t, briefedFiles(grouped))); err == nil || !strings.Contains(err.Error(), "on the branches, not the group") {
			t.Fatalf("%q on a group: error = %v", field, err)
		}
	}
}

func TestExtendsChangesAndClearsImagesAndServices(t *testing.T) {
	files := briefedFiles(imagedPipeline)
	files["presets/child.yaml"] = `description: Everything in the project's image, no services.
extends: briefed
image: ""
steps:
  - name: backend
    image: ""
  - name: e2e
    services: []
  - name: publish
    image: registry.example.com/team/gh:2
`
	loaded, err := Load(writeFiles(t, files))
	if err != nil {
		t.Fatal(err)
	}
	child, _ := loaded.Preset("child")
	if child.Image != "" || child.Steps[0].Image != "" || len(child.Steps[1].Services) != 0 || child.Steps[2].Image != "registry.example.com/team/gh:2" {
		t.Fatalf("child = %+v", child)
	}
	if base, _ := loaded.Preset("briefed"); base.Image == "" || base.Steps[0].Image == "" || len(base.Steps[1].Services) != 2 {
		t.Fatalf("the base pipeline changed: %+v", base)
	}
}

func TestPipelineSpecRoundTripsImagesAndServices(t *testing.T) {
	spec, err := ParsePipelineSpec("briefed", imagedPipeline)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Image == nil || *spec.Image != "registry.example.com/team/node:22" || spec.Steps[0].Image == nil || spec.Steps[1].Services == nil || len(*spec.Steps[1].Services) != 2 {
		t.Fatalf("spec = %+v", spec)
	}
	body, err := spec.YAML()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(writeFiles(t, briefedFiles(body)))
	if err != nil {
		t.Fatalf("%v\n%s", err, body)
	}
	preset, _ := loaded.Preset("briefed")
	if preset.Image == "" || preset.Steps[1].Services[1].Run != "dotnet run --project api" || !preset.Steps[1].Services[1].Workspace {
		t.Fatalf("preset = %+v", preset)
	}
}
