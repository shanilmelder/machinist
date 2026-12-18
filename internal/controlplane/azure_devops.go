package controlplane

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/engine"
	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/ghclient"
	"github.com/owainlewis/machinist/internal/sources"
	"github.com/owainlewis/machinist/internal/tickets"
)

// azureAccessTTL is how long the setup page trusts what it learned about
// reaching Azure DevOps.
const azureAccessTTL = 5 * time.Minute

// azureDevOps is the control plane's connection to Azure DevOps. It is nil
// when azure_devops is off. Changing azure_devops needs a restart.
type azureDevOps struct {
	settings config.AzureDevOps
	// shared is Machinist's own sign-in, or nil when only people's own
	// tokens are set.
	shared azdo.Credentials
	// others are Machinist's own tokens for other organizations, from
	// azure_devops.organizations, by lower-case name; names spell each as
	// config.yaml does.
	others map[string]azdo.Credentials
	names  map[string]string
	// people are the tokens in azure_devops.user_pats, by lower-case login.
	people map[string]azdo.Credentials
	// logins spell each login as config.yaml does, by lower-case login.
	logins map[string]string
	// login returns the GitHub login of a Machinist user.
	login func(ctx context.Context, userID string) (string, error)
	// linked returns the token a member linked on My Account for an
	// organization, or nil when they linked none; nil when linking tokens is
	// off.
	linked func(ctx context.Context, userID, organization string) (azdo.Credentials, error)
	// credentials sign each call in, in the organization it is for, as the
	// job owner in its context if they brought a token, and as Machinist
	// otherwise.
	credentials azdo.Credentials
	forge       *azdo.Forge

	mu     sync.Mutex
	access map[string]azureAccess
	now    func() time.Time
}

type azureAccess struct {
	problem string
	// name is who a sign-in signs in as.
	name string
	at   time.Time
}

// errNoAzureSignIn means no credentials cover a call: its job's owner brought
// no token, and Machinist has none of its own.
var errNoAzureSignIn = errors.New("azure_devops: there is no shared sign-in, and this job's owner has linked no Azure DevOps token on My Account")

// noOrganizationToken means work in an organization other than
// azure_devops.organization has no token to sign in with: its owner linked
// none for it, and azure_devops.organizations gives Machinist none there.
type noOrganizationToken struct{ organization, home string }

func (e noOrganizationToken) Error() string {
	return fmt.Sprintf("azure_devops: no token signs in to %s: this job's owner has linked none for it on My Account, and Machinist has none of its own there (its sign-in is for %s; give it one for %s in azure_devops.organizations)", e.organization, e.home, e.organization)
}

func (e noOrganizationToken) Is(target error) bool { return target == errNoAzureSignIn }

// home reports whether organization is azure_devops.organization, the one
// Machinist's own sign-in and user_pats are for.
func (a *azureDevOps) home(organization string) bool {
	return organization == "" || strings.EqualFold(organization, a.settings.Organization)
}

func newAzureDevOps(settings config.AzureDevOps, login func(ctx context.Context, userID string) (string, error)) *azureDevOps {
	if !settings.Enabled() {
		return nil
	}
	azure := &azureDevOps{
		settings: settings,
		shared:   settings.Credentials(),
		others:   map[string]azdo.Credentials{},
		names:    map[string]string{},
		people:   map[string]azdo.Credentials{},
		logins:   map[string]string{},
		login:    login,
		access:   map[string]azureAccess{},
		now:      time.Now,
	}
	for name := range settings.Organizations {
		if credentials := settings.OrganizationCredentials(name); credentials != nil {
			azure.others[strings.ToLower(name)] = credentials
			azure.names[strings.ToLower(name)] = name
		}
	}
	for login, token := range settings.UserTokens {
		azure.people[strings.ToLower(login)] = azdo.PAT(token)
		azure.logins[strings.ToLower(login)] = login
	}
	azure.credentials = ownerCredentials{azure}
	azure.forge = &azdo.Forge{Client: azdo.New(azure.credentials), MergeStrategy: settings.EffectiveMergeStrategy()}
	return azure
}

// forOwner returns the credentials for work in organization ("" for
// azure_devops.organization) that a job owned by owner (empty for no one)
// does, and whose token they are: a login, "linked" for the token the owner
// linked on My Account, or "" for Machinist's own. A person who brought a
// token uses it alone: the one they linked, else theirs in user_pats. In
// another organization, work no one linked a token for signs in with
// Machinist's token there from azure_devops.organizations, if it has one.
func (a *azureDevOps) forOwner(ctx context.Context, owner, organization string) (azdo.Credentials, string, error) {
	if organization == "" {
		organization = a.settings.Organization
	}
	if owner != "" && a.linked != nil {
		credentials, err := a.linked(ctx, owner, organization)
		if err != nil {
			return nil, "", fmt.Errorf("read the job owner's linked Azure DevOps token for %s: %w", organization, err)
		}
		if credentials != nil {
			return credentials, "linked", nil
		}
	}
	if !a.home(organization) {
		if credentials, ok := a.others[strings.ToLower(organization)]; ok {
			return credentials, "", nil
		}
		return nil, "", noOrganizationToken{organization: organization, home: a.settings.Organization}
	}
	if owner != "" && len(a.people) > 0 && a.login != nil {
		login, err := a.login(ctx, owner)
		if err != nil && !errors.Is(err, tickets.ErrNotFound) {
			return nil, "", fmt.Errorf("look up the job owner's GitHub login: %w", err)
		}
		if credentials, ok := a.people[strings.ToLower(login)]; ok && login != "" {
			return credentials, a.logins[strings.ToLower(login)], nil
		}
	}
	if a.shared == nil {
		return nil, "", errNoAzureSignIn
	}
	return a.shared, "", nil
}

// ownerCredentials sign a call in as the owner of the job in its context.
type ownerCredentials struct{ azure *azureDevOps }

func (o ownerCredentials) Authorization(ctx context.Context) (string, error) {
	credentials, _, err := o.azure.forOwner(ctx, forge.OwnerOf(ctx), azdo.OrganizationOf(ctx))
	if err != nil {
		return "", err
	}
	return credentials.Authorization(ctx)
}

func (o ownerCredentials) RunToken(ctx context.Context) (string, error) {
	credentials, _, err := o.azure.forOwner(ctx, forge.OwnerOf(ctx), azdo.OrganizationOf(ctx))
	if err != nil {
		return "", err
	}
	return credentials.RunToken(ctx)
}

// newForges routes each repository to the host that holds it.
func newForges(client *ghclient.Client, azure *azureDevOps) *forge.Router {
	hosts := map[forge.Provider]forge.Forge{forge.GitHub: ghclient.Forge{Client: client}}
	if azure != nil {
		hosts[forge.AzureDevOps] = azure.forge
	}
	return forge.NewRouter(hosts)
}

// errNoAzureDevOps means a job's repository is on Azure DevOps but the
// control plane is not connected to it.
var errNoAzureDevOps = errors.New("azure_devops: not set up; configure azure_devops in config.yaml")

// runTokens makes each run's token from the host that holds its repository:
// github for GitHub (nil when no GitHub App acts for anyone), azure for Azure
// DevOps.
func runTokens(github engine.TokenMinter, azure *azureDevOps) engine.TokenMinter {
	if azure == nil {
		return github
	}
	return func(ctx context.Context, owner, repository string) (string, error) {
		if forge.ProviderOf(repository) == forge.AzureDevOps {
			repo, err := forge.ParseRepo(repository)
			if err != nil {
				return "", err
			}
			return azure.credentials.RunToken(azdo.ForOrganization(forge.ForOwner(ctx, owner), repo.Owner))
		}
		if github == nil {
			return "", engine.ErrNoGitHubApp
		}
		return github(ctx, owner, repository)
	}
}

// runIdentities finds who each run commits as: github's answer for GitHub
// repositories, and azure_devops.commit_name for Azure DevOps ones. A GitHub
// App's bot account is GitHub's alone.
func runIdentities(github engine.IdentityFinder, azure *azureDevOps) engine.IdentityFinder {
	if azure == nil {
		return github
	}
	return func(ctx context.Context, owner, repository string) (string, string, error) {
		if forge.ProviderOf(repository) == forge.AzureDevOps {
			if azure.settings.CommitName == "" {
				return "", "", engine.ErrNoGitHubApp
			}
			return azure.settings.CommitName, azure.settings.CommitEmail, nil
		}
		if github == nil {
			return "", "", engine.ErrNoGitHubApp
		}
		return github(ctx, owner, repository)
	}
}

// signInCheck is the setup page's Azure DevOps check: Machinist's own
// sign-in, each person's token, and Machinist's token for each other
// organization.
func (a *azureDevOps) signInCheck(ctx context.Context, refresh bool) SetupCheck {
	check := SetupCheck{Name: "Azure DevOps", Required: true, Link: docs + "azure-devops.md"}
	var parts, broken []string
	if a.shared != nil {
		how := "a personal access token"
		if a.settings.ServicePrincipal != nil {
			how = "a service principal"
		}
		name, err := a.signedIn(ctx, "", a.settings.Organization, a.shared, refresh)
		if err != nil {
			check.Detail = "Machinist cannot sign in to Azure DevOps: " + err.Error()
			check.Fix = "Check azure_devops in config.yaml and the secret it names in the environment."
			if a.settings.ServicePrincipal == nil {
				check.Fix = "Replace the personal access token in " + a.settings.PATEnv + "; it may have expired."
			}
			return check
		}
		parts = append(parts, fmt.Sprintf("Signs in to %s as %s, with %s.", a.settings.Organization, name, how))
	} else {
		parts = append(parts, fmt.Sprintf("Signs in to %s only with people's own tokens: jobs by anyone else fail.", a.settings.Organization))
	}
	for _, key := range slices.Sorted(maps.Keys(a.people)) {
		if _, err := a.signedIn(ctx, key, a.settings.Organization, a.people[key], refresh); err != nil {
			broken = append(broken, a.logins[key])
		}
	}
	if len(a.people) > 0 {
		parts = append(parts, fmt.Sprintf("%d of %d people's tokens work.", len(a.people)-len(broken), len(a.people)))
	}
	var refused []string
	for _, key := range slices.Sorted(maps.Keys(a.others)) {
		name, err := a.signedIn(ctx, "org:"+key, a.names[key], a.others[key], refresh)
		if err != nil {
			refused = append(refused, a.names[key])
			continue
		}
		parts = append(parts, fmt.Sprintf("Signs in to %s as %s.", a.names[key], name))
	}
	check.Detail = strings.Join(parts, " ")
	if len(refused) > 0 {
		variables := make([]string, 0, len(refused))
		for _, name := range refused {
			variables = append(variables, a.settings.Organizations[name].PATEnv)
		}
		check.Fix = "Azure DevOps refused Machinist's token for " + strings.Join(refused, ", ") + " in azure_devops.organizations: it may have expired. Replace it in " + strings.Join(variables, ", ") + "."
		return check
	}
	if len(broken) > 0 {
		check.Fix = "Azure DevOps refused the tokens of " + strings.Join(broken, ", ") + " in azure_devops.user_pats: they may have expired. Each person makes a new one, and it goes in the variable their entry names."
		return check
	}
	check.OK = true
	return check
}

// forget drops every answer kept about who can reach what, as when a member
// links or unlinks a token.
func (a *azureDevOps) forget() {
	a.mu.Lock()
	clear(a.access)
	a.mu.Unlock()
}

// signedIn reads who credentials sign in to organization as, keeping the
// answer a few minutes.
func (a *azureDevOps) signedIn(ctx context.Context, key, organization string, credentials azdo.Credentials, refresh bool) (string, error) {
	cacheKey := "signin:" + key
	a.mu.Lock()
	cached, ok := a.access[cacheKey]
	a.mu.Unlock()
	if ok && !refresh && a.now().Sub(cached.at) < azureAccessTTL {
		if cached.problem != "" {
			return "", errors.New(cached.problem)
		}
		return cached.name, nil
	}
	client := azdo.New(credentials)
	client.BaseURL = a.forge.Client.BaseURL
	name, err := client.SignedIn(ctx, organization)
	entry := azureAccess{name: name, at: a.now()}
	if err != nil {
		entry.problem = err.Error()
	}
	a.mu.Lock()
	a.access[cacheKey] = entry
	a.mu.Unlock()
	return name, err
}

// problem says why Machinist cannot reach an Azure DevOps repository, or ""
// when it can, signing in as the owner in ctx, if any. Answers are kept for a
// few minutes unless refresh is set.
func (a *azureDevOps) problem(ctx context.Context, repository string, refresh bool) string {
	key := strings.ToLower(forge.OwnerOf(ctx) + "\x00" + repository)
	a.mu.Lock()
	cached, ok := a.access[key]
	a.mu.Unlock()
	if ok && !refresh && a.now().Sub(cached.at) < azureAccessTTL {
		return cached.problem
	}
	found := ""
	repo, err := forge.ParseRepo(repository)
	if err == nil {
		_, err = a.forge.Client.Repository(ctx, repo)
	}
	if errors.Is(err, errNoAzureSignIn) {
		// No one to ask: each job signs in as its owner.
		return ""
	}
	if err != nil {
		found = "Machinist cannot reach this repository: " + err.Error()
	}
	a.mu.Lock()
	a.access[key] = azureAccess{problem: found, at: a.now()}
	a.mu.Unlock()
	return found
}

// azureBoardsPollers builds a poller for each organization's Azure Boards:
// azure_devops.boards, then each in azure_devops.organizations, each reading
// with Machinist's own token there. Each repository they map work to must be
// connected.
func azureBoardsPollers(ctx context.Context, machinistConfig config.Config, loaded *factory.Factory, intake *sources.Intake, store *tickets.Store, azure *azureDevOps, log io.Writer) ([]*sources.Poller, error) {
	if azure == nil {
		return nil, nil
	}
	all := azure.settings.AllBoards()
	if len(all) == 0 {
		return nil, nil
	}
	connected, err := intake.Connected(ctx)
	if err != nil {
		return nil, fmt.Errorf("list connected repositories: %w", err)
	}
	var pollers []*sources.Poller
	for _, organization := range all {
		poller, err := azureBoardsPoller(machinistConfig, loaded, intake, store, azure, organization, connected, log)
		if err != nil {
			return nil, err
		}
		pollers = append(pollers, poller)
	}
	return pollers, nil
}

// azureBoardsPoller builds the poller for one organization's Azure Boards.
func azureBoardsPoller(machinistConfig config.Config, loaded *factory.Factory, intake *sources.Intake, store *tickets.Store, azure *azureDevOps, organization config.OrganizationBoards, connected []string, log io.Writer) (*sources.Poller, error) {
	field, source := "azure_devops.boards", sources.AzureBoardsName
	if !organization.Home {
		field, source = "azure_devops.organizations."+organization.Organization+".boards", sources.AzureBoardsSource(organization.Organization)
	}
	boards := organization.Boards
	if boards.Pipeline != "" {
		preset, ok := loaded.Preset(boards.Pipeline)
		if !ok {
			return nil, fmt.Errorf("%s.pipeline %q is not in the factory", field, boards.Pipeline)
		}
		if required := preset.RequiredInputs(); len(required) > 0 {
			return nil, fmt.Errorf("%s.pipeline %q declares required inputs (%s) and cannot be used with Azure Boards", field, boards.Pipeline, strings.Join(required, ", "))
		}
	}
	routes := sources.BoardsRoutes{Projects: boards.Projects, AreaPaths: boards.AreaPaths}
	for _, repository := range routes.Repositories() {
		if !slices.ContainsFunc(connected, func(listed string) bool { return strings.EqualFold(listed, repository) }) {
			return nil, fmt.Errorf("%s: %s is not a connected repository; add it to github.repositories or azure_devops.repositories, or on Settings → Repositories", field, repository)
		}
	}
	credentials := azure.shared
	if !organization.Home {
		credentials = azure.others[strings.ToLower(organization.Organization)]
	}
	if credentials == nil {
		return nil, fmt.Errorf("%s: Machinist reads Azure Boards with its own token for %s, and has none", field, organization.Organization)
	}
	client := azdo.New(credentials)
	client.BaseURL = azure.forge.Client.BaseURL
	return &sources.Poller{
		Tracker: &sources.AzureBoards{
			Client:        client,
			Organization:  organization.Organization,
			Projects:      boards.WatchedProjects(),
			Routes:        routes,
			Tag:           boards.Tag,
			InProgressTag: boards.InProgressTag,
			Source:        map[bool]string{true: "", false: source}[organization.Home],
			People:        store,
		},
		Rules: sources.TrackerRules{
			AllowedUsers:         boards.AllowedUsers,
			CaseInsensitiveUsers: true,
			Preset:               boards.Pipeline,
			Repositories:         routes.Repositories(),
		},
		Intake:         intake,
		Store:          store,
		Interval:       boards.PollInterval(),
		MaxJobsPerHour: boards.MaxJobsPerHour,
		PublicURL:      machinistConfig.Server.PublicURL,
		Log:            log,
	}, nil
}
