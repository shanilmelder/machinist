package azdo

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/owainlewis/machinist/internal/forge"
)

// Environment supplies a run's credentials for one Azure DevOps repository,
// scoped to that repository alone. No credentials are written to Git
// configuration files, command arguments or remote URLs: Git reads the
// Authorization header from the environment, for the repository's URL only.
//
// It also names the host and the repository's clone URL for the factory's
// scripts (MACHINIST_FORGE, MACHINIST_REPO_URL), and gives the token to the
// run's tools as AZURE_DEVOPS_TOKEN.
func Environment(token, repository string) ([]string, error) {
	if token == "" || strings.ContainsAny(token, "\r\n\x00") {
		return nil, errors.New("azure devops: credentials require a token")
	}
	repo, err := parse(repository)
	if err != nil {
		return nil, err
	}
	cloneURL := repo.WebURL()
	// A reset entry before each setting keeps broader credentials from the
	// user's configuration out.
	settings := [][2]string{
		{"credential.helper", ""},
		{"http.extraHeader", ""},
		{"http." + DefaultBaseURL + "/.extraHeader", ""},
		{"http." + cloneURL + ".extraHeader", ""},
		{"http." + cloneURL + ".extraHeader", "Authorization: " + Authorization(token)},
	}
	env := []string{
		"MACHINIST_FORGE=" + string(forge.AzureDevOps),
		"MACHINIST_REPO_URL=" + cloneURL,
		"AZURE_DEVOPS_TOKEN=" + token,
		"GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=",
		"GIT_CONFIG_COUNT=" + strconv.Itoa(len(settings)),
	}
	for i, pair := range settings {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, pair[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, pair[1]))
	}
	return env, nil
}
