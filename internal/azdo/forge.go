package azdo

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/forge"
)

// completionPolls is how many times Merge reads a pull request back while
// Azure DevOps finishes completing it, completionPoll apart.
const (
	completionPolls = 10
	completionPoll  = time.Second
)

// Forge is Azure DevOps as a forge.Forge.
type Forge struct {
	Client *Client
	// MergeStrategy completes pull requests: squash unless set.
	MergeStrategy string
	// sleep waits between reads of a completing pull request. Tests replace
	// it.
	sleep func(ctx context.Context, d time.Duration) error
}

var _ forge.Forge = (*Forge)(nil)

func (f *Forge) FindPR(ctx context.Context, repository, branch string) (*forge.PR, error) {
	repo, err := parse(repository)
	if err != nil {
		return nil, err
	}
	found, err := f.Client.BranchPullRequest(ctx, repo, branch)
	if err != nil || found == nil {
		return nil, err
	}
	pr := &forge.PR{Number: found.ID, OpenedAt: found.CreationDate.Time}
	switch found.Status {
	case statusCompleted:
		pr.Merged, pr.ChangedAt = true, found.ClosedDate.Time
		if found.LastMergeCommit != nil {
			pr.MergeSHA = found.LastMergeCommit.CommitID
		}
	case statusAbandoned:
		pr.Closed, pr.ChangedAt = true, found.ClosedDate.Time
	}
	return pr, nil
}

func (f *Forge) PullRequest(ctx context.Context, repository string, number int) (forge.PullRequest, error) {
	repo, err := parse(repository)
	if err != nil {
		return forge.PullRequest{}, err
	}
	found, err := f.Client.PullRequest(ctx, repo, number)
	if err != nil {
		return forge.PullRequest{}, err
	}
	return view(repo, found), nil
}

func view(repo forge.Repo, pr PullRequest) forge.PullRequest {
	return forge.PullRequest{
		Number:           pr.ID,
		URL:              repo.PullRequestURL(pr.ID),
		State:            pr.State(),
		MergeStateStatus: pr.MergeState(),
		HeadRefOid:       pr.Head(),
	}
}

// Checks are the pull request's build and status policies. Required
// reviewers and other policies are not checks: Azure DevOps refuses the merge
// while they are unmet, and says why.
func (f *Forge) Checks(ctx context.Context, repository string, number int) ([]forge.Check, error) {
	repo, err := parse(repository)
	if err != nil {
		return nil, err
	}
	pr, err := f.Client.PullRequest(ctx, repo, number)
	if err != nil {
		return nil, err
	}
	evaluations, err := f.Client.PolicyEvaluations(ctx, repo, pr.Repository.Project.ID, number)
	if err != nil {
		return nil, err
	}
	checks := []forge.Check{}
	for _, evaluation := range evaluations {
		kind := evaluation.Configuration.Type.ID
		if !evaluation.Configuration.IsEnabled || (kind != buildPolicy && kind != statusPolicy) {
			continue
		}
		check := forge.Check{Name: checkName(evaluation), Bucket: bucket(evaluation.Status)}
		if evaluation.Context.BuildID > 0 {
			check.Link = fmt.Sprintf("%s/%s/%s/_build/results?buildId=%d", DefaultBaseURL, pathSegment(repo.Owner), pathSegment(repo.Project), evaluation.Context.BuildID)
		}
		checks = append(checks, check)
	}
	return checks, nil
}

// Merge completes the pull request and waits a few seconds for Azure DevOps
// to finish. When it has not finished, the merge is reported as transient,
// and the watcher's next look finds the pull request merged or tries again.
func (f *Forge) Merge(ctx context.Context, repository string, number int, head string) (string, error) {
	repo, err := parse(repository)
	if err != nil {
		return "", err
	}
	strategy := f.MergeStrategy
	if strategy == "" {
		strategy = MergeSquash
	}
	pr, err := f.Client.Complete(ctx, repo, number, head, strategy)
	if err != nil {
		return "", answer(err)
	}
	for poll := 0; ; poll++ {
		switch {
		case pr.Status == statusCompleted:
			if pr.LastMergeCommit != nil {
				return pr.LastMergeCommit.CommitID, nil
			}
			return "", nil
		case pr.Status == statusAbandoned:
			return "", errors.New("the pull request was abandoned")
		case pr.MergeStatus == "conflicts":
			return "", errors.New("the pull request has merge conflicts")
		case pr.MergeStatus == "rejectedByPolicy":
			return "", errors.New("a branch policy rejected the merge")
		case pr.MergeStatus == "failure":
			return "", errors.New("Azure DevOps could not merge the pull request")
		}
		if poll == completionPolls {
			return "", &forge.TransientError{Err: errors.New("Azure DevOps is still completing the pull request")}
		}
		if err := f.wait(ctx, completionPoll); err != nil {
			return "", &forge.TransientError{Err: err}
		}
		if pr, err = f.Client.PullRequest(ctx, repo, number); err != nil {
			return "", answer(err)
		}
	}
}

func (f *Forge) wait(ctx context.Context, d time.Duration) error {
	if f.sleep != nil {
		return f.sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// UpdateBranch is refused: Azure DevOps cannot bring a pull request's branch
// up to date. It never reports a branch as behind either, since it merges
// into the target as the target stands, so the watcher does not ask.
func (f *Forge) UpdateBranch(context.Context, string, int) error {
	return errors.New("Azure DevOps cannot update a pull request's branch; merge the target branch into it")
}

// Reviews are the votes people cast on the pull request, oldest first.
func (f *Forge) Reviews(ctx context.Context, repository string, number int) ([]forge.Review, error) {
	repo, err := parse(repository)
	if err != nil {
		return nil, err
	}
	threads, err := f.Client.Threads(ctx, repo, number)
	if err != nil {
		return nil, err
	}
	reviews := []forge.Review{}
	for _, thread := range threads {
		if thread.IsDeleted || thread.Kind() != "VoteUpdate" || len(thread.Comments) == 0 {
			continue
		}
		vote := thread.Comments[0]
		reviews = append(reviews, forge.Review{
			Login:       vote.Author.UniqueName,
			Bot:         isService(vote.Author),
			SubmittedAt: vote.PublishedDate.Time,
		})
	}
	slices.SortStableFunc(reviews, func(a, b forge.Review) int { return a.SubmittedAt.Compare(b.SubmittedAt) })
	return reviews, nil
}

// isService reports whether an identity is a group, a build service or a
// service principal rather than a person, who always has an email-like
// unique name.
func isService(who identity) bool {
	return who.IsContainer || !strings.Contains(who.UniqueName, "@")
}

func (f *Forge) Comment(ctx context.Context, repository string, number int, body string) error {
	repo, err := parse(repository)
	if err != nil {
		return err
	}
	return f.Client.PostComment(ctx, repo, number, body)
}

func (f *Forge) Classify(err error) forge.Class { return Classify(err) }

// answer turns a failed completion into a forge.TransientError when trying
// again may work, or Azure DevOps' own refusal, which the person reads.
func answer(err error) error {
	if Classify(err).Transient {
		return &forge.TransientError{Err: err}
	}
	var failure *Error
	if errors.As(err, &failure) && failure.Message != "" {
		return errors.New(failure.Message)
	}
	return err
}

func pathSegment(part string) string { return strings.ReplaceAll(part, " ", "%20") }
