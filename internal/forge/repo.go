// Package forge is what Machinist needs of a code host, such as GitHub or
// Azure DevOps: where a repository lives, its pull requests and their checks,
// reviews and comments. Each host implements Forge, and a Router sends every
// call to the host that holds the repository it names.
package forge

import (
	"fmt"
	"regexp"
	"strings"
)

// Provider names a code host.
type Provider string

const (
	// GitHub is github.com. A repository written as owner/name is on GitHub.
	GitHub Provider = "github"
	// AzureDevOps is Azure Repos on dev.azure.com. A repository is written
	// dev.azure.com/organization/project/name.
	AzureDevOps Provider = "azure-devops"
)

// azureDevOpsHost leads every Azure DevOps repository Machinist names.
const azureDevOpsHost = "dev.azure.com"

var (
	gitHubName = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9_.-]{0,99})/[A-Za-z0-9](?:[A-Za-z0-9_.-]{0,99})$`)
	// Azure DevOps organizations are letters, digits and hyphens. Projects
	// and repositories may also hold spaces, dots and underscores; names with
	// other punctuation are refused rather than guessed at.
	azureOrganization = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,48}[A-Za-z0-9])?$`)
	azureName         = regexp.MustCompile(`^[A-Za-z0-9_](?:[A-Za-z0-9 _.-]{0,62}[A-Za-z0-9_-])?$`)
)

// Repo is one repository on a code host.
type Repo struct {
	Provider Provider
	// Owner is the GitHub user or organization, or the Azure DevOps
	// organization.
	Owner string
	// Project is the Azure DevOps project. It is empty on GitHub.
	Project string
	Name    string
}

// ProviderOf names the host of a repository as Machinist writes it, without
// checking the rest of the name. Anything not on dev.azure.com is GitHub's, so
// every repository Machinist knew before other hosts keeps its meaning.
func ProviderOf(repository string) Provider {
	host, _, found := strings.Cut(repository, "/")
	if found && strings.EqualFold(host, azureDevOpsHost) {
		return AzureDevOps
	}
	return GitHub
}

// ParseRepo reads a repository as Machinist writes it: owner/name on GitHub,
// or dev.azure.com/organization/project/name on Azure DevOps. An Azure Repos
// clone or web address is accepted too and read as the same repository, on
// either of the addresses Azure DevOps gives an organization:
// https://dev.azure.com/organization/project/_git/name, or the older
// https://organization.visualstudio.com/project/_git/name.
func ParseRepo(repository string) (Repo, error) {
	trimmed := strings.TrimSpace(repository)
	if rest, ok := cutPrefixFold(trimmed, "https://"); ok {
		return parseAzureURL(rest, repository)
	}
	if ProviderOf(trimmed) == AzureDevOps {
		return parseAzure(trimmed, repository)
	}
	if !gitHubName.MatchString(trimmed) || strings.Contains(trimmed, "..") {
		return Repo{}, fmt.Errorf("invalid GitHub repository %q: write it as owner/name", repository)
	}
	owner, name, _ := strings.Cut(trimmed, "/")
	return Repo{Provider: GitHub, Owner: owner, Name: name}, nil
}

// String writes the repository the way Machinist stores it.
func (r Repo) String() string {
	if r.Provider == AzureDevOps {
		return azureDevOpsHost + "/" + r.Owner + "/" + r.Project + "/" + r.Name
	}
	return r.Owner + "/" + r.Name
}

// WebURL is the repository's page on its host.
func (r Repo) WebURL() string {
	if r.Provider == AzureDevOps {
		return "https://" + azureDevOpsHost + "/" + pathEscape(r.Owner) + "/" + pathEscape(r.Project) + "/_git/" + pathEscape(r.Name)
	}
	return "https://github.com/" + r.Owner + "/" + r.Name
}

// PullRequestURL is the page of one of the repository's pull requests.
func (r Repo) PullRequestURL(number int) string {
	if r.Provider == AzureDevOps {
		return fmt.Sprintf("%s/pullrequest/%d", r.WebURL(), number)
	}
	return fmt.Sprintf("%s/pull/%d", r.WebURL(), number)
}

func parseAzure(trimmed, original string) (Repo, error) {
	parts := strings.Split(trimmed, "/")
	if len(parts) != 4 {
		return Repo{}, fmt.Errorf("invalid Azure DevOps repository %q: write it as dev.azure.com/organization/project/repository", original)
	}
	return azureRepo(parts[1], parts[2], parts[3], original)
}

// visualStudioHost ends the older address of an organization,
// organization.visualstudio.com, which reaches the same organization as
// dev.azure.com/organization.
const visualStudioHost = ".visualstudio.com"

// parseAzureURL reads an Azure Repos address: https://dev.azure.com/
// organization/project/_git/name or https://organization.visualstudio.com/
// project/_git/name, with or without a user before the host, a trailing slash
// or .git, and the older addresses' DefaultCollection. A repository named for
// its project may leave the project out: .../_git/name.
func parseAzureURL(rest, original string) (Repo, error) {
	if at := strings.LastIndex(rest, "@"); at >= 0 && at < strings.Index(rest+"/", "/") {
		rest = rest[at+1:]
	}
	rest = strings.TrimSuffix(strings.TrimSuffix(rest, "/"), ".git")
	parts := strings.Split(rest, "/")
	host := strings.ToLower(parts[0])
	var organization string
	var path []string
	switch {
	case host == azureDevOpsHost && len(parts) > 1:
		organization, path = parts[1], parts[2:]
	case strings.HasSuffix(host, visualStudioHost) && len(host) > len(visualStudioHost):
		organization, path = parts[0][:len(host)-len(visualStudioHost)], parts[1:]
		if len(path) > 0 && strings.EqualFold(path[0], "DefaultCollection") {
			path = path[1:]
		}
	}
	switch {
	case len(path) == 3 && path[1] == "_git":
		return azureRepo(organization, unescape(path[0]), unescape(path[2]), original)
	case len(path) == 2 && path[0] == "_git":
		return azureRepo(organization, unescape(path[1]), unescape(path[1]), original)
	}
	return Repo{}, fmt.Errorf("invalid repository address %q: write an Azure Repos address as https://dev.azure.com/organization/project/_git/repository or https://organization.visualstudio.com/project/_git/repository", original)
}

func azureRepo(organization, project, name, original string) (Repo, error) {
	if !azureOrganization.MatchString(organization) {
		return Repo{}, fmt.Errorf("invalid Azure DevOps repository %q: the organization %q may hold only letters, digits and hyphens", original, organization)
	}
	for _, part := range []string{project, name} {
		if !azureName.MatchString(part) || strings.Contains(part, "..") {
			return Repo{}, fmt.Errorf("invalid Azure DevOps repository %q: %q may hold only letters, digits, spaces, dots, hyphens and underscores", original, part)
		}
	}
	return Repo{Provider: AzureDevOps, Owner: organization, Project: project, Name: name}, nil
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return s, false
}

// pathEscape escapes the one character Azure DevOps names may hold that a URL
// path may not.
func pathEscape(part string) string { return strings.ReplaceAll(part, " ", "%20") }

func unescape(part string) string { return strings.ReplaceAll(part, "%20", " ") }

// PullRequestURL is the page of a pull request in repository, as Machinist
// writes repositories. A name it cannot read is taken to be GitHub's, as it
// always was.
func PullRequestURL(repository string, number int) string {
	if repo, err := ParseRepo(repository); err == nil {
		return repo.PullRequestURL(number)
	}
	return fmt.Sprintf("https://github.com/%s/pull/%d", repository, number)
}
