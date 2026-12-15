package runner

import (
	"fmt"
	"strings"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/githubauth"
)

// hostEnvironment is what a run's steps need to reach the code host that
// holds repository with token: Git's credentials for that one repository and
// the host's own tools' token. Nothing is written to Git configuration,
// command arguments or remote URLs.
func hostEnvironment(token, repository string) ([]string, error) {
	switch provider := forge.ProviderOf(repository); provider {
	case forge.GitHub:
		return githubauth.GitHubEnvironment(token, repository)
	case forge.AzureDevOps:
		return azdo.Environment(token, repository)
	default:
		return nil, fmt.Errorf("%s: runs cannot reach %s repositories yet", repository, provider)
	}
}

// HostEnvironment is the environment that lets a step reach repository's host
// with token, as every step of a run on it gets. A Docker runner gives it to
// a step it runs in the step's own image.
func HostEnvironment(token, repository string) ([]string, error) {
	return hostEnvironment(token, repository)
}

// HostEnvironmentNames are the names of the variables HostEnvironment sets
// for repository, which hold the token. They are never written to disk.
func HostEnvironmentNames(repository string) []string {
	entries, err := hostEnvironment("redacted", repository)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name, _, _ := strings.Cut(entry, "=")
		names = append(names, name)
	}
	return names
}
