package config

import (
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/azdo"
)

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestAzureDevOpsIsOffUntilItNamesAnOrganization(t *testing.T) {
	azure, err := applyAzureDevOpsDefaults(AzureDevOps{}, env(nil))
	if err != nil || azure.Enabled() {
		t.Fatalf("azure = %+v, err = %v", azure, err)
	}
	if _, err := applyAzureDevOpsDefaults(AzureDevOps{Repositories: []string{"P/r"}}, env(nil)); err == nil || !strings.Contains(err.Error(), "organization") {
		t.Fatalf("repositories with no organization: err = %v", err)
	}
	// Repositories may all be added on Settings → Repositories.
	azure, err = applyAzureDevOpsDefaults(AzureDevOps{Organization: "contoso"}, env(map[string]string{"AZURE_DEVOPS_PAT": "pat"}))
	if err != nil || !azure.Enabled() || len(azure.Repositories) != 0 {
		t.Fatalf("azure = %+v, err = %v", azure, err)
	}
}

func TestAzureDevOpsReadsEachPersonsOwnToken(t *testing.T) {
	azure, err := applyAzureDevOpsDefaults(AzureDevOps{
		Organization: "contoso",
		UserPATs:     map[string]string{"Alice": "ALICE_PAT", "bob": "BOB_PAT"},
	}, env(map[string]string{"ALICE_PAT": "a", "BOB_PAT": "b"}))
	if err != nil {
		t.Fatal(err)
	}
	if azure.UserTokens["Alice"] != "a" || azure.UserTokens["bob"] != "b" {
		t.Fatalf("tokens = %v", azure.UserTokens)
	}
	// With people's own tokens, Machinist may have none of its own.
	if azure.HasSharedSignIn() || azure.Credentials() != nil {
		t.Fatalf("shared sign-in = %v", azure.Credentials())
	}
	for name, test := range map[string]struct {
		azure AzureDevOps
		want  string
	}{
		"token not set":       {AzureDevOps{Organization: "contoso", UserPATs: map[string]string{"alice": "MISSING"}}, "MISSING"},
		"not a login":         {AzureDevOps{Organization: "contoso", UserPATs: map[string]string{"al ice": "ALICE_PAT"}}, "GitHub login"},
		"same login twice":    {AzureDevOps{Organization: "contoso", UserPATs: map[string]string{"alice": "ALICE_PAT", "ALICE": "BOB_PAT"}}, "same GitHub login"},
		"named shared unset":  {AzureDevOps{Organization: "contoso", PATEnv: "SHARED", UserPATs: map[string]string{"alice": "ALICE_PAT"}}, "SHARED"},
		"boards need shared":  {AzureDevOps{Organization: "contoso", UserPATs: map[string]string{"alice": "ALICE_PAT"}, Boards: &AzureBoards{AllowedUsers: []string{"a@contoso.com"}, Projects: map[string]string{"P": "owner/repo"}}}, "boards"},
		"variable not a name": {AzureDevOps{Organization: "contoso", UserPATs: map[string]string{"alice": "not a name"}}, "environment variable"},
	} {
		_, err := applyAzureDevOpsDefaults(test.azure, env(map[string]string{"ALICE_PAT": "a", "BOB_PAT": "b"}))
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: err = %v, want it to mention %q", name, err, test.want)
		}
	}
}

func TestAzureBoardsMapsWorkToRepositories(t *testing.T) {
	azure, err := applyAzureDevOpsDefaults(AzureDevOps{
		Organization: "contoso",
		Boards: &AzureBoards{
			AllowedUsers: []string{" alice@contoso.com "},
			Projects:     map[string]string{"Platform": "https://dev.azure.com/contoso/Platform/_git/api"},
			AreaPaths:    map[string]string{`Web\Front end\`: "owner/web"},
		},
	}, env(map[string]string{"AZURE_DEVOPS_PAT": "pat"}))
	if err != nil {
		t.Fatal(err)
	}
	boards := azure.Boards
	if boards.Tag != "machinist" || boards.PollSeconds != 60 || boards.MaxJobsPerHour != 10 || boards.AllowedUsers[0] != "alice@contoso.com" {
		t.Fatalf("boards = %+v", boards)
	}
	if boards.Projects["Platform"] != "dev.azure.com/contoso/Platform/api" || boards.AreaPaths[`Web\Front end`] != "owner/web" {
		t.Fatalf("routes = %v, %v", boards.Projects, boards.AreaPaths)
	}
	if got := strings.Join(boards.WatchedProjects(), ","); got != "Platform,Web" {
		t.Fatalf("watched projects = %s", got)
	}
	base := func() *AzureBoards {
		return &AzureBoards{AllowedUsers: []string{"a@contoso.com"}, Projects: map[string]string{"P": "owner/repo"}}
	}
	for name, change := range map[string]func(*AzureBoards){
		"no one allowed":      func(b *AzureBoards) { b.AllowedUsers = nil },
		"nothing mapped":      func(b *AzureBoards) { b.Projects = nil },
		"not a repository":    func(b *AzureBoards) { b.Projects = map[string]string{"P": "nope"} },
		"same tags":           func(b *AzureBoards) { b.InProgressTag = "Machinist" },
		"tag with semicolon":  func(b *AzureBoards) { b.Tag = "a;b" },
		"polls too often":     func(b *AzureBoards) { b.PollSeconds = 5 },
		"area path with sash": func(b *AzureBoards) { b.AreaPaths = map[string]string{"P/Team": "owner/repo"} },
	} {
		boards := base()
		change(boards)
		if _, err := applyAzureDevOpsDefaults(AzureDevOps{Organization: "contoso", Boards: boards}, env(map[string]string{"AZURE_DEVOPS_PAT": "pat"})); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestAzureDevOpsWritesEachRepositoryInFull(t *testing.T) {
	azure, err := applyAzureDevOpsDefaults(AzureDevOps{
		Organization: "contoso",
		Repositories: []string{"Platform/api", "dev.azure.com/Contoso/My Project/web", "https://dev.azure.com/contoso/Ops/_git/infra"},
	}, env(map[string]string{"AZURE_DEVOPS_PAT": "pat"}))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"dev.azure.com/contoso/Platform/api", "dev.azure.com/contoso/My Project/web", "dev.azure.com/contoso/Ops/infra"}
	if strings.Join(azure.Repositories, ",") != strings.Join(want, ",") {
		t.Fatalf("repositories = %q, want %q", azure.Repositories, want)
	}
	if azure.PAT != "pat" || azure.PATEnv != DefaultAzureDevOpsPATEnv || azure.EffectiveMergeStrategy() != azdo.MergeSquash {
		t.Fatalf("azure = %+v", azure)
	}
	if _, ok := azure.Credentials().(azdo.PAT); !ok {
		t.Fatalf("credentials = %T, want a PAT", azure.Credentials())
	}
}

func TestAzureDevOpsSignsInAsAServicePrincipal(t *testing.T) {
	azure, err := applyAzureDevOpsDefaults(AzureDevOps{
		Organization: "contoso",
		Repositories: []string{"Platform/api"},
		ServicePrincipal: &AzureServicePrincipal{
			TenantID:        "11111111-2222-3333-4444-555555555555",
			ClientID:        "66666666-7777-8888-9999-000000000000",
			ClientSecretEnv: "MACHINIST_AZURE_SECRET",
		},
	}, env(map[string]string{"MACHINIST_AZURE_SECRET": "secret"}))
	if err != nil {
		t.Fatal(err)
	}
	principal, ok := azure.Credentials().(*azdo.ServicePrincipal)
	if !ok || principal.ClientSecret != "secret" || principal.TenantID != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("credentials = %#v", azure.Credentials())
	}
}

func TestAzureDevOpsRefusesWhatItCannotUse(t *testing.T) {
	principal := func() *AzureServicePrincipal {
		return &AzureServicePrincipal{TenantID: "11111111-2222-3333-4444-555555555555", ClientID: "66666666-7777-8888-9999-000000000000", ClientSecretEnv: "SECRET"}
	}
	withSecrets := env(map[string]string{"AZURE_DEVOPS_PAT": "pat", "SECRET": "s", "OTHER": "o"})
	for name, test := range map[string]struct {
		azure AzureDevOps
		env   func(string) string
		want  string
	}{
		"bad repository":        {AzureDevOps{Organization: "contoso", Repositories: []string{"just-a-name"}}, withSecrets, "project/repository"},
		"GitHub repository":     {AzureDevOps{Organization: "contoso", Repositories: []string{"https://github.com/o/r"}}, withSecrets, "repository"},
		"listed twice":          {AzureDevOps{Organization: "contoso", Repositories: []string{"P/r", "p/R"}}, withSecrets, "twice"},
		"unknown merge":         {AzureDevOps{Organization: "contoso", Repositories: []string{"P/r"}, MergeStrategy: "octopus"}, withSecrets, "merge_strategy"},
		"no PAT":                {AzureDevOps{Organization: "contoso", Repositories: []string{"P/r"}}, env(nil), "AZURE_DEVOPS_PAT"},
		"both sign-ins":         {AzureDevOps{Organization: "contoso", Repositories: []string{"P/r"}, PATEnv: "OTHER", ServicePrincipal: principal()}, withSecrets, "not both"},
		"no client secret":      {AzureDevOps{Organization: "contoso", Repositories: []string{"P/r"}, ServicePrincipal: principal()}, env(nil), "SECRET"},
		"commit name alone":     {AzureDevOps{Organization: "contoso", Repositories: []string{"P/r"}, CommitName: "Machinist"}, withSecrets, "together"},
		"commit email not mail": {AzureDevOps{Organization: "contoso", Repositories: []string{"P/r"}, CommitName: "M", CommitEmail: "nope"}, withSecrets, "commit_email"},
		"tenant not a GUID": {AzureDevOps{Organization: "contoso", Repositories: []string{"P/r"}, ServicePrincipal: &AzureServicePrincipal{
			TenantID: "contoso.onmicrosoft.com", ClientID: "66666666-7777-8888-9999-000000000000", ClientSecretEnv: "SECRET",
		}}, withSecrets, "tenant_id"},
	} {
		_, err := applyAzureDevOpsDefaults(test.azure, test.env)
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: err = %v, want it to mention %q", name, err, test.want)
		}
	}
}

func TestConfigRepositoriesListsGitHubThenAzureDevOps(t *testing.T) {
	cfg := Config{GitHub: GitHub{Repositories: []string{"owner/repo"}}, AzureDevOps: AzureDevOps{Repositories: []string{"dev.azure.com/contoso/P/r"}}}
	if got := strings.Join(cfg.Repositories(), ","); got != "owner/repo,dev.azure.com/contoso/P/r" {
		t.Fatalf("repositories = %s", got)
	}
}

func TestAzureDevOpsTakesRepositoriesInOtherOrganizations(t *testing.T) {
	azure, err := applyAzureDevOpsDefaults(AzureDevOps{
		Organization: "Contoso",
		Repositories: []string{"P/r", "https://Fabrikam@dev.azure.com/Fabrikam/Q/_git/s", "dev.azure.com/contoso/P/t"},
		Boards: &AzureBoards{
			AllowedUsers: []string{"ada@contoso.com"},
			Projects:     map[string]string{"P": "dev.azure.com/fabrikam/Q/s"},
		},
	}, env(map[string]string{"AZURE_DEVOPS_PAT": "pat"}))
	if err != nil {
		t.Fatal(err)
	}
	// Machinist's own organization is written its way; others as given.
	if got := strings.Join(azure.Repositories, " "); got != "dev.azure.com/Contoso/P/r dev.azure.com/Fabrikam/Q/s dev.azure.com/Contoso/P/t" {
		t.Fatalf("repositories = %s", got)
	}
	if got := azure.Boards.Projects["P"]; got != "dev.azure.com/fabrikam/Q/s" {
		t.Fatalf("boards route = %s", got)
	}
	if !ValidAzureOrganization("TIQRI-Corp") || ValidAzureOrganization("not/one") || ValidAzureOrganization("-x") {
		t.Fatal("ValidAzureOrganization")
	}
}

func TestAzureDevOpsReadsMachinistsTokenForOtherOrganizations(t *testing.T) {
	secrets := env(map[string]string{"AZURE_DEVOPS_PAT": "home-pat", "TIQRI_PAT": " tiqri-pat "})
	azure, err := applyAzureDevOpsDefaults(AzureDevOps{
		Organization:  "contoso",
		Organizations: map[string]*AzureOrganization{"TIQRI-Corp": {PATEnv: "TIQRI_PAT"}},
	}, secrets)
	if err != nil {
		t.Fatal(err)
	}
	for organization, want := range map[string]azdo.Credentials{"": azdo.PAT("home-pat"), "Contoso": azdo.PAT("home-pat"), "tiqri-corp": azdo.PAT("tiqri-pat"), "fabrikam": nil} {
		if got := azure.OrganizationCredentials(organization); got != want {
			t.Errorf("OrganizationCredentials(%q) = %v, want %v", organization, got, want)
		}
	}

	for name, test := range map[string]struct {
		organizations map[string]*AzureOrganization
		want          string
	}{
		"not a name":       {map[string]*AzureOrganization{"not/one": {PATEnv: "TIQRI_PAT"}}, "not an Azure DevOps organization"},
		"its own":          {map[string]*AzureOrganization{"CONTOSO": {PATEnv: "TIQRI_PAT"}}, "that is azure_devops.organization"},
		"twice":            {map[string]*AzureOrganization{"Tiqri": {PATEnv: "TIQRI_PAT"}, "tiqri": {PATEnv: "TIQRI_PAT"}}, "same organization"},
		"no pat_env":       {map[string]*AzureOrganization{"tiqri": {}}, "pat_env"},
		"empty entry":      {map[string]*AzureOrganization{"tiqri": nil}, "pat_env"},
		"variable not set": {map[string]*AzureOrganization{"tiqri": {PATEnv: "MISSING_PAT"}}, "set MISSING_PAT"},
	} {
		_, err := applyAzureDevOpsDefaults(AzureDevOps{Organization: "contoso", Organizations: test.organizations}, secrets)
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: err = %v, want it to mention %q", name, err, test.want)
		}
	}
	if _, err := applyAzureDevOpsDefaults(AzureDevOps{Organizations: map[string]*AzureOrganization{"tiqri": {PATEnv: "TIQRI_PAT"}}}, secrets); err == nil {
		t.Error("took other organizations without azure_devops.organization")
	}
}

func TestEachOrganizationMayHaveItsOwnAzureBoards(t *testing.T) {
	secrets := env(map[string]string{"AZURE_DEVOPS_PAT": "home-pat", "TIQRI_PAT": "tiqri-pat"})
	board := func(projects map[string]string) *AzureBoards {
		return &AzureBoards{AllowedUsers: []string{" ada@tiqri.com "}, Projects: projects}
	}
	azure, err := applyAzureDevOpsDefaults(AzureDevOps{
		Organization: "contoso",
		Boards:       board(map[string]string{"Platform": "owner/web"}),
		Organizations: map[string]*AzureOrganization{
			"TIQRI-Corp": {PATEnv: "TIQRI_PAT", Boards: board(map[string]string{"knowledge-assistant": "dev.azure.com/tiqri-corp/knowledge-assistant/tiqview"})},
		},
	}, secrets)
	if err != nil {
		t.Fatal(err)
	}
	all := azure.AllBoards()
	if len(all) != 2 || !all[0].Home || all[0].Organization != "contoso" || all[1].Home || all[1].Organization != "TIQRI-Corp" {
		t.Fatalf("AllBoards = %+v", all)
	}
	tiqri := all[1].Boards
	if tiqri.Tag != "machinist" || tiqri.PollSeconds != 60 || tiqri.MaxJobsPerHour != 10 || tiqri.AllowedUsers[0] != "ada@tiqri.com" {
		t.Fatalf("TIQRI-Corp's boards defaults = %+v", tiqri)
	}
	// Its organization is spelled as azure_devops.organizations spells it.
	if got := tiqri.Projects["knowledge-assistant"]; got != "dev.azure.com/TIQRI-Corp/knowledge-assistant/tiqview" {
		t.Fatalf("route = %s", got)
	}
	if got := all[0].Boards.Projects["Platform"]; got != "owner/web" {
		t.Fatalf("home route = %s", got)
	}

	_, err = applyAzureDevOpsDefaults(AzureDevOps{
		Organization:  "contoso",
		Organizations: map[string]*AzureOrganization{"TIQRI-Corp": {PATEnv: "TIQRI_PAT", Boards: &AzureBoards{Projects: map[string]string{"P": "owner/repo"}}}},
	}, secrets)
	if err == nil || !strings.Contains(err.Error(), "azure_devops.organizations.TIQRI-Corp.boards.allowed_users") {
		t.Fatalf("err = %v, want it to name TIQRI-Corp's boards", err)
	}
}
