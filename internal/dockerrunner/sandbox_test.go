package dockerrunner

import (
	"errors"
	"testing"

	"github.com/owainlewis/machinist/internal/runner"
)

// The connector strips the token from request.json and hands it to the
// container in GH_TOKEN, so an Azure DevOps run finds its token there.
func TestTheSandboxUsesTheRunTokenTheConnectorPassed(t *testing.T) {
	for _, repository := range []string{"dev.azure.com/org/project/repo", "owner/repo"} {
		token, err := sandboxToken(runner.RunRequest{Repository: repository}, "run-token")
		if err != nil || token != "run-token" {
			t.Errorf("%s: token = %q, %v; want run-token", repository, token, err)
		}
	}
}

func TestTheSandboxFailsWithoutAToken(t *testing.T) {
	if _, err := sandboxToken(runner.RunRequest{Repository: "dev.azure.com/org/project/repo"}, ""); !errors.Is(err, runner.ErrNoAzureDevOpsToken) {
		t.Errorf("Azure DevOps: err = %v, want ErrNoAzureDevOpsToken", err)
	}
	if _, err := sandboxToken(runner.RunRequest{Repository: "owner/repo"}, ""); !errors.Is(err, runner.ErrNoGitHubToken) {
		t.Errorf("GitHub: err = %v, want ErrNoGitHubToken", err)
	}
}
