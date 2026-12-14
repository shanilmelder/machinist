package forge

import "testing"

func TestProviderOfKeepsEveryOwnerNameRepositoryOnGitHub(t *testing.T) {
	for repository, want := range map[string]Provider{
		"owner/repo":                         GitHub,
		"dev.azure.com/org/project/repo":     AzureDevOps,
		"Dev.Azure.Com/org/project/repo":     AzureDevOps,
		"dev.azure.com":                      GitHub,
		"devXazure.com/org/project/repo":     GitHub,
		"not a repository":                   GitHub,
		"":                                   GitHub,
		"github.com/owner/repo/extra/pieces": GitHub,
	} {
		if got := ProviderOf(repository); got != want {
			t.Errorf("ProviderOf(%q) = %s, want %s", repository, got, want)
		}
	}
}

func TestParseRepoReadsGitHubAndAzureDevOps(t *testing.T) {
	for input, want := range map[string]Repo{
		"owner/repo":       {Provider: GitHub, Owner: "owner", Name: "repo"},
		"Owner-1/re_po.go": {Provider: GitHub, Owner: "Owner-1", Name: "re_po.go"},
		"dev.azure.com/contoso/Platform/api": {
			Provider: AzureDevOps, Owner: "contoso", Project: "Platform", Name: "api",
		},
		"dev.azure.com/contoso/My Project/web.app": {
			Provider: AzureDevOps, Owner: "contoso", Project: "My Project", Name: "web.app",
		},
		"https://dev.azure.com/contoso/My%20Project/_git/web.app": {
			Provider: AzureDevOps, Owner: "contoso", Project: "My Project", Name: "web.app",
		},
		"https://contoso@dev.azure.com/contoso/Platform/_git/api.git/": {
			Provider: AzureDevOps, Owner: "contoso", Project: "Platform", Name: "api",
		},
	} {
		got, err := ParseRepo(input)
		if err != nil {
			t.Errorf("ParseRepo(%q): %v", input, err)
			continue
		}
		if got != want {
			t.Errorf("ParseRepo(%q) = %+v, want %+v", input, got, want)
		}
		again, err := ParseRepo(got.String())
		if err != nil || again != got {
			t.Errorf("ParseRepo(%q) = %+v, %v; want it to read back as %+v", got.String(), again, err, got)
		}
	}
}

func TestParseRepoReadsTheOlderVisualStudioAddresses(t *testing.T) {
	for address, want := range map[string]string{
		"https://shanilmelder.visualstudio.com/Platform/_git/api":                       "dev.azure.com/shanilmelder/Platform/api",
		"https://shanilmelder.visualstudio.com/DefaultCollection/My%20Project/_git/web": "dev.azure.com/shanilmelder/My Project/web",
		"https://me@Shanilmelder.VisualStudio.com/Platform/_git/api.git/":               "dev.azure.com/Shanilmelder/Platform/api",
		"https://shanilmelder.visualstudio.com/_git/Platform":                           "dev.azure.com/shanilmelder/Platform/Platform",
		"https://dev.azure.com/contoso/_git/Platform":                                   "dev.azure.com/contoso/Platform/Platform",
	} {
		repo, err := ParseRepo(address)
		if err != nil || repo.String() != want {
			t.Errorf("%s: repo = %q, %v, want %q", address, repo.String(), err, want)
		}
	}
	for _, bad := range []string{
		"https://visualstudio.com/Platform/_git/api",
		"https://shanilmelder.visualstudio.com/Platform/api",
		"https://shanilmelder.visualstudio.com/Platform/_git/api/extra",
	} {
		if _, err := ParseRepo(bad); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

func TestParseRepoRefusesWhatItCannotPlace(t *testing.T) {
	for _, input := range []string{
		"",
		"owner",
		"owner/repo/extra",
		"owner/..",
		"-owner/repo",
		"dev.azure.com/contoso/Platform",
		"dev.azure.com/contoso/Platform/api/extra",
		"dev.azure.com/-contoso/Platform/api",
		"dev.azure.com/contoso/../api",
		"dev.azure.com/contoso/Platform/a;b",
		"dev.azure.com/contoso/Platform /api",
		"https://github.com/owner/repo",
		"https://dev.azure.com/contoso/Platform/api",
	} {
		if got, err := ParseRepo(input); err == nil {
			t.Errorf("ParseRepo(%q) = %+v, want an error", input, got)
		}
	}
}

func TestRepoLinksToItsHost(t *testing.T) {
	github := Repo{Provider: GitHub, Owner: "owner", Name: "repo"}
	if got := github.PullRequestURL(7); got != "https://github.com/owner/repo/pull/7" {
		t.Errorf("GitHub pull request URL = %s", got)
	}
	azure := Repo{Provider: AzureDevOps, Owner: "contoso", Project: "My Project", Name: "api"}
	if got := azure.WebURL(); got != "https://dev.azure.com/contoso/My%20Project/_git/api" {
		t.Errorf("Azure DevOps web URL = %s", got)
	}
	if got := azure.PullRequestURL(7); got != "https://dev.azure.com/contoso/My%20Project/_git/api/pullrequest/7" {
		t.Errorf("Azure DevOps pull request URL = %s", got)
	}
}
