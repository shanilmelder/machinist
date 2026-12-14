package runner

import (
	"fmt"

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
