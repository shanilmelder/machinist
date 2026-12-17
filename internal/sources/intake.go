package sources

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/ghclient"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/tickets"
)

const maxRequestIDBytes = 200

// ErrInvalidRequest means the caller must change the request to succeed.
var ErrInvalidRequest = errors.New("invalid request")

// AssignRequest names an issue, or carries the ticket's text.
type AssignRequest struct {
	RequestID string `json:"request_id"`
	// OwnerUserID is the person the job belongs to, whose runner runs it. The
	// caller sets it from who is signed in, not the body.
	OwnerUserID string `json:"-"`
	// Team names the team the job is for, by ID, name or label, when teams
	// are on. TeamID is the team the caller checked it to be.
	Team   string `json:"team,omitempty"`
	TeamID string `json:"-"`
	// Project is the project the job belongs to. Without it, the project is
	// the one that works on Repo.
	Project     string `json:"project,omitempty"`
	Repo        string `json:"repo,omitempty"`
	BaseBranch  string `json:"base_branch,omitempty"`
	Pipeline    string `json:"pipeline,omitempty"`
	Preset      string `json:"preset,omitempty"`
	IssueNumber int    `json:"issue_number,omitempty"`
	Title       string `json:"title,omitempty"`
	Body        string `json:"body,omitempty"`
}

// Intake is the one way the Assign box, the run API and schedules create tickets.
type Intake struct {
	Client        *ghclient.Client
	Store         *tickets.Store
	DefaultPreset string
	Repositories  []string
	// Presets looks up a preset by name.
	Presets func(name string) (factory.Preset, bool)
	mu      sync.RWMutex
}

// Update replaces the reloadable intake settings atomically.
func (i *Intake) Update(defaultPreset string, repositories []string, presets func(name string) (factory.Preset, bool)) {
	i.mu.Lock()
	i.DefaultPreset = defaultPreset
	i.Repositories = slices.Clone(repositories)
	i.Presets = presets
	i.mu.Unlock()
}

// ConfigRepositories returns a copy of the repositories listed in config.yaml.
func (i *Intake) ConfigRepositories() []string {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return slices.Clone(i.Repositories)
}

func (i *Intake) presetConfig() (string, func(name string) (factory.Preset, bool)) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.DefaultPreset, i.Presets
}

func invalid(format string, arguments ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidRequest, fmt.Sprintf(format, arguments...))
}

func issueText(issue ghclient.Issue, author, request string) string {
	return fmt.Sprintf("%s\n\n%s\n\nRequest from %s:\n%s", issue.Title, issue.Body, author, request)
}

// repository finds a connected repository by name, in any case: one listed in
// config.yaml, or one added in the web app.
func (i *Intake) repository(ctx context.Context, name string) (string, bool, error) {
	repositories, err := i.Connected(ctx)
	if err != nil {
		return "", false, err
	}
	for _, repository := range repositories {
		if strings.EqualFold(repository, name) {
			return repository, true, nil
		}
	}
	return "", false, nil
}

// WatchedGitHub lists the connected GitHub repositories, by their connected
// names: every one, or those of only that name in any case. only's names that
// are not connected are left out.
func (i *Intake) WatchedGitHub(ctx context.Context, only []string) ([]string, error) {
	connected, err := i.Connected(ctx)
	if err != nil {
		return nil, err
	}
	watched := connected[:0]
	for _, repository := range connected {
		if forge.ProviderOf(repository) != forge.GitHub {
			continue
		}
		if len(only) > 0 && !slices.ContainsFunc(only, func(name string) bool { return strings.EqualFold(name, repository) }) {
			continue
		}
		watched = append(watched, repository)
	}
	return watched, nil
}

// Connected lists the repositories Machinist works on: the ones in
// config.yaml, then the ones added in the web app.
func (i *Intake) Connected(ctx context.Context) ([]string, error) {
	repositories := i.ConfigRepositories()
	added, err := i.Store.Repositories(ctx)
	if err != nil {
		return nil, err
	}
	for _, repository := range added {
		if !slices.ContainsFunc(repositories, func(listed string) bool { return strings.EqualFold(listed, repository.Repo) }) {
			repositories = append(repositories, repository.Repo)
		}
	}
	return repositories, nil
}

// project finds the project a job belongs to, and the connected name of its
// repository. Every job belongs to a project. A caller names the project, or
// names a repository and gets that repository's project: a repository has at
// most one. Naming both is fine when they agree.
func (i *Intake) project(ctx context.Context, requested, repo string) (tickets.Project, string, error) {
	requested, repo = strings.TrimSpace(requested), strings.TrimSpace(repo)
	if requested == "" && repo == "" {
		return tickets.Project{}, "", invalid("project is required")
	}
	if repo != "" {
		if _, connected, err := i.repository(ctx, repo); err != nil {
			return tickets.Project{}, "", err
		} else if !connected {
			return tickets.Project{}, "", invalid("repository %q is not connected", repo)
		}
	}
	var project tickets.Project
	var err error
	if requested != "" {
		project, err = i.Store.Project(ctx, requested)
		if errors.Is(err, tickets.ErrNotFound) {
			return tickets.Project{}, "", invalid("project %q does not exist", requested)
		}
		if err == nil && repo != "" && !strings.EqualFold(repo, project.Repo) {
			return tickets.Project{}, "", invalid("project %q works on %s, not %s", project.ID, project.Repo, repo)
		}
	} else {
		project, err = i.Store.ProjectForRepo(ctx, repo)
		if errors.Is(err, tickets.ErrNotFound) {
			return tickets.Project{}, "", invalid("%s has no project; create one for it first", repo)
		}
	}
	if err != nil {
		return tickets.Project{}, "", err
	}
	repository, connected, err := i.repository(ctx, project.Repo)
	if err != nil {
		return tickets.Project{}, "", err
	}
	if !connected {
		return tickets.Project{}, "", invalid("repository %q of project %q is not connected", project.Repo, project.ID)
	}
	return project, repository, nil
}

// Assign returns the ticket for a request. A repeated request ID, or an issue
// that already has an active ticket, returns the existing one. The bool reports
// whether this call created it.
func (i *Intake) Assign(ctx context.Context, request AssignRequest, by string) (tickets.Ticket, bool, error) {
	if request.RequestID == "" || len(request.RequestID) > maxRequestIDBytes {
		return tickets.Ticket{}, false, invalid("request_id is required and at most %d bytes", maxRequestIDBytes)
	}
	if err := protocol.ValidateBaseBranch(request.BaseBranch); err != nil {
		return tickets.Ticket{}, false, invalid("%v", err)
	}
	project, repository, err := i.project(ctx, request.Project, request.Repo)
	if err != nil {
		return tickets.Ticket{}, false, err
	}
	hasText := strings.TrimSpace(request.Title) != "" && strings.TrimSpace(request.Body) != ""
	if request.IssueNumber < 0 || (request.IssueNumber > 0) == hasText {
		return tickets.Ticket{}, false, invalid("send either issue_number, or both title and body")
	}
	key := "api:" + request.RequestID
	pipeline, err := ResolvePipelineAlias(request.Pipeline, request.Preset)
	if err != nil {
		return tickets.Ticket{}, false, invalid("%v", err)
	}
	defaultPreset, presets := i.presetConfig()
	selected := pipeline
	if selected == "" {
		selected = defaultPreset
	}
	var resolvedVars map[string]string
	if pipeline != "" {
		if presets == nil {
			return tickets.Ticket{}, false, invalid("pipeline %q does not exist", selected)
		}
		preset, ok := presets(selected)
		if !ok {
			return tickets.Ticket{}, false, invalid("pipeline %q does not exist", selected)
		}
		if resolvedVars, err = preset.ResolveVars(nil); err != nil {
			return tickets.Ticket{}, false, invalid("%v", err)
		}
	} else if presets != nil {
		if preset, ok := presets(selected); ok {
			if resolvedVars, err = preset.ResolveVars(nil); err != nil {
				return tickets.Ticket{}, false, invalid("%v", err)
			}
		}
	}
	ticket := tickets.NewTicket{Source: "api", Origin: tickets.OriginAPI, ProjectID: project.ID, Repo: repository, BaseBranch: request.BaseBranch, Title: request.Title, Body: request.Body, Agent: selected, Vars: resolvedVars, CreatedBy: by, OwnerUserID: request.OwnerUserID, TeamID: request.TeamID, SourceKey: key}
	if request.IssueNumber > 0 {
		if existing, found, err := i.existing(ctx, key, repository, request.IssueNumber); err != nil || found {
			return existing, false, err
		}
		issue, err := i.Client.Issue(ghclient.ForOwner(ctx, request.OwnerUserID), repository, request.IssueNumber)
		if ghclient.IsNotFound(err) {
			return tickets.Ticket{}, false, invalid("%s has no issue %d", repository, request.IssueNumber)
		}
		if err != nil {
			return tickets.Ticket{}, false, err
		}
		if issue.IsPR() {
			return tickets.Ticket{}, false, invalid("%d is a pull request, not an issue", request.IssueNumber)
		}
		ticket.IssueNumber, ticket.Title = request.IssueNumber, issue.Title
		ticket.IssueRef = strconv.Itoa(request.IssueNumber)
		ticket.SourceURL = tickets.GitHubIssueURL(repository, request.IssueNumber)
		ticket.Body = issueText(issue, by, "Work on this issue.")
	}
	return i.Store.CreateTicket(ctx, ticket)
}

// existing finds a ticket before reading GitHub, so a retry costs no GitHub call.
func (i *Intake) existing(ctx context.Context, key, repository string, issue int) (tickets.Ticket, bool, error) {
	ticket, err := i.Store.TicketBySourceKey(ctx, key)
	if err == nil {
		return ticket, true, nil
	}
	if !errors.Is(err, tickets.ErrNotFound) {
		return tickets.Ticket{}, false, err
	}
	ticket, err = i.Store.ActiveTicketFor(ctx, repository, issue)
	if errors.Is(err, tickets.ErrNotFound) {
		return tickets.Ticket{}, false, nil
	}
	return ticket, err == nil, err
}
