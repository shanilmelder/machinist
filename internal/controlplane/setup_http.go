package controlplane

import (
	"context"
	"errors"
	"fmt"
	"github.com/owainlewis/machinist/internal/engine"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/githubapp"
	"github.com/owainlewis/machinist/internal/tickets"
)

// githubApp is what the setup page asks of the GitHub App.
type githubApp interface {
	Identity(ctx context.Context) (githubapp.Identity, error)
	Installed(ctx context.Context, repository string) error
}

// repositoryName is owner/name, as GitHub allows them.
var repositoryName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}/[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)

// docs is where the setup page sends people to read more.
const docs = "https://github.com/owainlewis/machinist/blob/main/docs/"

// runnerWindow is how recently a runner must have made contact to count as
// online. Runners poll every few seconds and send a heartbeat every 30. A
// runner that shuts down cleanly says so, and is offline at once.
const runnerWindow = engine.RunnerWindow

// SetupCheck is one line of the setup checklist.
type SetupCheck struct {
	Name     string `json:"name"`
	OK       bool   `json:"ok"`
	Required bool   `json:"required"`
	// Warning marks an optional check that warns about a problem, such as
	// out-of-date factory files, rather than an optional feature that is off.
	Warning bool   `json:"warning,omitempty"`
	Detail  string `json:"detail"`
	// Fix says what to do when the check fails.
	Fix string `json:"fix,omitempty"`
	// Link is a page that helps, such as the app's install page.
	Link string `json:"link,omitempty"`
}

// RepositoryView is one repository Machinist works on.
type RepositoryView struct {
	Repo string `json:"repo"`
	// Source is config when the repository is listed in config.yaml, and app
	// when someone added it in the web app. Only app ones can be removed here.
	Source  string `json:"source"`
	AddedBy string `json:"added_by,omitempty"`
	// Problem says why the GitHub App cannot reach the repository, if it can't.
	Problem string `json:"problem,omitempty"`
}

// Setup is the setup page: the checklist and the connected repositories.
type Setup struct {
	Ready        bool             `json:"ready"`
	Checks       []SetupCheck     `json:"checks"`
	Repositories []RepositoryView `json:"repositories"`
	InstallURL   string           `json:"install_url,omitempty"`
}

// hasGitHubToken reports whether the control plane process has a fallback
// GitHub token (GH_TOKEN or GITHUB_TOKEN) in its environment.
func hasGitHubToken() bool {
	return strings.TrimSpace(os.Getenv(config.GitHubTokenEnv)) != "" || strings.TrimSpace(os.Getenv("GITHUB_TOKEN")) != ""
}

func (s *Server) setup(ctx context.Context, refresh bool) (Setup, error) {
	st := s.state()
	setup := Setup{Checks: []SetupCheck{}}
	github := SetupCheck{Name: "GitHub", Required: true}
	switch {
	case st.app == nil && !hasGitHubToken():
		github.OK = false
		github.Detail = "Neither a GitHub App nor GH_TOKEN is configured."
		github.Fix = "Configure github.app in config.yaml, or set GH_TOKEN in the control plane and runner environments."
		github.Link = docs + "github-app.md"
	case st.app == nil:
		github.OK = true
		github.Detail = "No GitHub App is set, so runs use GH_TOKEN."
		github.Fix = "Set up a GitHub App so each run gets a short-lived token and commits as the app."
		github.Link = docs + "github-app.md"
	default:
		if identity, err := s.appIdentity(ctx, st.app, refresh); err != nil {
			github.Detail = "Machinist cannot reach the GitHub App: " + err.Error()
			github.Fix = "Check github.app.id and the private key file in config.yaml."
		} else {
			github.OK = true
			github.Detail = "Connected as " + identity.Name + "."
			setup.InstallURL = identity.InstallURL()
		}
	}
	setup.Checks = append(setup.Checks, github)
	if s.azure != nil {
		setup.Checks = append(setup.Checks, s.azure.signInCheck(ctx, refresh))
	}

	runners, _, err := s.store.Fleet(ctx)
	if err != nil {
		return setup, err
	}
	online := []string{}
	for _, runner := range runners {
		if s.runnerOnline(runner) {
			online = append(online, runner.Name)
		}
	}
	runnerCheck := SetupCheck{Name: "Runner", Required: true, OK: len(online) > 0}
	switch {
	case len(online) > 0:
		runnerCheck.Detail = fmt.Sprintf("%s online.", strings.Join(online, ", "))
	case len(runners) > 0:
		runnerCheck.Detail = "No runner is online: each has stopped or made no contact in the last 90 seconds."
		runnerCheck.Fix = "Start one with machinist runner start, and check it with machinist runner check --repo <owner/name>."
	default:
		runnerCheck.Detail = "No runner has connected yet."
		runnerCheck.Fix = "Start one with machinist runner start, and check it with machinist runner check --repo <owner/name>."
	}
	setup.Checks = append(setup.Checks, runnerCheck)
	if check, ok := s.harnessCheck(st.factory, runners); ok {
		setup.Checks = append(setup.Checks, check)
	}

	setup.Repositories, err = s.repositories(ctx, refresh)
	if err != nil {
		return setup, err
	}
	repositories := SetupCheck{Name: "Repositories", Required: true, OK: len(setup.Repositories) > 0}
	broken := 0
	for _, repository := range setup.Repositories {
		if repository.Problem != "" {
			broken++
		}
	}
	switch {
	case len(setup.Repositories) == 0:
		repositories.Detail = "No repository is connected yet."
		repositories.Fix = "Add one on the Repositories page."
	case broken > 0:
		repositories.OK = false
		repositories.Detail = fmt.Sprintf("The GitHub App cannot reach %d of %d repositories.", broken, len(setup.Repositories))
		repositories.Fix = "Install the app on them."
		repositories.Link = setup.InstallURL
	default:
		repositories.Detail = fmt.Sprintf("%d connected.", len(setup.Repositories))
	}
	setup.Checks = append(setup.Checks, repositories)

	// Every job belongs to a project, so nothing can start without one.
	projectList, err := s.store.Projects(ctx)
	if err != nil {
		return setup, err
	}
	projects := SetupCheck{Name: "Projects", Required: true, OK: len(projectList) > 0}
	if projects.OK {
		projects.Detail = "1 project."
		if len(projectList) > 1 {
			projects.Detail = fmt.Sprintf("%d projects.", len(projectList))
		}
	} else {
		projects.Detail = "No project yet. Every job belongs to one."
		projects.Fix = "Create one on the dashboard, for a connected repository."
	}
	setup.Checks = append(setup.Checks, projects)

	linear := SetupCheck{Name: "Linear", OK: st.linear != nil}
	if st.linear != nil {
		linear.Detail = "On. Issues assigned to the Machinist app start jobs."
	} else {
		linear.Detail = "Off. This is optional."
		linear.Fix = "Set linear.projects or linear.teams in config.yaml, and the Linear app's LINEAR_CLIENT_ID and LINEAR_CLIENT_SECRET, to start jobs from Linear."
		linear.Link = docs + "linear.md#set-it-up"
	}
	setup.Checks = append(setup.Checks, linear)

	ghIssues := SetupCheck{Name: "GitHub Issues", OK: st.githubIssues != nil}
	if st.githubIssues != nil {
		label := st.config.GitHubIssues.EffectiveLabel()
		watched, err := s.watchedGitHubIssueRepos(ctx, st.config)
		if err != nil {
			return setup, err
		}
		repoWord := "repositories"
		if len(watched) == 1 {
			repoWord = "repository"
		}
		ghIssues.Detail = fmt.Sprintf("On. Open issues labeled %q in %d watched %s start jobs.", label, len(watched), repoWord)
		if len(watched) == 0 {
			ghIssues.OK = false
			ghIssues.Detail = "On, but no GitHub repository it may watch is connected."
			ghIssues.Fix = "Add one on the Repositories page."
		}
		var missing []string
		for _, name := range st.config.GitHubIssues.Repositories {
			if !slices.ContainsFunc(watched, func(repository string) bool { return strings.EqualFold(repository, name) }) {
				missing = append(missing, name)
			}
		}
		switch len(missing) {
		case 0:
		case 1:
			ghIssues.Detail += fmt.Sprintf(" github_issues.repositories names %s, which is not connected.", missing[0])
		default:
			ghIssues.Detail += fmt.Sprintf(" github_issues.repositories names %s, which are not connected.", strings.Join(missing, ", "))
		}
	} else {
		ghIssues.Detail = "Off. This is optional."
		ghIssues.Fix = "Add a github_issues section to config.yaml with allowed_users to start jobs from labeled GitHub issues."
		ghIssues.Link = docs + "github-issues.md#set-it-up"
	}
	setup.Checks = append(setup.Checks, ghIssues)

	setup.Ready = !slices.ContainsFunc(setup.Checks, func(check SetupCheck) bool { return check.Required && !check.OK })
	return setup, nil
}

// repositories lists every connected repository, and asks the GitHub App
// about each.
func (s *Server) repositories(ctx context.Context, refresh bool) ([]RepositoryView, error) {
	app := s.state().app
	added, err := s.store.Repositories(ctx)
	if err != nil {
		return nil, err
	}
	views := []RepositoryView{}
	for _, repository := range s.intake.ConfigRepositories() {
		views = append(views, RepositoryView{Repo: repository, Source: "config"})
	}
	for _, repository := range added {
		if slices.ContainsFunc(views, func(view RepositoryView) bool { return strings.EqualFold(view.Repo, repository.Repo) }) {
			continue
		}
		views = append(views, RepositoryView{Repo: repository.Repo, Source: "app", AddedBy: repository.AddedBy})
	}
	var wait sync.WaitGroup
	for index := range views {
		switch {
		case forge.ProviderOf(views[index].Repo) == forge.AzureDevOps:
			if s.azure == nil {
				views[index].Problem = errNoAzureDevOps.Error()
				continue
			}
			wait.Go(func() { views[index].Problem = s.azure.problem(ctx, views[index].Repo, refresh) })
		case app != nil:
			wait.Go(func() {
				if err := s.appInstalled(ctx, app, views[index].Repo, refresh); err != nil {
					views[index].Problem = err.Error()
				}
			})
		}
	}
	wait.Wait()
	return views, nil
}

func (s *Server) getSetup(w http.ResponseWriter, r *http.Request, _ string) {
	setup, err := s.setup(r.Context(), refreshRequested(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, setup)
}

func (s *Server) addRepository(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request struct {
		Repo string `json:"repo"`
	}
	if !decodeJSON(w, r, 4<<10, &request) {
		return
	}
	repository := strings.TrimSpace(request.Repo)
	if isAzureAddress(repository) {
		s.addAzureRepository(w, r, tokenName, repository)
		return
	}
	repository = strings.TrimSuffix(strings.TrimPrefix(repository, "https://github.com/"), "/")
	if !repositoryName.MatchString(repository) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("%q is not a repository name like owner/name", request.Repo))
		return
	}
	app := s.state().app
	if app != nil {
		if err := s.appInstalled(r.Context(), app, repository, true); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
	}
	if err := s.store.AddRepository(r.Context(), repository, tokenName); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if app != nil {
		s.githubCache.invalidateAccess(repository)
	} else {
		s.githubCache.invalidateRepo(repository)
	}
	s.getSetup(w, r, tokenName)
}

// isAzureAddress reports whether what someone typed names an Azure DevOps
// repository: its full name, or an address on dev.azure.com or an older
// organization.visualstudio.com.
func isAzureAddress(typed string) bool {
	lower := strings.ToLower(typed)
	host, _, _ := strings.Cut(strings.TrimPrefix(lower, "https://"), "/")
	if at := strings.LastIndex(host, "@"); at >= 0 {
		host = host[at+1:]
	}
	return forge.ProviderOf(typed) == forge.AzureDevOps || strings.HasPrefix(lower, "https://") && (host == "dev.azure.com" || strings.HasSuffix(host, ".visualstudio.com"))
}

// addAzureRepository connects an Azure DevOps repository, once Machinist
// reaches it as the person adding it.
func (s *Server) addAzureRepository(w http.ResponseWriter, r *http.Request, tokenName, typed string) {
	if s.azure == nil {
		writeError(w, http.StatusBadRequest, errNoAzureDevOps)
		return
	}
	repository, err := config.AzureRepository(s.azure.settings.Organization, typed)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	ctx := r.Context()
	if principal, ok := principalFromRequest(r); ok {
		ctx = forge.ForOwner(ctx, principal.UserID)
	}
	if problem := s.azure.problem(ctx, repository, true); problem != "" {
		writeError(w, http.StatusBadRequest, errors.New(problem))
		return
	}
	if err := s.store.AddRepository(r.Context(), repository, tokenName); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.getSetup(w, r, tokenName)
}

var errConfigRepository = errors.New("this repository is listed in config.yaml; remove it there")

func (s *Server) removeRepository(w http.ResponseWriter, r *http.Request, tokenName string) {
	repository := strings.Trim(r.PathValue("repo"), "/")
	if forge.ProviderOf(repository) != forge.AzureDevOps && !repositoryName.MatchString(repository) {
		writeError(w, http.StatusNotFound, fmt.Errorf("%q is not a repository", repository))
		return
	}
	if slices.ContainsFunc(s.intake.ConfigRepositories(), func(listed string) bool { return strings.EqualFold(listed, repository) }) {
		writeError(w, http.StatusConflict, errConfigRepository)
		return
	}
	// A project's jobs need its repository, so the project goes first.
	if project, err := s.store.ProjectForRepo(r.Context(), repository); err == nil {
		writeError(w, http.StatusConflict, fmt.Errorf("project %q works on %s; delete the project first", project.Name, repository))
		return
	} else if !errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	removed, err := s.store.RemoveRepository(r.Context(), repository)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, fmt.Errorf("%s is not connected", repository))
		return
	}
	s.githubCache.invalidateRepo(repository)
	s.getSetup(w, r, tokenName)
}

// harnessCheck says whether an online runner has the harnesses each preset's
// agents need. A runner that did not report harnesses, such as a Kubernetes
// runner, may have any of them. There is no check while no runner is online.
func (s *Server) harnessCheck(loaded *factory.Factory, runners []tickets.Runner) (SetupCheck, bool) {
	online := s.onlineRunners(runners)
	if len(online) == 0 || loaded == nil {
		return SetupCheck{}, false
	}
	check := SetupCheck{Name: "Agents", OK: true, Detail: "Every pipeline can run on an online runner."}
	names := make([]string, 0, len(loaded.Presets))
	for name := range loaded.Presets {
		names = append(names, name)
	}
	sort.Strings(names)
	var stuck []string
	var missingHarness, missingLabel bool
	for _, name := range names {
		preset := loaded.Presets[name]
		needs := loaded.Needs(preset)
		missingH, missingL := missingRequirements(online, needs, preset.RunsOn)
		if len(missingH) > 0 || len(missingL) > 0 {
			var parts []string
			if len(missingH) > 0 {
				missingHarness = true
				parts = append(parts, strings.Join(needs, " and "))
			}
			if len(missingL) > 0 {
				missingLabel = true
				word := "label"
				if len(preset.RunsOn) > 1 {
					word = "labels"
				}
				parts = append(parts, word+" "+strings.Join(preset.RunsOn, " and "))
			}
			stuck = append(stuck, fmt.Sprintf("%s needs %s", name, strings.Join(parts, " and ")))
		}
	}
	if len(stuck) > 0 {
		check.OK = false
		check.Detail = "No online runner can run these pipelines, so their jobs wait: " + strings.Join(stuck, "; ") + "."
		switch {
		case missingHarness && missingLabel:
			check.Fix = "Install the missing harness or add the missing labels in runner.yaml and restart the runner, or update the pipelines' agents and runs_on."
		case missingLabel:
			check.Fix = "Add the missing labels in runner.yaml and restart the runner, or update the pipelines' runs_on."
		default:
			check.Fix = "Install the missing harness on a runner and restart it, or change the pipelines' agents."
		}
		check.Link = docs + "runners.md"
	}
	return check, true
}
