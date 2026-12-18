package controlplane

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/tickets"
)

func TestRunnerImageMatchesTheControlPlanesVersion(t *testing.T) {
	for _, test := range []struct{ image, version, want string }{
		{"", "0.1.18", ""},
		{"registry.example/machinist/runner", "0.1.18", "registry.example/machinist/runner:0.1.18"},
		{"registry.example/machinist/runner", "v1.2.3", "registry.example/machinist/runner:v1.2.3"},
		{"registry.example/machinist/runner", "dev", "registry.example/machinist/runner"},
		{"registry.example:5000/machinist/runner", "0.1.18", "registry.example:5000/machinist/runner:0.1.18"},
		{"registry.example/machinist/runner:edge", "0.1.18", "registry.example/machinist/runner:edge"},
		{"registry.example/machinist/runner@sha256:abc", "0.1.18", "registry.example/machinist/runner@sha256:abc"},
	} {
		if got := runnerImage(test.image, test.version); got != test.want {
			t.Fatalf("runnerImage(%q, %q) = %q, want %q", test.image, test.version, got, test.want)
		}
	}
}

func TestDockerRunnerImagesSitSideBySide(t *testing.T) {
	for _, test := range []struct{ image, version, runner, job string }{
		{"", "0.1.43", "nexus.shanilmelder.com/machinist/runner-docker:0.1.43", "nexus.shanilmelder.com/machinist/runner:0.1.43"},
		{"", "dev", "nexus.shanilmelder.com/machinist/runner-docker:latest", "nexus.shanilmelder.com/machinist/runner:latest"},
		{"", "v0.5.0", "nexus.shanilmelder.com/machinist/runner-docker:latest", "nexus.shanilmelder.com/machinist/runner:latest"},
		{"registry.example/machinist/runner", "0.1.43", "registry.example/machinist/runner-docker:0.1.43", "registry.example/machinist/runner:0.1.43"},
		{"registry.example/machinist/runner:1.2.3", "0.1.43", "registry.example/machinist/runner-docker:1.2.3", "registry.example/machinist/runner:1.2.3"},
		{"registry.example:5000/machinist/runner", "dev", "registry.example:5000/machinist/runner-docker", "registry.example:5000/machinist/runner"},
		{"registry.example/machinist/runner-node:1.2.3", "0.1.43", "registry.example/machinist/runner-docker:1.2.3", "registry.example/machinist/runner-node:1.2.3"},
		{"registry.example/machinist/runner-docker:1.2.3", "0.1.43", "registry.example/machinist/runner-docker:1.2.3", "registry.example/machinist/runner:1.2.3"},
		{"ghcr.io/owner/machinist-runner:1.2.3", "0.1.43", "ghcr.io/owner/machinist-runner-docker:1.2.3", "ghcr.io/owner/machinist-runner:1.2.3"},
		{"registry.example/machinist/runner@sha256:abc", "0.1.43", "nexus.shanilmelder.com/machinist/runner-docker:0.1.43", "registry.example/machinist/runner@sha256:abc"},
		{"registry.example/team/custom:1", "0.1.43", "nexus.shanilmelder.com/machinist/runner-docker:0.1.43", "registry.example/team/custom:1"},
	} {
		if runner, job := dockerRunnerImages(test.image, test.version); runner != test.runner || job != test.job {
			t.Errorf("dockerRunnerImages(%q, %q) = %q, %q, want %q, %q", test.image, test.version, runner, job, test.runner, test.job)
		}
	}
}

func TestImageRegistryIsTheHostAnImageNames(t *testing.T) {
	for image, want := range map[string]string{
		publishedRunnerImage + ":0.1.43": "nexus.shanilmelder.com",
		"registry:5000/machinist/runner": "registry:5000",
		"localhost/runner":               "localhost",
		"owner/runner:1":                 "",
		"machinist-runner:local":         "",
	} {
		if got := imageRegistry(image); got != want {
			t.Errorf("imageRegistry(%q) = %q, want %q", image, got, want)
		}
	}
}

// The sample must start a runner as it is, so it is read with the runner's own
// configuration loader: a setting that is renamed or refused fails here.
func TestTheRunnerSampleIsAWorkingConfiguration(t *testing.T) {
	for _, image := range []string{"", "registry.example/machinist/runner:1.2.3", "machinist-runner:local", "registry.example/team/custom@sha256:" + strings.Repeat("a", 64)} {
		for name, agent := range runnerSampleAgents {
			sample, err := newRunnerSample("https://machinist.example", image, "0.1.43", "Dev.PC", agent)
			if err != nil {
				t.Fatal(err)
			}
			files := map[string]string{}
			for _, file := range sample.Files {
				files[file.Name] = file.Content
			}
			path := filepath.Join(t.TempDir(), "runner.yaml")
			if err := os.WriteFile(path, []byte(files["runner.yaml"]), 0o600); err != nil {
				t.Fatal(err)
			}
			loaded, err := config.LoadRunner(path)
			if err != nil {
				t.Fatalf("%s, %q: runner.yaml does not load: %v\n%s", name, image, err, files["runner.yaml"])
			}
			// A name without a registry is an image only this machine has.
			if strings.Contains(sample.JobImage, "/") && !config.ImageAllowed(loaded.AllowedImages(), sample.JobImage) {
				t.Errorf("%s, %q: jobs may not use the default image %s", name, image, sample.JobImage)
			}
			if loaded.ControlPlane != "https://machinist.example" || loaded.Kind() != "docker" || loaded.Docker.Image != sample.JobImage {
				t.Fatalf("%s, %q: runner = %+v", name, image, loaded)
			}

			var compose struct {
				Name     string
				Services map[string]struct {
					Image       string
					Environment map[string]string
					Volumes     []string
				}
			}
			if err := yaml.Unmarshal([]byte(files["compose.yaml"]), &compose); err != nil {
				t.Fatalf("%s, %q: compose.yaml: %v\n%s", name, image, err, files["compose.yaml"])
			}
			if compose.Name != "machinist-runner-dev-pc" {
				t.Fatalf("%s, %q: project = %q", name, image, compose.Name)
			}
			service := compose.Services["runner"]
			if service.Image == "" || service.Image == sample.JobImage {
				t.Fatalf("%s, %q: runner image = %q", name, image, service.Image)
			}
			// Every variable jobs get reaches the runner, and .env.example asks for it.
			for _, variable := range append(loaded.EffectiveEnv(), config.RunnerTokenEnv) {
				if !strings.HasPrefix(service.Environment[variable], "${"+variable) {
					t.Errorf("%s: compose.yaml passes %s as %q", name, variable, service.Environment[variable])
				}
				if !strings.Contains(files[".env.example"], "\n"+variable+"=\n") {
					t.Errorf("%s: .env.example has no empty %s", name, variable)
				}
			}
			data := "/var/lib/machinist-runner-dev-pc"
			if !strings.Contains(files["runner.yaml"], "\ndata_directory: "+data+"\n") || !strings.Contains(strings.Join(service.Volumes, "\n"), data+":"+data) {
				t.Errorf("%s: the data directory differs between runner.yaml and compose.yaml", name)
			}
		}
	}
}

func TestTheRunnerSampleDownloads(t *testing.T) {
	of := newOAuthFixture(t, "github:boss")
	_, cookie := of.createUserWithSession(t, 2, "dev", "dev@team.example", tickets.UserRoleMember)

	get := func(path string, cookie *http.Cookie) (int, http.Header, []byte) {
		t.Helper()
		rec := of.doReq(http.MethodGet, path, cookie, "", nil)
		return rec.Code, rec.Header(), rec.Body.Bytes()
	}
	if code, _, _ := get("/api/v1/runners/sample.zip", nil); code != http.StatusUnauthorized {
		t.Fatalf("signed out: status %d", code)
	}
	if code, _, _ := get("/api/v1/runners/sample?agent=nope", cookie); code != http.StatusBadRequest {
		t.Fatalf("unknown agent: status %d", code)
	}

	if code, _, _ := get("/api/v1/runners/sample?name=../etc", cookie); code != http.StatusBadRequest {
		t.Fatalf("bad name: status %d", code)
	}

	code, _, body := get("/api/v1/runners/sample?agent=openai", cookie)
	var sample RunnerSample
	if err := json.Unmarshal(body, &sample); err != nil || code != http.StatusOK {
		t.Fatalf("sample: status %d, %v", code, err)
	}
	if sample.Variable != "OPENAI_API_KEY" || !strings.HasPrefix(sample.JobImage, publishedRunnerImage+":") {
		t.Fatalf("sample = %+v", sample)
	}

	code, header, body := get("/api/v1/runners/sample.zip?agent=openai", cookie)
	if code != http.StatusOK || header.Get("Content-Type") != "application/zip" || !strings.Contains(header.Get("Content-Disposition"), "machinist-runner.zip") {
		t.Fatalf("zip: status %d, headers %v", code, header)
	}
	archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.File) != len(sample.Files) {
		t.Fatalf("the ZIP has %d files, want %d", len(archive.File), len(sample.Files))
	}
	// The ZIP holds just what the page shows.
	for index, file := range archive.File {
		entry, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(entry)
		if err != nil {
			t.Fatal(err)
		}
		if want := sample.Files[index]; file.Name != want.Name || string(content) != want.Content {
			t.Errorf("%s differs from the page's %s", file.Name, want.Name)
		}
	}
}
