package ghclient

import (
	"context"
	"errors"

	"github.com/owainlewis/machinist/internal/forge"
)

// Forge is GitHub as a forge.Forge, reached through Client.
type Forge struct{ Client *Client }

var _ forge.Forge = Forge{}

func (f Forge) FindPR(ctx context.Context, repository, branch string) (*forge.PR, error) {
	found, err := f.Client.FindPR(ctx, repository, branch)
	if err != nil || found == nil {
		return nil, err
	}
	pr := &forge.PR{Number: found.Number, Closed: found.State == StateClosed, Merged: found.State == StateMerged, OpenedAt: found.CreatedAt}
	if pr.Merged {
		pr.ChangedAt = found.MergedAt
		pr.MergeSHA = found.MergeSHA
	} else if pr.Closed {
		pr.ChangedAt = found.ClosedAt
	}
	return pr, nil
}

func (f Forge) PullRequest(ctx context.Context, repository string, number int) (forge.PullRequest, error) {
	return f.Client.PullRequest(ctx, repository, number)
}

func (f Forge) Checks(ctx context.Context, repository string, number int) ([]forge.Check, error) {
	return f.Client.Checks(ctx, repository, number)
}

func (f Forge) Merge(ctx context.Context, repository string, number int, head string) (string, error) {
	sha, err := f.Client.MergePR(ctx, repository, number, head)
	return sha, answer(err)
}

func (f Forge) UpdateBranch(ctx context.Context, repository string, number int) error {
	return answer(f.Client.UpdateBranch(ctx, repository, number))
}

func (f Forge) Reviews(ctx context.Context, repository string, number int) ([]forge.Review, error) {
	return f.Client.Reviews(ctx, repository, number)
}

func (f Forge) Comment(ctx context.Context, repository string, number int, body string) error {
	return f.Client.PostComment(ctx, repository, number, body)
}

// Classify reads a GitHub failure the way the rest of this package does.
func (Forge) Classify(err error) forge.Class {
	return forge.Class{
		RateLimit: IsRateLimit(err),
		Transient: IsTransient(err),
		Permanent: IsPermanentClientError(err),
		NotFound:  IsNotFound(err),
	}
}

// answer turns a failure from MergePR or UpdateBranch into either a
// forge.TransientError (so the watcher keeps waiting and retries) or GitHub's
// refusal message, which the person reads in why their pull request stays open.
func answer(err error) error {
	if err == nil {
		return nil
	}
	if IsTransient(err) {
		return &forge.TransientError{Err: err}
	}
	var failure *Error
	if errors.As(err, &failure) && failure.Detail != "" {
		return errors.New(failure.Detail)
	}
	return err
}
