package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/engine"
	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/sources"
	"github.com/owainlewis/machinist/internal/tickets"
)

func testAzure() *azureDevOps {
	return newAzureDevOps(config.AzureDevOps{
		Organization: "contoso",
		Repositories: []string{"dev.azure.com/contoso/P/r"},
		PAT:          "pat-secret",
		CommitName:   "Machinist",
		CommitEmail:  "machinist@contoso.com",
	}, nil)
}

func TestNoAzureDevOpsLeavesGitHubsTokensAsTheyAre(t *testing.T) {
	if newAzureDevOps(config.AzureDevOps{}, nil) != nil {
		t.Fatal("azure_devops off made a connection")
	}
	if runTokens(nil, nil) != nil || runIdentities(nil, nil) != nil {
		t.Fatal("with no Azure DevOps, a missing GitHub App must stay nil")
	}
}

func TestRunTokensComeFromTheRepositorysHost(t *testing.T) {
	github := func(_ context.Context, owner, repository string) (string, error) {
		return "github:" + owner + ":" + repository, nil
	}
	tokens := runTokens(github, testAzure())
	if token, err := tokens(t.Context(), "u1", "owner/repo"); err != nil || token != "github:u1:owner/repo" {
		t.Fatalf("GitHub token = %q, %v", token, err)
	}
	if token, err := tokens(t.Context(), "u1", "dev.azure.com/contoso/P/r"); err != nil || token != "pat-secret" {
		t.Fatalf("Azure DevOps token = %q, %v", token, err)
	}
	if _, err := runTokens(nil, testAzure())(t.Context(), "u1", "owner/repo"); !errors.Is(err, engine.ErrNoGitHubApp) {
		t.Fatalf("with no GitHub App, err = %v, want ErrNoGitHubApp so the runner uses GH_TOKEN", err)
	}
}

func TestRunIdentitiesKeepTheGitHubAppToGitHub(t *testing.T) {
	github := func(context.Context, string, string) (string, string, error) {
		return "app[bot]", "1+app[bot]@users.noreply.github.com", nil
	}
	identities := runIdentities(github, testAzure())
	if name, _, err := identities(t.Context(), "u1", "owner/repo"); err != nil || name != "app[bot]" {
		t.Fatalf("GitHub identity = %q, %v", name, err)
	}
	if name, email, err := identities(t.Context(), "u1", "dev.azure.com/contoso/P/r"); err != nil || name != "Machinist" || email != "machinist@contoso.com" {
		t.Fatalf("Azure DevOps identity = %q <%s>, %v", name, email, err)
	}
	unnamed := testAzure()
	unnamed.settings.CommitName, unnamed.settings.CommitEmail = "", ""
	if _, _, err := runIdentities(github, unnamed)(t.Context(), "u1", "dev.azure.com/contoso/P/r"); !errors.Is(err, engine.ErrNoGitHubApp) {
		t.Fatalf("with no commit_name, err = %v, want runs to commit as github.handle", err)
	}
}

func TestForgesRouteAzureDevOpsOnlyWhenItIsOn(t *testing.T) {
	without := newForges(nil, nil)
	if _, err := without.Host("dev.azure.com/contoso/P/r"); err == nil {
		t.Fatal("Azure DevOps was routed without azure_devops")
	}
	with := newForges(nil, testAzure())
	if _, err := with.Host("dev.azure.com/contoso/P/r"); err != nil {
		t.Fatal(err)
	}
}

// logins is a store's GitHub logins for a test, by Machinist user ID.
func logins(byUser map[string]string) func(context.Context, string) (string, error) {
	return func(_ context.Context, userID string) (string, error) {
		if login, ok := byUser[userID]; ok {
			return login, nil
		}
		return "", tickets.ErrNotFound
	}
}

func peoplesAzure(shared string) *azureDevOps {
	return newAzureDevOps(config.AzureDevOps{
		Organization: "contoso",
		PAT:          shared,
		UserPATs:     map[string]string{"Alice": "ALICE_PAT"},
		UserTokens:   map[string]string{"Alice": "alice-pat"},
	}, logins(map[string]string{"u-alice": "alice", "u-bob": "bob"}))
}

func TestAPersonsAzureJobsUseTheirOwnTokenAlone(t *testing.T) {
	tokens := runTokens(nil, peoplesAzure("shared-pat"))
	for owner, want := range map[string]string{"u-alice": "alice-pat", "u-bob": "shared-pat", "": "shared-pat"} {
		if token, err := tokens(t.Context(), owner, "dev.azure.com/contoso/P/r"); err != nil || token != want {
			t.Errorf("owner %q: token = %q, %v, want %q", owner, token, err, want)
		}
	}
	// The control plane's own calls for a job sign in the same way.
	credentials := peoplesAzure("shared-pat").credentials
	if got, _ := credentials.Authorization(forge.ForOwner(t.Context(), "u-alice")); got != azdo.Authorization("alice-pat") {
		t.Fatalf("authorization for Alice's job = %q", got)
	}
	if got, _ := credentials.Authorization(t.Context()); got != azdo.Authorization("shared-pat") {
		t.Fatalf("authorization for no one's job = %q", got)
	}
}

func TestWithOnlyPeoplesTokensOtherJobsFailClearly(t *testing.T) {
	tokens := runTokens(nil, peoplesAzure(""))
	if token, err := tokens(t.Context(), "u-alice", "dev.azure.com/contoso/P/r"); err != nil || token != "alice-pat" {
		t.Fatalf("Alice's token = %q, %v", token, err)
	}
	if _, err := tokens(t.Context(), "u-bob", "dev.azure.com/contoso/P/r"); !errors.Is(err, errNoAzureSignIn) {
		t.Fatalf("Bob's job: err = %v, want errNoAzureSignIn", err)
	}
}

// fakeAzureDevOps answers sign-in and repository reads for the tokens it
// knows, by the name each signs in as. A token is for contoso, or for the
// organization its key names first, as in fabrikam/token.
func fakeAzureDevOps(t *testing.T, people map[string]string, repositories ...string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var name string
		for token, person := range people {
			organization := "contoso"
			if before, after, ok := strings.Cut(token, "/"); ok {
				organization, token = before, after
			}
			if r.Header.Get("Authorization") == azdo.Authorization(token) && strings.HasPrefix(strings.ToLower(r.URL.Path), "/"+organization+"/") {
				name = person
			}
		}
		if name == "" {
			w.WriteHeader(http.StatusNonAuthoritativeInfo)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/_apis/connectionData"):
			_ = json.NewEncoder(w).Encode(map[string]any{"authenticatedUser": map[string]any{
				"id":                  "id-" + name,
				"providerDisplayName": name,
				"properties":          map[string]any{"Account": map[string]string{"$type": "System.String", "$value": strings.ReplaceAll(name, " ", ".") + "@Contoso.com"}},
			}})
		case strings.Contains(r.URL.Path, "/_apis/git/repositories/"):
			for _, repository := range repositories {
				if r.URL.Path == repository {
					_ = json.NewEncoder(w).Encode(map[string]string{"id": "r1", "name": "api"})
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"TF401019: The Git repository does not exist"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestAzureDevOpsRepositoriesAreAddedAndRemovedOnTheSettingsPage(t *testing.T) {
	f := newFixture(t)
	fake := fakeAzureDevOps(t, map[string]string{"shared-pat": "Jane Doe"}, "/contoso/My Project/_apis/git/repositories/api")
	f.server.azure = newAzureDevOps(config.AzureDevOps{Organization: "contoso", PAT: "shared-pat", PATEnv: "AZURE_DEVOPS_PAT"}, f.store.UserLogin)
	f.server.azure.forge.Client.BaseURL = fake.URL

	status, setup := f.setup(t, http.MethodPost, "/api/v1/repositories", map[string]string{"repo": "https://dev.azure.com/contoso/My%20Project/_git/api"})
	if status != http.StatusOK || len(setup.Repositories) != 1 || setup.Repositories[0].Repo != "dev.azure.com/contoso/My Project/api" || setup.Repositories[0].Problem != "" {
		t.Fatalf("status = %d, setup = %+v", status, setup)
	}
	if azure := check(setup, "Azure DevOps"); !azure.OK || !strings.Contains(azure.Detail, "Jane Doe") {
		t.Fatalf("Azure DevOps check = %+v", azure)
	}
	for _, repo := range []string{"https://dev.azure.com/contoso/My%20Project/_git/missing", "dev.azure.com/contoso/api"} {
		if status, _ := f.setup(t, http.MethodPost, "/api/v1/repositories", map[string]string{"repo": repo}); status != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400", repo, status)
		}
	}
	// The older address of the organization reaches the same repository.
	if status, setup := f.setup(t, http.MethodPost, "/api/v1/repositories", map[string]string{"repo": "https://contoso.visualstudio.com/DefaultCollection/My%20Project/_git/api"}); status != http.StatusOK || len(setup.Repositories) != 1 {
		t.Fatalf("visualstudio.com address: status = %d, setup = %+v", status, setup)
	}
	if status, setup := f.setup(t, http.MethodDelete, "/api/v1/repositories/dev.azure.com/contoso/My%20Project/api", nil); status != http.StatusOK || len(setup.Repositories) != 0 {
		t.Fatalf("remove: status = %d, setup = %+v", status, setup)
	}
}

func TestAzureDevOpsRepositoriesNeedAzureDevOpsSetUp(t *testing.T) {
	f := newFixture(t)
	if status, _ := f.setup(t, http.MethodPost, "/api/v1/repositories", map[string]string{"repo": "https://dev.azure.com/contoso/P/_git/api"}); status != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", status)
	}
}

func TestTheSetupPageNamesWhoseTokenAzureDevOpsRefused(t *testing.T) {
	fake := fakeAzureDevOps(t, map[string]string{"shared-pat": "Jane Doe"})
	azure := peoplesAzure("shared-pat")
	azure.forge.Client.BaseURL = fake.URL
	got := azure.signInCheck(t.Context(), false)
	if got.OK || !strings.Contains(got.Fix, "Alice") || !strings.Contains(got.Detail, "0 of 1 people's tokens work") {
		t.Fatalf("check = %+v", got)
	}
}

func TestAzureBoardsNeedsItsRepositoriesConnected(t *testing.T) {
	f := newFixture(t)
	f.connectBare("owner/repo")
	boards := func(repository string) *azureDevOps {
		return newAzureDevOps(config.AzureDevOps{Organization: "contoso", PAT: "pat", Boards: &config.AzureBoards{
			Tag: "machinist", AllowedUsers: []string{"a@contoso.com"}, Projects: map[string]string{"Platform": repository}, PollSeconds: 60, MaxJobsPerHour: 10,
		}}, nil)
	}
	if _, err := azureBoardsPollers(t.Context(), f.server.config, f.server.factory, f.server.intake, f.store, boards("owner/elsewhere"), io.Discard); err == nil || !strings.Contains(err.Error(), "owner/elsewhere") {
		t.Fatalf("err = %v, want it to name the repository that is not connected", err)
	}
	pollers, err := azureBoardsPollers(t.Context(), f.server.config, f.server.factory, f.server.intake, f.store, boards("owner/repo"), io.Discard)
	if err != nil || len(pollers) != 1 || pollers[0].Tracker.Name() != "azure-boards" || !pollers[0].Rules.CaseInsensitiveUsers {
		t.Fatalf("pollers = %+v, err = %v", pollers, err)
	}
	if pollers, err := azureBoardsPollers(t.Context(), f.server.config, f.server.factory, f.server.intake, f.store, testAzure(), io.Discard); pollers != nil || err != nil {
		t.Fatalf("with no boards: pollers = %v, err = %v", pollers, err)
	}
}

func TestEachOrganizationsAzureBoardsHasItsOwnPoller(t *testing.T) {
	f := newFixture(t)
	f.connectBare("owner/repo")
	if err := f.store.AddRepository(t.Context(), "dev.azure.com/Fabrikam/Q/s", "test"); err != nil {
		t.Fatal(err)
	}
	boards := func(repository string) *config.AzureBoards {
		return &config.AzureBoards{Tag: "machinist", AllowedUsers: []string{"a@contoso.com"}, Projects: map[string]string{"P": repository}, PollSeconds: 60, MaxJobsPerHour: 10}
	}
	settings := config.AzureDevOps{
		Organization: "contoso", PAT: "pat", Boards: boards("owner/repo"),
		Organizations: map[string]*config.AzureOrganization{
			"Fabrikam":  {PATEnv: "FABRIKAM_PAT", PAT: "fabrikam-pat", Boards: boards("dev.azure.com/Fabrikam/Q/s")},
			"Northwind": {PATEnv: "NORTHWIND_PAT", PAT: "northwind-pat"},
		},
	}
	pollers, err := azureBoardsPollers(t.Context(), f.server.config, f.server.factory, f.server.intake, f.store, newAzureDevOps(settings, nil), io.Discard)
	if err != nil || len(pollers) != 2 {
		t.Fatalf("pollers = %+v, err = %v", pollers, err)
	}
	// Machinist's own organization keeps the name its jobs already have; the
	// other reads its own organization, with its own token.
	home, fabrikam := pollers[0].Tracker.(*sources.AzureBoards), pollers[1].Tracker.(*sources.AzureBoards)
	if home.Name() != "azure-boards" || home.Organization != "contoso" {
		t.Fatalf("home = %s in %s", home.Name(), home.Organization)
	}
	if fabrikam.Name() != "azure-boards:Fabrikam" || fabrikam.Organization != "Fabrikam" || !sources.IsAzureBoards(fabrikam.Name()) {
		t.Fatalf("fabrikam = %s in %s", fabrikam.Name(), fabrikam.Organization)
	}
	if got, _ := fabrikam.Client.Credentials.Authorization(t.Context()); got != azdo.Authorization("fabrikam-pat") {
		t.Fatalf("fabrikam's Boards signs in with %q", got)
	}
	if fmt.Sprint(pollers[1].Rules.Repositories) != "[dev.azure.com/Fabrikam/Q/s]" {
		t.Fatalf("fabrikam routes = %v", pollers[1].Rules.Repositories)
	}

	settings.Organizations["Fabrikam"].Boards = boards("dev.azure.com/Fabrikam/Q/missing")
	if _, err := azureBoardsPollers(t.Context(), f.server.config, f.server.factory, f.server.intake, f.store, newAzureDevOps(settings, nil), io.Discard); err == nil || !strings.Contains(err.Error(), "azure_devops.organizations.Fabrikam.boards") {
		t.Fatalf("err = %v, want it to name Fabrikam's boards", err)
	}
}
