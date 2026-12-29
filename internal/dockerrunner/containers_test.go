package dockerrunner

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/runner"
)

const rustImage = "registry.example.com/team/rust:1.92"

// hostFixture is a container host serving a run's asks, with docker faked.
type hostFixture struct {
	exchange string
	host     *containerHost
	mu       sync.Mutex
	commands [][]string
	env      [][]string
}

func newHostFixture(t *testing.T, steps []runner.Step, start func(stdin io.Reader, stdout, stderr io.Writer) error) *hostFixture {
	t.Helper()
	cfg := fixtureConfig()
	cfg.AllowedImages = []string{"registry.example.com/team/*", "postgres:*"}
	f := &hostFixture{exchange: t.TempDir()}
	c := Connector{
		Config:  cfg,
		hostEnv: func() []string { return []string{"PATH=/usr/bin"} },
		runCmd: func(_ context.Context, env []string, _ int, args ...string) ([]byte, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.commands = append(f.commands, slices.Clone(args))
			f.env = append(f.env, slices.Clone(env))
			return nil, nil
		},
		startStepContainer: func(_ context.Context, env []string, stdin io.Reader, stdout, stderr io.Writer, args ...string) (containerProcess, error) {
			f.mu.Lock()
			f.commands = append(f.commands, slices.Clone(args))
			f.env = append(f.env, slices.Clone(env))
			f.mu.Unlock()
			return &fakeProc{waitFn: func() error { return start(stdin, stdout, stderr) }}, nil
		},
	}
	request := fixtureRequest()
	request.Steps = steps
	root, err := os.OpenRoot(f.exchange)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	dirs := RunDirs{Workspace: "/host/workspace", Control: "/host/control", Home: "/host/home", Tmp: "/host/tmp", Exchange: f.exchange}
	f.host, err = c.newContainerHost(request, dirs, "1000:1000", ContainerName(fixtureRun), "github-token", `{"figma":"figma-secret"}`, root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan struct{})
	go func() {
		defer close(served)
		f.host.serve(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-served
	})
	return f
}

// command is the first docker command that starts with prefix.
func (f *hostFixture) command(prefix ...string) ([]string, []string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for index, args := range f.commands {
		if len(args) >= len(prefix) && slices.Equal(args[:len(prefix)], prefix) {
			return args, f.env[index], true
		}
	}
	return nil, nil, false
}

func TestAStepInItsOwnImageRunsInAContainerOfItsOwn(t *testing.T) {
	step := runner.Step{Name: "build", Run: "cargo build", Image: rustImage}
	var input string
	f := newHostFixture(t, []runner.Step{step}, func(stdin io.Reader, stdout, stderr io.Writer) error {
		body, _ := io.ReadAll(stdin)
		input = string(body)
		fmt.Fprint(stdout, "Compiling machinist\n")
		fmt.Fprint(stderr, "warning: unused\n")
		return nil
	})
	t.Setenv("MACHINIST_REPO", "owner/repo")
	t.Setenv("GH_TOKEN", "github-token")
	t.Setenv("MACHINIST_DIR", "/work/control")
	t.Setenv(HostEnvVariable, "ANTHROPIC_API_KEY")
	t.Setenv("ANTHROPIC_API_KEY", "anthropic-secret")

	var stdout, stderr bytes.Buffer
	code := RunStep(t.Context(), f.exchange, "build", strings.NewReader("Do the work"), &stdout, &stderr)
	if code != 0 || stdout.String() != "Compiling machinist\n" || stderr.String() != "warning: unused\n" || input != "Do the work" {
		t.Fatalf("code %d, stdout %q, stderr %q, input %q", code, stdout.String(), stderr.String(), input)
	}
	args, env, ok := f.command("run", "--rm", "-i")
	if !ok {
		t.Fatalf("no step container started: %v", f.commands)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--read-only", "--cap-drop=ALL", "--user 1000:1000", "-v /host/workspace:/work/workspace:rw",
		"-e MACHINIST_DIR", "-e GH_TOKEN", "-e MACHINIST_STEP_RUN", "--entrypoint sh " + rustImage + " -c",
		"--label machinist.role=step",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("args lack %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "/exchange") {
		t.Errorf("a step's container sees the exchange: %s", joined)
	}
	for _, secret := range []string{"github-token", "figma-secret", "anthropic-secret"} {
		if strings.Contains(joined, secret) {
			t.Errorf("args hold the secret %q: %s", secret, joined)
		}
	}
	for _, want := range []string{"GH_TOKEN=github-token", "MACHINIST_STEP_RUN=cargo build", "MACHINIST_DIR=/work/control", "MCP_TOKENS"} {
		if !slices.ContainsFunc(env, func(entry string) bool { return strings.HasPrefix(entry, want) || strings.Contains(entry, want) }) {
			t.Errorf("env lacks %q", want)
		}
	}
	// The request the sandbox left in the exchange holds no secrets.
	matches, _ := filepath.Glob(filepath.Join(f.exchange, containersDirectory, "*", requestFile))
	if len(matches) != 1 {
		t.Fatalf("requests = %v", matches)
	}
	body, _ := os.ReadFile(matches[0])
	for _, secret := range []string{"github-token", "anthropic-secret", "figma-secret"} {
		if strings.Contains(string(body), secret) {
			t.Errorf("request.json holds %q: %s", secret, body)
		}
	}
}

func TestAStepsContainerFailingFailsTheStep(t *testing.T) {
	step := runner.Step{Name: "build", Run: "cargo build", Image: rustImage}
	f := newHostFixture(t, []runner.Step{step}, func(io.Reader, io.Writer, io.Writer) error {
		return exec.Command("sh", "-c", "exit 3").Run()
	})
	var stdout, stderr bytes.Buffer
	if code := RunStep(t.Context(), f.exchange, "build", strings.NewReader(""), &stdout, &stderr); code != 3 {
		t.Fatalf("code = %d, stderr %q", code, stderr.String())
	}
}

func TestTheRunnerRunsOnlyWhatTheRunSays(t *testing.T) {
	cases := []struct {
		name, step, want string
		steps            []runner.Step
	}{
		{"a step not in the run", "elsewhere", `the run has no step "elsewhere"`, []runner.Step{{Name: "build", Run: "true", Image: rustImage}}},
		{"a step in the job's image", "build", "has no image of its own", []runner.Step{{Name: "build", Run: "true"}}},
		{"an image the runner does not allow", "build", "not in this runner's docker.allowed_images", []runner.Step{{Name: "build", Run: "true", Image: "docker.io/library/rust:1.92"}}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			f := newHostFixture(t, test.steps, func(io.Reader, io.Writer, io.Writer) error {
				t.Error("a container started")
				return nil
			})
			var stdout, stderr bytes.Buffer
			code := RunStep(t.Context(), f.exchange, test.step, strings.NewReader(""), &stdout, &stderr)
			if code != 1 || !strings.Contains(stderr.String(), test.want) {
				t.Fatalf("code %d, stderr %q, want %q", code, stderr.String(), test.want)
			}
		})
	}
}

func TestACancelledStepRemovesItsContainer(t *testing.T) {
	step := runner.Step{Name: "build", Run: "sleep 60", Image: rustImage}
	release := make(chan struct{})
	f := newHostFixture(t, []runner.Step{step}, func(io.Reader, io.Writer, io.Writer) error {
		<-release
		return fmt.Errorf("killed")
	})
	go func() {
		// The fake container ends once docker rm has been asked for.
		for {
			if _, _, ok := f.command("rm", "-f"); ok {
				close(release)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(300*time.Millisecond, cancel)
	var stdout, stderr bytes.Buffer
	if code := RunStep(ctx, f.exchange, "build", strings.NewReader(""), &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "stopped") {
		t.Fatalf("code %d, stderr %q", code, stderr.String())
	}
}

func TestAStepsServicesStartOnTheJobsNetworkAndStopAfter(t *testing.T) {
	step := runner.Step{Name: "e2e", Run: "npm run e2e", Services: []runner.Service{
		{Name: "db", Image: "postgres:17", Env: map[string]string{"POSTGRES_PASSWORD": "test"}},
		{Name: "api", Image: "registry.example.com/team/dotnet:9", Run: "dotnet run --project api", Workspace: true},
	}}
	f := newHostFixture(t, []runner.Step{step}, nil)
	containers := sandboxContainers{exchange: f.exchange}
	stop, err := containers.StartServices(t.Context(), step)
	if err != nil {
		t.Fatal(err)
	}
	network := containerNamePrefix + fixtureRun
	if args, _, ok := f.command("network", "create", "--internal"); !ok || args[len(args)-1] != network {
		t.Fatalf("network create = %v", args)
	}
	if _, _, ok := f.command("network", "connect", network, ContainerName(fixtureRun)); !ok {
		t.Fatalf("the job's container did not join its network: %v", f.commands)
	}
	db, dbEnv, ok := f.command("run", "-d", "--name", f.host.containerName(askOf(t, f.exchange), roleService, "db"))
	if !ok {
		t.Fatalf("db did not start: %v", f.commands)
	}
	joined := strings.Join(db, " ")
	for _, want := range []string{"--network=" + network, "--network-alias db", "-e POSTGRES_PASSWORD", "postgres:17", "--label machinist.role=service"} {
		if !strings.Contains(joined, want) {
			t.Errorf("db args lack %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "github-token") || slices.Contains(dbEnv, "GH_TOKEN=github-token") || !slices.Contains(dbEnv, "POSTGRES_PASSWORD=test") {
		t.Errorf("db: args %s, env %v", joined, dbEnv)
	}
	api, _, _ := f.command("run", "-d", "--name", f.host.containerName(askOf(t, f.exchange), roleService, "api"))
	if joined := strings.Join(api, " "); !strings.Contains(joined, "/host/workspace:/work/workspace:ro") || !strings.HasSuffix(joined, "--entrypoint sh registry.example.com/team/dotnet:9 -c dotnet run --project api") {
		t.Errorf("api args: %s", joined)
	}

	// A step in its own image joins the job's network too.
	if networks := f.host.networks(); !slices.Equal(networks, []string{"--network=bridge", "--network=" + network}) {
		t.Errorf("networks = %v", networks)
	}

	stop()
	for _, service := range []string{"db", "api"} {
		if _, _, ok := f.command("rm", "-f", "-v", f.host.containerName(askOf(t, f.exchange), roleService, service)); !ok {
			t.Errorf("%s was not removed: %v", service, f.commands)
		}
	}
}

func TestAServiceInAnImageTheRunnerDoesNotAllowNeverStarts(t *testing.T) {
	step := runner.Step{Name: "e2e", Run: "true", Services: []runner.Service{{Name: "db", Image: "mysql:9"}}}
	f := newHostFixture(t, []runner.Step{step}, nil)
	_, err := (sandboxContainers{exchange: f.exchange}).StartServices(t.Context(), step)
	if err == nil || !strings.Contains(err.Error(), "service db: the image mysql:9 is not in this runner's docker.allowed_images") {
		t.Fatalf("err = %v", err)
	}
	if _, _, ok := f.command("run"); ok {
		t.Fatalf("a container started: %v", f.commands)
	}
}

// askOf is the one ask a test made.
func askOf(t *testing.T, exchange string) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(exchange, containersDirectory))
	if err != nil || len(entries) != 1 {
		t.Fatalf("asks = %v, %v", entries, err)
	}
	return entries[0].Name()
}

func TestAStepsEnvironmentIsSentWithoutTheRunnersSecrets(t *testing.T) {
	environ := []string{
		"PATH=/usr/bin", "GH_TOKEN=a", "GITHUB_TOKEN=a", "MACHINIST_REPO=owner/repo", "GIT_CONFIG_COUNT=9",
		HostEnvVariable + "=ANTHROPIC_API_KEY,HTTPS_PROXY", "ANTHROPIC_API_KEY=b", "HTTPS_PROXY=http://user:pass@proxy",
		"MACHINIST_DIR=/work/control", "MACHINIST_OUTPUT=/work/control/steps/build/output",
	}
	got := stepEnvironmentToSend(environ)
	want := []string{"MACHINIST_REPO=owner/repo", "MACHINIST_DIR=/work/control", "MACHINIST_OUTPUT=/work/control/steps/build/output"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestARunWithStepImagesServesItsAsksAndCleansUp(t *testing.T) {
	cfg := fixtureConfig()
	cfg.AllowedImages = []string{"registry.example.com/team/*"}
	var mu sync.Mutex
	var commands [][]string
	var jobArgs []string
	c := Connector{
		Config: cfg,
		getenv: func(name string) string { return map[string]string{"GH_TOKEN": "token"}[name] },
		runCmd: func(_ context.Context, _ []string, _ int, args ...string) ([]byte, error) {
			mu.Lock()
			defer mu.Unlock()
			commands = append(commands, slices.Clone(args))
			if args[0] == "ps" {
				return []byte("leftover\n"), nil
			}
			return nil, nil
		},
		startContainer: func(_ []string, args ...string) (containerProcess, error) {
			jobArgs = slices.Clone(args)
			exchange := exchangeOf(args)
			return &fakeProc{waitFn: func() error {
				return os.WriteFile(filepath.Join(exchange, "result.json"), []byte(`{"state":"succeeded"}`), 0o600)
			}}, nil
		},
	}
	request := fixtureRequest()
	request.Steps = []runner.Step{{Name: "build", Run: "cargo build", Image: rustImage}}
	if result := c.Execute(t.Context(), request, t.TempDir()); result.State != runner.StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
	if joined := strings.Join(jobArgs, " "); !strings.Contains(joined, "-e "+JobImageVariable+"="+cfg.Image) || !strings.Contains(joined, "-e "+HostEnvVariable+"=") {
		t.Fatalf("job args: %s", joined)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.ContainsFunc(commands, func(args []string) bool {
		return slices.Equal(args, []string{"network", "rm", containerNamePrefix + fixtureRun})
	}) {
		t.Fatalf("the run's network was not removed: %v", commands)
	}
	if !slices.ContainsFunc(commands, func(args []string) bool {
		return slices.Equal(args, []string{"rm", "-f", "-v", "leftover"})
	}) {
		t.Fatalf("a leftover container was not removed with its volumes: %v", commands)
	}
}
