package runner

import (
	"errors"
	"slices"
	"testing"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/githubauth"
)

func TestHostEnvironmentIsGitHubsForAGitHubRepository(t *testing.T) {
	got, err := hostEnvironment("token", "owner/repo")
	if err != nil {
		t.Fatal(err)
	}
	want, err := githubauth.GitHubEnvironment("token", "owner/repo")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("environment = %v, want GitHub's %v", got, want)
	}
}

func TestHostEnvironmentIsAzureDevOpsForAnAzureRepository(t *testing.T) {
	got, err := hostEnvironment("token", "dev.azure.com/org/project/repo")
	if err != nil {
		t.Fatal(err)
	}
	want, err := azdo.Environment("token", "dev.azure.com/org/project/repo")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("environment = %v, want Azure DevOps' %v", got, want)
	}
}

func TestAnAzureRunDoesNotBorrowTheRunnersGitHubToken(t *testing.T) {
	_, err := RunToken(RunRequest{Repository: "dev.azure.com/org/project/repo"}, "gh-token")
	if !errors.Is(err, ErrNoAzureDevOpsToken) {
		t.Fatalf("err = %v, want ErrNoAzureDevOpsToken", err)
	}
	if token, err := RunToken(RunRequest{Repository: "owner/repo"}, "gh-token"); err != nil || token != "gh-token" {
		t.Fatalf("GitHub run token = %q, %v", token, err)
	}
}
