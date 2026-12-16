package dockerrunner

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
)

// tokenFixture is a container host whose docker exec hands fresh tokens to a
// directory standing in for the job's TokenDirectory.
type tokenFixture struct {
	sandbox  sandboxContainers
	host     *containerHost
	mu       sync.Mutex
	commands [][]string
	refills  int
}

func newTokenFixture(t *testing.T, request runner.RunRequest) *tokenFixture {
	t.Helper()
	exchange, tokens := t.TempDir(), t.TempDir()
	f := &tokenFixture{sandbox: sandboxContainers{exchange: exchange, tokens: tokens}}
	c := Connector{
		Config:  fixtureConfig(),
		hostEnv: func() []string { return []string{"PATH=/usr/bin"} },
		runCmd: func(_ context.Context, env []string, _ int, args ...string) ([]byte, error) {
			f.mu.Lock()
			f.commands = append(f.commands, slices.Clone(args))
			f.mu.Unlock()
			if args[0] != "exec" {
				return nil, nil
			}
			values := map[string]string{}
			for _, entry := range env {
				name, value, _ := strings.Cut(entry, "=")
				values[name] = value
			}
			return nil, ReceiveTokens(tokens, func(name string) string { return values[name] })
		},
	}
	root, err := os.OpenRoot(exchange)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	dirs := RunDirs{Workspace: "/host/workspace", Control: "/host/control", Home: "/host/home", Tmp: "/host/tmp", Exchange: exchange}
	mcp := ""
	if len(request.MCPTokens) > 0 {
		mcp = `{"figma":"figma-old"}`
	}
	f.host, err = c.newContainerHost(request, dirs, "1000:1000", ContainerName(fixtureRun), request.GitHubToken, mcp, root)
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

func refreshingRequest(f **tokenFixture) runner.RunRequest {
	request := fixtureRequest()
	request.GitHubToken = "ghs_first"
	request.RefreshToken = func(context.Context) (string, error) {
		(*f).mu.Lock()
		defer (*f).mu.Unlock()
		(*f).refills++
		return "ghs_fresh_" + string(rune('0'+(*f).refills)), nil
	}
	return request
}

// A step in the job's container asks the runner for a fresh token, which the
// runner gets from the control plane and hands over with docker exec, never
// in its arguments.
func TestTheJobGetsAFreshGitHubTokenFromTheRunner(t *testing.T) {
	var f *tokenFixture
	f = newTokenFixture(t, refreshingRequest(&f))

	token, err := f.sandbox.GitHubToken(t.Context())
	if err != nil || token != "ghs_fresh_1" {
		t.Fatalf("token = %q, %v", token, err)
	}
	if _, err := os.Stat(filepath.Join(f.sandbox.tokens, githubTokenFile)); !os.IsNotExist(err) {
		t.Fatalf("the token was left in the token directory: %v", err)
	}
	if token, err := f.sandbox.GitHubToken(t.Context()); err != nil || token != "ghs_fresh_2" {
		t.Fatalf("second token = %q, %v", token, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	exec := f.commands[0]
	want := []string{"exec", "--user", "1000:1000", "-e", "GH_TOKEN", ContainerName(fixtureRun), "machinist", "sandbox", "tokens"}
	if !slices.Equal(exec, want) {
		t.Fatalf("exec = %v, want %v", exec, want)
	}
}

// A step in its own image that starts after a refresh gets the fresh token.
func TestAStepsContainerGetsTheFreshToken(t *testing.T) {
	var f *tokenFixture
	request := refreshingRequest(&f)
	request.Steps = []runner.Step{{Name: "build", Run: "cargo build", Image: rustImage}}
	f = newTokenFixture(t, request)
	if _, err := f.sandbox.GitHubToken(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	if f.host.secrets["GH_TOKEN"] != "ghs_fresh_1" || f.host.secrets["GITHUB_TOKEN"] != "ghs_fresh_1" {
		t.Fatalf("secrets = %v", f.host.secrets)
	}
}

func TestTheJobGetsFreshMCPTokensFromTheRunner(t *testing.T) {
	request := fixtureRequest()
	request.GitHubToken = "ghs_run"
	request.MCPTokens = map[string]string{"figma": "figma-old"}
	request.RefreshMCPTokens = func(context.Context) (map[string]string, error) {
		return map[string]string{"figma": "figma-fresh", "other": "never-asked-for"}, nil
	}
	f := newTokenFixture(t, request)
	tokens, err := f.sandbox.MCPTokens(t.Context())
	if err != nil || len(tokens) != 1 || tokens["figma"] != "figma-fresh" {
		t.Fatalf("tokens = %v, %v", tokens, err)
	}
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	if f.host.secrets[protocol.MCPTokensEnv] != `{"figma":"figma-fresh"}` {
		t.Fatalf("secrets = %v", f.host.secrets)
	}
}

// A run the runner cannot refresh tokens for says so, rather than hanging.
func TestARefreshTheRunnerCannotMakeFails(t *testing.T) {
	request := fixtureRequest()
	request.GitHubToken = "ghs_run"
	request.Steps = []runner.Step{{Name: "build", Run: "cargo build", Image: rustImage}}
	f := newTokenFixture(t, request)
	if _, err := f.sandbox.GitHubToken(t.Context()); err == nil || !strings.Contains(err.Error(), "cannot get this run a fresh") {
		t.Fatalf("err = %v", err)
	}
}

func TestTheSandboxRefreshesOnlyWhatTheRunnerOffers(t *testing.T) {
	containers := sandboxContainers{}
	request := runner.RunRequest{MCPTokens: map[string]string{"figma": "x"}}
	refreshTokens(&request, "ghs_run", "", containers)
	if request.GitHubToken != "" || request.RefreshToken != nil || request.RefreshMCPTokens != nil {
		t.Fatalf("refreshing with nothing offered: %+v", request)
	}
	refreshTokens(&request, "ghs_run", kindGitHubToken+","+kindMCPTokens, containers)
	if request.GitHubToken != "ghs_run" || request.RefreshToken == nil || request.RefreshMCPTokens == nil {
		t.Fatalf("refreshing with both offered: %+v", request)
	}
}

// A Docker run that can refresh its token may outlast the hour one lasts;
// the job's container learns it may ask, and gets somewhere to keep tokens.
func TestALongRunWithRefreshableTokensRuns(t *testing.T) {
	var jobArgs []string
	c := Connector{
		Config: fixtureConfig(),
		getenv: func(string) string { return "" },
		runCmd: func(context.Context, []string, int, ...string) ([]byte, error) { return nil, nil },
		startContainer: func(_ []string, args ...string) (containerProcess, error) {
			jobArgs = slices.Clone(args)
			exchange := exchangeOf(args)
			return &fakeProc{waitFn: func() error {
				return os.WriteFile(filepath.Join(exchange, "result.json"), []byte(`{"state":"succeeded"}`), 0o600)
			}}, nil
		},
	}
	request := fixtureRequest()
	request.GitHubToken = "ghs_app_token"
	request.RefreshToken = func(context.Context) (string, error) { return "ghs_fresh", nil }
	request.TimeoutMillis = (4 * time.Hour).Milliseconds()
	if result := c.Execute(t.Context(), request, t.TempDir()); result.State != runner.StateSucceeded {
		t.Fatalf("result = %+v", result)
	}
	joined := strings.Join(jobArgs, " ")
	for _, want := range []string{"-e " + RefreshVariable + "=" + kindGitHubToken, "--tmpfs " + TokenDirectory + ":"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in job args: %s", want, joined)
		}
	}
	if strings.Contains(joined, "ghs_") {
		t.Fatalf("a token is in the job's arguments: %s", joined)
	}
}
