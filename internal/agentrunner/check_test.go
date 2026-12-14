package agentrunner

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/runner"
)

func TestCheckRunsOneStepThatReachesTheRepository(t *testing.T) {
	var requests []runner.RunRequest
	executor := executorFunc(func(_ context.Context, request runner.RunRequest) runner.RunResult {
		requests = append(requests, request)
		return runner.RunResult{State: runner.StateSucceeded}
	})
	var output bytes.Buffer
	cfg := config.Runner{DataDirectory: t.TempDir(), Env: []string{"ANTHROPIC_API_KEY"}}
	if err := Check(t.Context(), executor, cfg, "owner/repo", &output); err != nil {
		t.Fatal(err)
	}
	if got := output.String(); got != "ok: a step reached owner/repo, with 1 variables from env\n" {
		t.Fatalf("output = %q", got)
	}
	if len(requests) != 1 {
		t.Fatalf("requests = %+v", requests)
	}
	request := requests[0]
	if !runner.ValidRunID(request.RunID) || request.Repository != "owner/repo" || request.Vars["repo"] != "owner/repo" || !strings.HasPrefix(request.Branch, "machinist/check-") {
		t.Fatalf("request = %+v", request)
	}
	if len(request.Steps) != 1 || !strings.Contains(request.Steps[0].Run, "git ls-remote") {
		t.Fatalf("steps = %+v", request.Steps)
	}
}

func TestCheckPrintsErrorAndFails(t *testing.T) {
	executor := executorFunc(func(context.Context, runner.RunRequest) runner.RunResult {
		return runner.RunResult{State: runner.StateFailed, Error: "step reach-repository: command exited with status 128"}
	})
	var output bytes.Buffer
	cfg := config.Runner{DataDirectory: t.TempDir()}
	if err := Check(t.Context(), executor, cfg, "owner/repo", &output); err == nil || !strings.Contains(output.String(), "failed: step reach-repository") {
		t.Fatalf("err = %v, output = %q", err, output.String())
	}
}

func TestCheckReachesAnAzureDevOpsRepositoryWithItsOwnToken(t *testing.T) {
	var requests []runner.RunRequest
	executor := executorFunc(func(_ context.Context, request runner.RunRequest) runner.RunResult {
		requests = append(requests, request)
		return runner.RunResult{State: runner.StateSucceeded}
	})
	cfg := config.Runner{DataDirectory: t.TempDir()}
	link := "https://dev.azure.com/contoso/My%20Project/_git/api"

	checkEnv = func(string) string { return "" }
	t.Cleanup(func() { checkEnv = os.Getenv })
	if err := Check(t.Context(), executor, cfg, link, io.Discard); err == nil || !strings.Contains(err.Error(), "AZURE_DEVOPS_PAT") {
		t.Fatalf("with no token, err = %v", err)
	}
	if len(requests) != 0 {
		t.Fatal("a check ran with no token")
	}

	checkEnv = func(name string) string { return map[string]string{"AZURE_DEVOPS_PAT": "pat"}[name] }
	var output bytes.Buffer
	if err := Check(t.Context(), executor, cfg, link, &output); err != nil {
		t.Fatal(err)
	}
	request := requests[0]
	if request.Repository != "dev.azure.com/contoso/My Project/api" || request.GitHubToken != "pat" {
		t.Fatalf("request = %+v", request)
	}
	if !strings.Contains(request.Steps[0].Run, "$MACHINIST_REPO_URL") {
		t.Fatalf("step = %q", request.Steps[0].Run)
	}
	if !strings.Contains(output.String(), "reached dev.azure.com/contoso/My Project/api") {
		t.Fatalf("output = %q", output.String())
	}
}
