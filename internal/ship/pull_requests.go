package ship

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// PullRequests is what the merge step needs of the code host that holds the
// run's repository. Errors are short enough to log as they are.
type PullRequests interface {
	// ForBranch finds the pull request on branch, in any state. found is
	// false when the branch has none.
	ForBranch(ctx context.Context, branch string) (pr BranchPullRequest, found bool, err error)
	Comment(ctx context.Context, number int, body string) error
	// AddLabel labels the pull request. It may fail when the repository has
	// no such label yet; CreateLabel makes it.
	AddLabel(ctx context.Context, number int, label string) error
	// CreateLabel makes a label in the repository, or updates the one there.
	CreateLabel(ctx context.Context, label, color, description string) error
	RemoveLabel(ctx context.Context, number int, label string) error
}

// BranchPullRequest is the pull request on a job's branch, as the merge step
// reads it. The JSON names are gh's.
type BranchPullRequest struct {
	Number     int                  `json:"number"`
	URL        string               `json:"url"`
	State      string               `json:"state"`
	HeadRefOid string               `json:"headRefOid"`
	Comments   []PullRequestComment `json:"comments"`
	Labels     []PullRequestLabel   `json:"labels"`
}

// PullRequestComment is one comment on a pull request. A minimized comment
// is one a person hid.
type PullRequestComment struct {
	Body        string `json:"body"`
	IsMinimized bool   `json:"isMinimized"`
}

// PullRequestLabel is one label on a pull request.
type PullRequestLabel struct {
	Name string `json:"name"`
}

// GitHubPullRequests reaches the run's repository on GitHub through gh, which
// reads the repository from the checkout and its token from GH_TOKEN.
type GitHubPullRequests struct{ GH GH }

func (g GitHubPullRequests) ForBranch(ctx context.Context, branch string) (BranchPullRequest, bool, error) {
	var pr BranchPullRequest
	stdout, stderr, err := g.GH(ctx, "pr", "view", branch, "--json", "number,url,state,headRefOid,comments,labels")
	if err != nil {
		if strings.Contains(stderr, "no pull requests found") {
			return pr, false, nil
		}
		return pr, false, fmt.Errorf("find the pull request: %s", firstLine(stderr, err))
	}
	if err := json.Unmarshal(stdout, &pr); err != nil {
		return pr, false, fmt.Errorf("read the pull request: %w", err)
	}
	return pr, true, nil
}

func (g GitHubPullRequests) Comment(ctx context.Context, number int, body string) error {
	return g.run(ctx, "pr", "comment", strconv.Itoa(number), "--body", body)
}

func (g GitHubPullRequests) AddLabel(ctx context.Context, number int, label string) error {
	return g.run(ctx, "pr", "edit", strconv.Itoa(number), "--add-label", label)
}

func (g GitHubPullRequests) CreateLabel(ctx context.Context, label, color, description string) error {
	return g.run(ctx, "label", "create", label, "--color", color, "--description", description, "--force")
}

func (g GitHubPullRequests) RemoveLabel(ctx context.Context, number int, label string) error {
	return g.run(ctx, "pr", "edit", strconv.Itoa(number), "--remove-label", label)
}

// run runs gh and, when it fails, returns the first line it printed.
func (g GitHubPullRequests) run(ctx context.Context, args ...string) error {
	if _, stderr, err := g.GH(ctx, args...); err != nil {
		return errors.New(firstLine(stderr, err))
	}
	return nil
}
