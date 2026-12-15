package config

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/forge"
)

// DefaultAzureDevOpsPATEnv holds an Azure DevOps personal access token when
// azure_devops.pat_env is not set.
const DefaultAzureDevOpsPATEnv = "AZURE_DEVOPS_PAT"

// AzureDevOps connects Machinist to Azure Repos on dev.azure.com. It is off
// until it lists a repository. Machinist signs in with exactly one of a
// personal access token or an Entra ID service principal; the secret itself
// is read from the environment and never goes in the configuration.
type AzureDevOps struct {
	// Organization is the dev.azure.com organization, as in
	// https://dev.azure.com/<organization>.
	Organization string `yaml:"organization"`
	// Repositories are written project/repository, or in full as
	// dev.azure.com/organization/project/repository. Load writes each in full.
	Repositories []string `yaml:"repositories"`
	// PATEnv names the environment variable that holds a personal access
	// token with Code (read and write) scope.
	PATEnv string `yaml:"pat_env"`
	// ServicePrincipal signs in as an Entra ID app registration.
	ServicePrincipal *AzureServicePrincipal `yaml:"service_principal"`
	// MergeStrategy completes pull requests: squash (the default),
	// noFastForward, rebase or rebaseMerge.
	MergeStrategy string `yaml:"merge_strategy"`
	// CommitName and CommitEmail are who runs on Azure DevOps commit as. They
	// are set together; without them, runs commit as github.handle.
	CommitName  string `yaml:"commit_name"`
	CommitEmail string `yaml:"commit_email"`
	// OwnTokensOnly means Machinist has no Azure DevOps sign-in of its own:
	// each job signs in with its owner's token, linked on My Account or in
	// user_pats, and a job no one with a token owns fails.
	OwnTokensOnly bool `yaml:"own_tokens_only"`
	// UserPATs are personal access tokens people bring for their own jobs:
	// the environment variable holding each, by the GitHub login they sign in
	// to Machinist with. Their jobs use their token alone.
	UserPATs map[string]string `yaml:"user_pats"`
	// Boards starts jobs from Azure Boards work items.
	Boards *AzureBoards `yaml:"boards"`
	// Organizations are other organizations Machinist has a token of its own
	// for, by name: work there that no one's own token covers signs in with
	// it. Without one, work in another organization signs in only with its
	// owner's token.
	Organizations map[string]*AzureOrganization `yaml:"organizations"`

	// PAT is the token read from PATEnv. It is empty when Machinist has no
	// shared sign-in, only people's own tokens.
	PAT string `yaml:"-"`
	// UserTokens are the tokens read for UserPATs, by the login as written.
	UserTokens map[string]string `yaml:"-"`
}

// AzureBoards starts a job for each work item an allowed person tags for
// Machinist, in the repository its area path or project maps to.
type AzureBoards struct {
	// Tag hands a work item to Machinist. Defaults to machinist.
	Tag string `yaml:"tag"`
	// AllowedUsers may hand work to Machinist, by the email they sign in to
	// Azure DevOps with.
	AllowedUsers []string `yaml:"allowed_users"`
	// Projects map a project to a repository.
	Projects map[string]string `yaml:"projects"`
	// AreaPaths map an area path, and every area under it, to a repository.
	// The deepest one that holds a work item wins over its project.
	AreaPaths map[string]string `yaml:"area_paths"`
	// InProgressTag, when set, is on a work item while its job runs.
	InProgressTag string `yaml:"in_progress_tag"`
	// Pipeline is the pipeline Boards jobs run. Defaults to
	// server.default_pipeline.
	Pipeline string `yaml:"pipeline"`
	// PollSeconds is how often Machinist reads Azure Boards. Defaults to 60.
	PollSeconds int `yaml:"poll_seconds"`
	// MaxJobsPerHour caps the jobs Boards starts in any hour. Defaults to 10.
	MaxJobsPerHour int `yaml:"max_jobs_per_hour"`
}

// DefaultBoardsTag hands a work item to Machinist when boards.tag is not set.
const DefaultBoardsTag = "machinist"

// PollInterval is how often Machinist reads Azure Boards.
func (b AzureBoards) PollInterval() time.Duration { return time.Duration(b.PollSeconds) * time.Second }

// WatchedProjects are the projects whose work items Machinist reads: each
// mapped project and the project of each mapped area path.
func (b AzureBoards) WatchedProjects() []string {
	var projects []string
	add := func(project string) {
		if project != "" && !slices.ContainsFunc(projects, func(seen string) bool { return strings.EqualFold(seen, project) }) {
			projects = append(projects, project)
		}
	}
	for _, project := range slices.Sorted(maps.Keys(b.Projects)) {
		add(project)
	}
	for _, area := range slices.Sorted(maps.Keys(b.AreaPaths)) {
		project, _, _ := strings.Cut(strings.Trim(area, `\`), `\`)
		add(project)
	}
	return projects
}

// AzureOrganization is Machinist's own sign-in to another Azure DevOps
// organization: a personal access token, made by an account in it.
type AzureOrganization struct {
	// PATEnv names the environment variable that holds the token.
	PATEnv string `yaml:"pat_env"`
	// Boards starts jobs from the organization's Azure Boards work items,
	// read with the token.
	Boards *AzureBoards `yaml:"boards"`

	// PAT is the token read from PATEnv.
	PAT string `yaml:"-"`
}

// OrganizationCredentials signs Machinist in for itself to organization:
// its own sign-in for azure_devops.organization, the token in
// azure_devops.organizations for another, or nil when it has none there.
func (a AzureDevOps) OrganizationCredentials(organization string) azdo.Credentials {
	if organization == "" || strings.EqualFold(organization, a.Organization) {
		return a.Credentials()
	}
	for name, other := range a.Organizations {
		if strings.EqualFold(name, organization) && other != nil && other.PAT != "" {
			return azdo.PAT(other.PAT)
		}
	}
	return nil
}

// readOrganizations reads Machinist's token for each other organization.
func (azure *AzureDevOps) readOrganizations(getenv func(string) string) error {
	seen := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(azure.Organizations)) {
		field := "azure_devops.organizations." + name
		if !azureOrganization.MatchString(name) {
			return fmt.Errorf("%s: %q is not an Azure DevOps organization name", field, name)
		}
		if strings.EqualFold(name, azure.Organization) {
			return fmt.Errorf("%s: that is azure_devops.organization, whose sign-in is pat_env or service_principal", field)
		}
		if other, ok := seen[strings.ToLower(name)]; ok {
			return fmt.Errorf("azure_devops.organizations lists %s and %s, which are the same organization", other, name)
		}
		seen[strings.ToLower(name)] = name
		organization := azure.Organizations[name]
		if organization == nil {
			return fmt.Errorf("%s: set pat_env to the environment variable that holds Machinist's token for %s", field, name)
		}
		organization.PATEnv = strings.TrimSpace(organization.PATEnv)
		if !envName.MatchString(organization.PATEnv) {
			return fmt.Errorf("%s.pat_env: name the environment variable that holds Machinist's token for %s", field, name)
		}
		organization.PAT = strings.TrimSpace(getenv(organization.PATEnv))
		if organization.PAT == "" {
			return fmt.Errorf("%s: set %s in the environment to a personal access token made in %s", field, organization.PATEnv, name)
		}
		if organization.Boards != nil {
			boards, err := applyBoardsDefaults(*organization.Boards, name, field+".boards")
			if err != nil {
				return err
			}
			organization.Boards = &boards
		}
	}
	return nil
}

// OrganizationBoards is an organization's Azure Boards: where it is read from,
// and with what.
type OrganizationBoards struct {
	// Organization is the organization, as config.yaml spells it.
	Organization string
	// Home is whether it is azure_devops.organization.
	Home   bool
	Boards AzureBoards
}

// AllBoards lists each organization's Azure Boards: azure_devops.boards for
// azure_devops.organization first, then the others' by name.
func (a AzureDevOps) AllBoards() []OrganizationBoards {
	var all []OrganizationBoards
	if a.Boards != nil {
		all = append(all, OrganizationBoards{Organization: a.Organization, Home: true, Boards: *a.Boards})
	}
	for _, name := range slices.Sorted(maps.Keys(a.Organizations)) {
		if other := a.Organizations[name]; other != nil && other.Boards != nil {
			all = append(all, OrganizationBoards{Organization: name, Boards: *other.Boards})
		}
	}
	return all
}

// AzureServicePrincipal is an Entra ID app registration with a client secret.
type AzureServicePrincipal struct {
	TenantID        string `yaml:"tenant_id"`
	ClientID        string `yaml:"client_id"`
	ClientSecretEnv string `yaml:"client_secret_env"`

	// ClientSecret is the secret read from ClientSecretEnv.
	ClientSecret string `yaml:"-"`
}

// Enabled reports whether Machinist is connected to an Azure DevOps
// organization.
func (a AzureDevOps) Enabled() bool { return a.Organization != "" }

// HasSharedSignIn reports whether Machinist signs in to Azure DevOps for
// itself, for work no one's own token covers.
func (a AzureDevOps) HasSharedSignIn() bool { return a.ServicePrincipal != nil || a.PAT != "" }

// EffectiveMergeStrategy is the strategy pull requests complete with.
func (a AzureDevOps) EffectiveMergeStrategy() string {
	if a.MergeStrategy == "" {
		return azdo.MergeSquash
	}
	return a.MergeStrategy
}

// Credentials signs Machinist in to Azure DevOps for itself. It is nil when
// only people's own tokens are set.
func (a AzureDevOps) Credentials() azdo.Credentials {
	if !a.HasSharedSignIn() {
		return nil
	}
	if a.ServicePrincipal != nil {
		return &azdo.ServicePrincipal{
			TenantID:     a.ServicePrincipal.TenantID,
			ClientID:     a.ServicePrincipal.ClientID,
			ClientSecret: a.ServicePrincipal.ClientSecret,
		}
	}
	return azdo.PAT(a.PAT)
}

var (
	azureOrganization = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,48}[A-Za-z0-9])?$`)
	entraID           = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)
	envName           = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func applyAzureDevOpsDefaults(azure AzureDevOps, getenv func(string) string) (AzureDevOps, error) {
	azure.Organization = strings.TrimSpace(azure.Organization)
	if !azure.Enabled() {
		if len(azure.Repositories) > 0 || azure.PATEnv != "" || azure.ServicePrincipal != nil || len(azure.UserPATs) > 0 || azure.Boards != nil || len(azure.Organizations) > 0 {
			return azure, errors.New("azure_devops: set azure_devops.organization")
		}
		return azure, nil
	}
	if !azureOrganization.MatchString(azure.Organization) {
		return azure, fmt.Errorf("azure_devops.organization: %q is not an Azure DevOps organization name", azure.Organization)
	}
	repositories := make([]string, 0, len(azure.Repositories))
	for _, listed := range azure.Repositories {
		name, err := AzureRepository(azure.Organization, listed)
		if err != nil {
			return azure, fmt.Errorf("azure_devops.repositories: %w", err)
		}
		if slices.ContainsFunc(repositories, func(seen string) bool { return strings.EqualFold(seen, name) }) {
			return azure, fmt.Errorf("azure_devops.repositories lists %s twice", name)
		}
		repositories = append(repositories, name)
	}
	azure.Repositories = repositories
	if azure.MergeStrategy != "" && !slices.Contains(azdo.MergeStrategies, azure.MergeStrategy) {
		return azure, fmt.Errorf("azure_devops.merge_strategy: %q is not one of %s", azure.MergeStrategy, strings.Join(azdo.MergeStrategies, ", "))
	}
	azure.CommitName, azure.CommitEmail = strings.TrimSpace(azure.CommitName), strings.TrimSpace(azure.CommitEmail)
	if (azure.CommitName == "") != (azure.CommitEmail == "") {
		return azure, errors.New("azure_devops: set commit_name and commit_email together")
	}
	if azure.CommitEmail != "" && (!strings.Contains(azure.CommitEmail, "@") || strings.ContainsAny(azure.CommitEmail+azure.CommitName, "<>\r\n")) {
		return azure, fmt.Errorf("azure_devops.commit_email: %q is not an email address", azure.CommitEmail)
	}
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	if err := azure.readUserPATs(getenv); err != nil {
		return azure, err
	}
	if err := azure.readSharedSignIn(getenv); err != nil {
		return azure, err
	}
	if err := azure.readOrganizations(getenv); err != nil {
		return azure, err
	}
	if azure.Boards != nil {
		boards, err := applyBoardsDefaults(*azure.Boards, azure.Organization, "azure_devops.boards")
		if err != nil {
			return azure, err
		}
		azure.Boards = &boards
	}
	return azure, nil
}

// readSharedSignIn reads Machinist's own sign-in: a service principal, or a
// personal access token. People who bring their own tokens may leave it out,
// unless pat_env names a variable, which must then be set.
func (azure *AzureDevOps) readSharedSignIn(getenv func(string) string) error {
	if azure.ServicePrincipal != nil && azure.PATEnv != "" {
		return errors.New("azure_devops: set pat_env or service_principal, not both")
	}
	if principal := azure.ServicePrincipal; principal != nil {
		principal.TenantID, principal.ClientID = strings.TrimSpace(principal.TenantID), strings.TrimSpace(principal.ClientID)
		if !entraID.MatchString(principal.TenantID) {
			return errors.New("azure_devops.service_principal.tenant_id must be the Entra ID tenant's ID, a GUID")
		}
		if !entraID.MatchString(principal.ClientID) {
			return errors.New("azure_devops.service_principal.client_id must be the app registration's client ID, a GUID")
		}
		if !envName.MatchString(principal.ClientSecretEnv) {
			return errors.New("azure_devops.service_principal.client_secret_env must name the environment variable that holds the client secret")
		}
		principal.ClientSecret = strings.TrimSpace(getenv(principal.ClientSecretEnv))
		if principal.ClientSecret == "" {
			return fmt.Errorf("azure_devops.service_principal: set %s in the environment", principal.ClientSecretEnv)
		}
		return nil
	}
	named := azure.PATEnv != ""
	if !named {
		azure.PATEnv = DefaultAzureDevOpsPATEnv
	}
	if !envName.MatchString(azure.PATEnv) {
		return fmt.Errorf("azure_devops.pat_env: %q is not an environment variable name", azure.PATEnv)
	}
	azure.PAT = strings.TrimSpace(getenv(azure.PATEnv))
	if azure.OwnTokensOnly {
		if named {
			return errors.New("azure_devops: own_tokens_only means Machinist has no token of its own; remove pat_env")
		}
		azure.PAT = ""
	}
	if azure.PAT == "" && (named || (len(azure.UserTokens) == 0 && !azure.OwnTokensOnly)) {
		return fmt.Errorf("azure_devops: set %s in the environment to a personal access token, configure azure_devops.service_principal, or set own_tokens_only for each person to link their own token", azure.PATEnv)
	}
	if azure.PAT == "" && azure.Boards != nil {
		return fmt.Errorf("azure_devops.boards: Machinist reads Azure Boards as itself; set %s in the environment, or configure azure_devops.service_principal", azure.PATEnv)
	}
	return nil
}

// readUserPATs reads each person's own token.
func (azure *AzureDevOps) readUserPATs(getenv func(string) string) error {
	if len(azure.UserPATs) == 0 {
		return nil
	}
	azure.UserTokens = make(map[string]string, len(azure.UserPATs))
	seen := map[string]string{}
	for _, login := range slices.Sorted(maps.Keys(azure.UserPATs)) {
		field := "azure_devops.user_pats." + login
		if !githubLogin.MatchString(login) {
			return fmt.Errorf("%s: %q is not a GitHub login", field, login)
		}
		if other, ok := seen[strings.ToLower(login)]; ok {
			return fmt.Errorf("azure_devops.user_pats lists %s and %s, which are the same GitHub login", other, login)
		}
		seen[strings.ToLower(login)] = login
		variable := strings.TrimSpace(azure.UserPATs[login])
		if !envName.MatchString(variable) {
			return fmt.Errorf("%s: name the environment variable that holds %s's personal access token", field, login)
		}
		token := strings.TrimSpace(getenv(variable))
		if token == "" {
			return fmt.Errorf("%s: set %s in the environment to %s's personal access token", field, variable, login)
		}
		azure.UserTokens[login] = token
	}
	return nil
}

// applyBoardsDefaults checks the Azure Boards of organization, set at field.
func applyBoardsDefaults(boards AzureBoards, organization, field string) (AzureBoards, error) {
	boards.Tag = strings.TrimSpace(boards.Tag)
	if boards.Tag == "" {
		boards.Tag = DefaultBoardsTag
	}
	boards.InProgressTag = strings.TrimSpace(boards.InProgressTag)
	for _, tag := range []string{boards.Tag, boards.InProgressTag} {
		if strings.ContainsAny(tag, ";,") {
			return boards, fmt.Errorf("%s: tag %q may not hold ; or ,", field, tag)
		}
	}
	if boards.InProgressTag != "" && strings.EqualFold(boards.InProgressTag, boards.Tag) {
		return boards, fmt.Errorf("%s: in_progress_tag must differ from tag", field)
	}
	if len(boards.AllowedUsers) == 0 {
		return boards, fmt.Errorf("%s.allowed_users: list who may hand work to Machinist, by the email they sign in to Azure DevOps with", field)
	}
	for i, user := range boards.AllowedUsers {
		boards.AllowedUsers[i] = strings.TrimSpace(user)
		if boards.AllowedUsers[i] == "" {
			return boards, fmt.Errorf("%s.allowed_users: an entry is empty", field)
		}
	}
	if len(boards.Projects) == 0 && len(boards.AreaPaths) == 0 {
		return boards, fmt.Errorf("%s: map at least one project or area path to a repository", field)
	}
	var err error
	if boards.Projects, err = boardsRoutes(field, "projects", boards.Projects, organization, false); err != nil {
		return boards, err
	}
	if boards.AreaPaths, err = boardsRoutes(field, "area_paths", boards.AreaPaths, organization, true); err != nil {
		return boards, err
	}
	boards.Pipeline = strings.TrimSpace(boards.Pipeline)
	if boards.PollSeconds == 0 {
		boards.PollSeconds = 60
	}
	if boards.PollSeconds < 10 {
		return boards, fmt.Errorf("%s.poll_seconds must be at least 10", field)
	}
	if boards.MaxJobsPerHour == 0 {
		boards.MaxJobsPerHour = 10
	}
	if boards.MaxJobsPerHour < 0 {
		return boards, fmt.Errorf("%s.max_jobs_per_hour must not be negative", field)
	}
	return boards, nil
}

// boardsRoutes checks a Boards mapping and writes each repository as
// Machinist names it.
func boardsRoutes(field, key string, routes map[string]string, organization string, areas bool) (map[string]string, error) {
	written := make(map[string]string, len(routes))
	for _, name := range slices.Sorted(maps.Keys(routes)) {
		trimmed := strings.TrimSpace(name)
		if areas {
			trimmed = strings.Trim(trimmed, `\`)
		}
		if trimmed == "" || strings.ContainsAny(trimmed, "/'") {
			return nil, fmt.Errorf("%s.%s: %q is not a %s", field, key, name, map[bool]string{false: "project name", true: `area path like Project\Team`}[areas])
		}
		repository, err := RoutedRepository(organization, routes[name])
		if err != nil {
			return nil, fmt.Errorf("%s.%s.%s: %w", field, key, name, err)
		}
		written[trimmed] = repository
	}
	return written, nil
}

// ValidAzureOrganization reports whether name is an Azure DevOps
// organization name.
func ValidAzureOrganization(name string) bool { return azureOrganization.MatchString(name) }

// RoutedRepository writes a repository a tracker maps work to: owner/name on
// GitHub, or an Azure DevOps one in full. One in organization is written its
// way; one in another organization, whose work signs in with its owner's own
// token, as given.
func RoutedRepository(organization, listed string) (string, error) {
	listed = strings.TrimSpace(listed)
	repo, err := forge.ParseRepo(listed)
	if err != nil {
		return "", fmt.Errorf("%q is not a repository: write owner/name for GitHub, or dev.azure.com/%s/project/repository", listed, organization)
	}
	if repo.Provider == forge.AzureDevOps && strings.EqualFold(repo.Owner, organization) {
		repo.Owner = organization
	}
	return repo.String(), nil
}

// AzureRepository writes an Azure DevOps repository in full. It takes
// project/repository, in organization, or the full name or clone address of
// one in any organization; organization is written its way.
func AzureRepository(organization, listed string) (string, error) {
	listed = strings.TrimSpace(listed)
	full := listed
	if forge.ProviderOf(listed) != forge.AzureDevOps && !strings.HasPrefix(strings.ToLower(listed), "https://") {
		full = "dev.azure.com/" + organization + "/" + listed
	}
	repo, err := forge.ParseRepo(full)
	if err != nil {
		return "", fmt.Errorf("%q: write it as project/repository: %w", listed, err)
	}
	if repo.Provider != forge.AzureDevOps {
		return "", fmt.Errorf("%q is not an Azure DevOps repository", listed)
	}
	if strings.EqualFold(repo.Owner, organization) {
		repo.Owner = organization
	}
	return repo.String(), nil
}
