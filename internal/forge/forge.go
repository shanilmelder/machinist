package forge

import (
	"context"
	"time"
)

// PR is the pull request found for a branch.
type PR struct {
	Number int
	// Closed means closed without merging.
	Closed bool
	Merged bool
	// MergeSHA is the commit SHA landed on the base branch when Merged is true.
	MergeSHA string
	// ChangedAt is when it merged or closed, if the host said.
	ChangedAt time.Time
	// OpenedAt is when it was opened, if the host said.
	OpenedAt time.Time
}

// Pull request states, as PullRequest.State reports them.
const (
	StateOpen   = "OPEN"
	StateClosed = "CLOSED"
	StateMerged = "MERGED"
)

// PullRequest is one open pull request as the watcher reads it. The JSON names
// are GitHub's, which the job pages store.
type PullRequest struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	State  string `json:"state"`
	// MergeStateStatus says whether the pull request can merge, in GitHub's
	// words: CLEAN, BEHIND, DIRTY, BLOCKED, UNSTABLE, HAS_HOOKS or UNKNOWN.
	// Other hosts report the nearest of them.
	MergeStateStatus string `json:"mergeStateStatus"`
	HeadRefOid       string `json:"headRefOid"`
}

// Check is one check on a pull request's head commit. Bucket is pass, fail,
// pending, skipping or cancel.
type Check struct {
	Name   string `json:"name"`
	Bucket string `json:"bucket"`
	Link   string `json:"link"`
}

// Review is one submitted review of a pull request.
type Review struct {
	Login       string
	Bot         bool
	SubmittedAt time.Time
}

// Forge is a code host's pull requests. Every method names the repository it
// works on as Machinist writes it (see ParseRepo).
type Forge interface {
	// FindPR finds the pull request for a branch, in any state, or nil when
	// there is none.
	FindPR(ctx context.Context, repository, branch string) (*PR, error)
	PullRequest(ctx context.Context, repository string, number int) (PullRequest, error)
	Checks(ctx context.Context, repository string, number int) ([]Check, error)
	// Merge merges the pull request only if its head is still head, and
	// returns the merge commit SHA landed on the base branch when the host
	// reports it. A refusal is returned as an error whose text the person
	// reads; a TransientError means try again later.
	Merge(ctx context.Context, repository string, number int, head string) (string, error)
	// UpdateBranch brings the pull request's branch up to date with its base.
	UpdateBranch(ctx context.Context, repository string, number int) error
	// Reviews lists the pull request's submitted reviews, oldest first.
	Reviews(ctx context.Context, repository string, number int) ([]Review, error)
	// Comment posts a comment on an issue or pull request.
	Comment(ctx context.Context, repository string, number int, body string) error
	// Classify says how the host's own error should be treated.
	Classify(err error) Class
}

type ownerKey struct{}

// ForOwner marks ctx as work for a job that ownerUserID owns. A host's token
// source reads it, so a call for that job can use the owner's own
// credentials. An empty owner leaves ctx as it is.
func ForOwner(ctx context.Context, ownerUserID string) context.Context {
	if ownerUserID == "" {
		return ctx
	}
	return context.WithValue(ctx, ownerKey{}, ownerUserID)
}

// OwnerOf returns the job owner ForOwner put in ctx, or "" for none.
func OwnerOf(ctx context.Context) string {
	owner, _ := ctx.Value(ownerKey{}).(string)
	return owner
}
