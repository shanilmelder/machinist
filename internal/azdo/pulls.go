package azdo

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/forge"
)

// Pull request states, as Azure DevOps writes them.
const (
	statusActive    = "active"
	statusCompleted = "completed"
	statusAbandoned = "abandoned"
)

// Merge strategies a pull request can complete with.
const (
	MergeSquash        = "squash"
	MergeNoFastForward = "noFastForward"
	MergeRebase        = "rebase"
	MergeRebaseMerge   = "rebaseMerge"
)

// MergeStrategies lists every strategy Azure DevOps knows.
var MergeStrategies = []string{MergeSquash, MergeNoFastForward, MergeRebase, MergeRebaseMerge}

// Policy types whose evaluations Machinist counts as checks. Other policies,
// such as required reviewers, block the merge itself and are reported when
// Azure DevOps refuses it.
const (
	buildPolicy  = "0609b952-1397-4640-95ec-e00a01b2c241"
	statusPolicy = "cbdc66da-9728-4af8-aada-9a5a32e4a226"
)

type commitRef struct {
	CommitID string `json:"commitId"`
}

type identity struct {
	DisplayName string `json:"displayName"`
	UniqueName  string `json:"uniqueName"`
	IsContainer bool   `json:"isContainer"`
}

// Label is a tag on a pull request.
type Label struct {
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

// PullRequest is a pull request as Azure DevOps reports it.
type PullRequest struct {
	ID                    int        `json:"pullRequestId"`
	Status                string     `json:"status"`
	Title                 string     `json:"title"`
	Description           string     `json:"description"`
	SourceRefName         string     `json:"sourceRefName"`
	TargetRefName         string     `json:"targetRefName"`
	MergeStatus           string     `json:"mergeStatus"`
	IsDraft               bool       `json:"isDraft"`
	CreationDate          Time       `json:"creationDate"`
	ClosedDate            Time       `json:"closedDate"`
	LastMergeSourceCommit *commitRef `json:"lastMergeSourceCommit"`
	LastMergeCommit       *commitRef `json:"lastMergeCommit"`
	ForkSource            *struct{}  `json:"forkSource"`
	Labels                []Label    `json:"labels"`
	Repository            struct {
		Project struct {
			ID string `json:"id"`
		} `json:"project"`
	} `json:"repository"`
}

// Head is the commit at the tip of the pull request's branch.
func (p PullRequest) Head() string {
	if p.LastMergeSourceCommit == nil {
		return ""
	}
	return p.LastMergeSourceCommit.CommitID
}

// State is the pull request's state in GitHub's words: OPEN, MERGED or
// CLOSED.
func (p PullRequest) State() string {
	switch p.Status {
	case statusCompleted:
		return forge.StateMerged
	case statusAbandoned:
		return forge.StateClosed
	default:
		return forge.StateOpen
	}
}

// MergeState is the nearest of GitHub's mergeStateStatus values. Azure
// DevOps has no "behind": it merges into the target as it stands.
func (p PullRequest) MergeState() string {
	switch p.MergeStatus {
	case "conflicts":
		return "DIRTY"
	case "succeeded":
		return "CLEAN"
	case "rejectedByPolicy", "failure":
		return "BLOCKED"
	default:
		// notSet and queued: Azure DevOps is still trying the merge.
		return "UNKNOWN"
	}
}

// Time reads Azure DevOps' timestamps, which may come with any number of
// fractional digits and, for a date never set, without a time zone.
type Time struct{ time.Time }

func (t *Time) UnmarshalJSON(data []byte) error {
	text := strings.Trim(string(data), `"`)
	if text == "" || text == "null" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999"} {
		if parsed, err := time.Parse(layout, text); err == nil {
			if parsed.Year() > 1 {
				t.Time = parsed.UTC()
			}
			return nil
		}
	}
	return fmt.Errorf("unreadable time %q", text)
}

// Repository is a Git repository on Azure DevOps.
type Repository struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	DefaultBranch string `json:"defaultBranch"`
	RemoteURL     string `json:"remoteUrl"`
	WebURL        string `json:"webUrl"`
}

// Repository reads a repository, which also tells whether the credentials
// reach it.
func (c *Client) Repository(ctx context.Context, repo forge.Repo) (Repository, error) {
	var found Repository
	err := c.do(ctx, "read repository", http.MethodGet, repoPath(repo), nil, apiVersion, nil, &found)
	return found, err
}

// PullRequestsForBranch lists the pull requests from branch, in any state,
// newest first. Pull requests from forks are left out.
func (c *Client) PullRequestsForBranch(ctx context.Context, repo forge.Repo, branch string) ([]PullRequest, error) {
	query := url.Values{
		"searchCriteria.sourceRefName": {"refs/heads/" + branch},
		"searchCriteria.status":        {"all"},
		"$top":                         {"100"},
	}
	var reply struct {
		Value []PullRequest `json:"value"`
	}
	if err := c.do(ctx, "list pull requests", http.MethodGet, repoPath(repo)+"/pullrequests", query, apiVersion, nil, &reply); err != nil {
		return nil, err
	}
	found := slices.DeleteFunc(reply.Value, func(pr PullRequest) bool { return pr.ForkSource != nil })
	slices.SortFunc(found, func(a, b PullRequest) int { return b.ID - a.ID })
	return found, nil
}

// BranchPullRequest is the pull request Machinist means for a branch: the
// open one, or else the newest.
func (c *Client) BranchPullRequest(ctx context.Context, repo forge.Repo, branch string) (*PullRequest, error) {
	found, err := c.PullRequestsForBranch(ctx, repo, branch)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	for index := range found {
		if found[index].Status == statusActive {
			return &found[index], nil
		}
	}
	return &found[0], nil
}

// PullRequest reads one pull request.
func (c *Client) PullRequest(ctx context.Context, repo forge.Repo, number int) (PullRequest, error) {
	var pr PullRequest
	err := c.do(ctx, "read pull request", http.MethodGet, repoPath(repo)+"/pullrequests/"+strconv.Itoa(number), nil, apiVersion, nil, &pr)
	return pr, err
}

// NewPullRequest is a pull request to open.
type NewPullRequest struct {
	Branch      string
	Base        string
	Title       string
	Description string
}

// maxDescription is the longest pull request description Azure DevOps keeps.
const maxDescription = 4000

func trimDescription(description string) string {
	if len([]rune(description)) <= maxDescription {
		return description
	}
	const note = "\n\n[truncated]"
	runes := []rune(description)
	return string(runes[:maxDescription-len([]rune(note))]) + note
}

// CreatePullRequest opens a pull request, ready for review.
func (c *Client) CreatePullRequest(ctx context.Context, repo forge.Repo, pr NewPullRequest) (PullRequest, error) {
	body := map[string]any{
		"sourceRefName": "refs/heads/" + pr.Branch,
		"targetRefName": "refs/heads/" + pr.Base,
		"title":         pr.Title,
		"description":   trimDescription(pr.Description),
		"isDraft":       false,
	}
	var created PullRequest
	err := c.do(ctx, "open pull request", http.MethodPost, repoPath(repo)+"/pullrequests", nil, apiVersion, body, &created)
	return created, err
}

// EditPullRequest changes an open pull request's title and description.
func (c *Client) EditPullRequest(ctx context.Context, repo forge.Repo, number int, title, description string) (PullRequest, error) {
	body := map[string]any{"title": title, "description": trimDescription(description)}
	var edited PullRequest
	err := c.do(ctx, "edit pull request", http.MethodPatch, repoPath(repo)+"/pullrequests/"+strconv.Itoa(number), nil, apiVersion, body, &edited)
	return edited, err
}

// Complete merges an open pull request with strategy, only if its branch is
// still at head. Azure DevOps finishes the merge after it answers.
func (c *Client) Complete(ctx context.Context, repo forge.Repo, number int, head, strategy string) (PullRequest, error) {
	body := map[string]any{
		"status":                statusCompleted,
		"lastMergeSourceCommit": commitRef{CommitID: head},
		"completionOptions": map[string]any{
			"mergeStrategy":      strategy,
			"deleteSourceBranch": false,
			"bypassPolicy":       false,
		},
	}
	var completed PullRequest
	err := c.do(ctx, "complete pull request", http.MethodPatch, repoPath(repo)+"/pullrequests/"+strconv.Itoa(number), nil, apiVersion, body, &completed)
	return completed, err
}

// PolicyEvaluation is one branch policy's verdict on a pull request.
type PolicyEvaluation struct {
	Status        string `json:"status"`
	Configuration struct {
		IsEnabled  bool `json:"isEnabled"`
		IsBlocking bool `json:"isBlocking"`
		Type       struct {
			ID          string `json:"id"`
			DisplayName string `json:"displayName"`
		} `json:"type"`
		Settings struct {
			DisplayName string `json:"displayName"`
			StatusName  string `json:"statusName"`
		} `json:"settings"`
	} `json:"configuration"`
	Context struct {
		BuildID             int    `json:"buildId"`
		BuildDefinitionName string `json:"buildDefinitionName"`
	} `json:"context"`
}

// PolicyEvaluations lists the branch policies evaluated on a pull request.
func (c *Client) PolicyEvaluations(ctx context.Context, repo forge.Repo, projectID string, number int) ([]PolicyEvaluation, error) {
	query := url.Values{"artifactId": {fmt.Sprintf("vstfs:///CodeReview/CodeReviewId/%s/%d", projectID, number)}}
	var reply struct {
		Value []PolicyEvaluation `json:"value"`
	}
	path := "/" + url.PathEscape(repo.Owner) + "/" + url.PathEscape(repo.Project) + "/_apis/policy/evaluations"
	err := c.do(ctx, "read policy evaluations", http.MethodGet, path, query, policyVersion, nil, &reply)
	return reply.Value, err
}

// Comment is one comment in a pull request thread.
type Comment struct {
	Content       string   `json:"content"`
	CommentType   string   `json:"commentType"`
	IsDeleted     bool     `json:"isDeleted"`
	PublishedDate Time     `json:"publishedDate"`
	Author        identity `json:"author"`
}

// Thread is a pull request discussion thread. Votes are threads too.
type Thread struct {
	ID         int                       `json:"id"`
	IsDeleted  bool                      `json:"isDeleted"`
	Comments   []Comment                 `json:"comments"`
	Properties map[string]map[string]any `json:"properties"`
}

// Kind is the thread's CodeReviewThreadType, such as VoteUpdate, or "" for a
// thread people wrote.
func (t Thread) Kind() string {
	if value, ok := t.Properties["CodeReviewThreadType"]["$value"].(string); ok {
		return value
	}
	return ""
}

// Threads lists a pull request's threads.
func (c *Client) Threads(ctx context.Context, repo forge.Repo, number int) ([]Thread, error) {
	var reply struct {
		Value []Thread `json:"value"`
	}
	err := c.do(ctx, "read pull request threads", http.MethodGet, repoPath(repo)+"/pullRequests/"+strconv.Itoa(number)+"/threads", nil, apiVersion, nil, &reply)
	return reply.Value, err
}

// PostComment starts a thread on a pull request. It is posted closed, so a
// "resolve all comments" policy never waits on Machinist's own notes.
func (c *Client) PostComment(ctx context.Context, repo forge.Repo, number int, content string) error {
	body := map[string]any{
		"comments": []map[string]any{{"parentCommentId": 0, "content": content, "commentType": "text"}},
		"status":   "closed",
	}
	return c.do(ctx, "post comment", http.MethodPost, repoPath(repo)+"/pullRequests/"+strconv.Itoa(number)+"/threads", nil, apiVersion, body, nil)
}

// AddLabel tags a pull request, creating the tag if the project has none.
func (c *Client) AddLabel(ctx context.Context, repo forge.Repo, number int, label string) error {
	return c.do(ctx, "add label", http.MethodPost, repoPath(repo)+"/pullRequests/"+strconv.Itoa(number)+"/labels", nil, apiVersion, map[string]string{"name": label}, nil)
}

// RemoveLabel takes a tag off a pull request.
func (c *Client) RemoveLabel(ctx context.Context, repo forge.Repo, number int, label string) error {
	return c.do(ctx, "remove label", http.MethodDelete, repoPath(repo)+"/pullRequests/"+strconv.Itoa(number)+"/labels/"+url.PathEscape(label), nil, apiVersion, nil, nil)
}

// bucket is a policy evaluation in the watcher's words: pass, fail, pending
// or skipping.
func bucket(status string) string {
	switch status {
	case "approved":
		return "pass"
	case "rejected", "broken":
		return "fail"
	case "notApplicable":
		return "skipping"
	default:
		// queued and running.
		return "pending"
	}
}

// checkName names a policy evaluation the way the Azure DevOps web page does.
func checkName(evaluation PolicyEvaluation) string {
	settings := evaluation.Configuration.Settings
	for _, name := range []string{settings.DisplayName, evaluation.Context.BuildDefinitionName, settings.StatusName, evaluation.Configuration.Type.DisplayName} {
		if name = strings.TrimSpace(name); name != "" {
			return name
		}
	}
	return "policy"
}
