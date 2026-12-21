package dockerrunner

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/runner"
)

// exchangeOf finds the exchange directory a docker run mounts.
func exchangeOf(args []string) string {
	for index := 0; index < len(args)-1; index++ {
		if args[index] == "-v" && strings.HasSuffix(args[index+1], ":/exchange:rw") {
			return strings.TrimSuffix(args[index+1], ":/exchange:rw")
		}
	}
	return ""
}

// imageOf is the image a docker run starts: the argument before machinist's
// sandbox command.
func imageOf(args []string) string {
	at := slices.Index(args, "sandbox")
	if at < 2 {
		return ""
	}
	return args[at-1]
}

func TestARunInAProjectsImageUsesItWhenTheRunnerAllowsIt(t *testing.T) {
	config := fixtureConfig()
	config.AllowedImages = []string{"registry.example.com/team/*"}
	var started []string
	c := Connector{
		Config: config,
		getenv: func(name string) string { return map[string]string{"GH_TOKEN": "token"}[name] },
		startContainer: func(_ []string, args ...string) (containerProcess, error) {
			started = slices.Clone(args)
			exchange := exchangeOf(args)
			return &fakeProc{waitFn: func() error {
				body, _ := json.Marshal(runner.RunResult{State: runner.StateSucceeded})
				return os.WriteFile(filepath.Join(exchange, "result.json"), body, 0o600)
			}}, nil
		},
	}

	plain := c.Execute(t.Context(), fixtureRequest(), t.TempDir())
	if plain.State != runner.StateSucceeded || imageOf(started) != config.Image {
		t.Fatalf("a run with no image: result %+v, image %q", plain, imageOf(started))
	}

	request := fixtureRequest()
	request.Image = "registry.example.com/team/rust:1.92"
	result := c.Execute(t.Context(), request, t.TempDir())
	if result.State != runner.StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
	if got := imageOf(started); got != request.Image {
		t.Fatalf("docker run started %q, want the project's image; args %v", got, started)
	}
}

func TestARunInAnImageTheRunnerDoesNotAllowNeverStarts(t *testing.T) {
	config := fixtureConfig()
	config.AllowedImages = []string{"registry.example.com/team/*"}
	c := Connector{
		Config: config,
		getenv: func(name string) string { return map[string]string{"GH_TOKEN": "token"}[name] },
		startContainer: func([]string, ...string) (containerProcess, error) {
			t.Fatal("docker run started")
			return nil, errors.New("unreachable")
		},
	}
	for _, image := range []string{"registry.example.com/other/rust:1.92", "--privileged"} {
		request := fixtureRequest()
		request.Image = image
		result := c.Execute(t.Context(), request, t.TempDir())
		if result.State != runner.StateFailed || !strings.Contains(result.Error, "image") {
			t.Fatalf("image %q: result = %+v", image, result)
		}
	}
}

func TestAnImageWithoutMachinistSaysToBuildOnTheRunnerImage(t *testing.T) {
	config := fixtureConfig()
	config.AllowedImages = []string{"rust:*"}
	c := Connector{
		Config: config,
		getenv: func(name string) string { return map[string]string{"GH_TOKEN": "token"}[name] },
		startContainer: func([]string, ...string) (containerProcess, error) {
			return &fakeProc{
				waitFn: func() error { return errors.New("exit status 127") },
				stderr: `docker: Error response from daemon: failed to create task for container: exec: "machinist": executable file not found in $PATH`,
			}, nil
		},
	}
	request := fixtureRequest()
	request.Image = "rust:1.92"
	result := c.Execute(t.Context(), request, t.TempDir())
	if result.State != runner.StateFailed || !strings.Contains(result.Error, "build the image FROM the Machinist runner image") {
		t.Fatalf("result = %+v", result)
	}
}
