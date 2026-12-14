package ship

import (
	"context"
	"fmt"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/forge"
)

// AzureDevOpsPullRequests reaches the run's repository on Azure DevOps.
type AzureDevOpsPullRequests struct {
	Client *azdo.Client
	Repo   forge.Repo
}

func (a AzureDevOpsPullRequests) ForBranch(ctx context.Context, branch string) (BranchPullRequest, bool, error) {
	found, err := a.Client.BranchPullRequest(ctx, a.Repo, branch)
	if err != nil {
		return BranchPullRequest{}, false, fmt.Errorf("find the pull request: %w", err)
	}
	if found == nil {
		return BranchPullRequest{}, false, nil
	}
	pr := BranchPullRequest{
		Number:     found.ID,
		URL:        a.Repo.PullRequestURL(found.ID),
		State:      found.State(),
		HeadRefOid: found.Head(),
	}
	for _, label := range found.Labels {
		if label.Active {
			pr.Labels = append(pr.Labels, PullRequestLabel{Name: label.Name})
		}
	}
	threads, err := a.Client.Threads(ctx, a.Repo, found.ID)
	if err != nil {
		return BranchPullRequest{}, false, fmt.Errorf("read the pull request's comments: %w", err)
	}
	for _, thread := range threads {
		if thread.IsDeleted || thread.Kind() != "" {
			continue
		}
		for _, comment := range thread.Comments {
			if !comment.IsDeleted && comment.CommentType != "system" {
				pr.Comments = append(pr.Comments, PullRequestComment{Body: comment.Content})
			}
		}
	}
	return pr, true, nil
}

func (a AzureDevOpsPullRequests) Comment(ctx context.Context, number int, body string) error {
	return a.Client.PostComment(ctx, a.Repo, number, body)
}

func (a AzureDevOpsPullRequests) AddLabel(ctx context.Context, number int, label string) error {
	return a.Client.AddLabel(ctx, a.Repo, number, label)
}

// CreateLabel does nothing: Azure DevOps makes a tag the first time a pull
// request is given it, and tags have no color or description.
func (AzureDevOpsPullRequests) CreateLabel(context.Context, string, string, string) error { return nil }

func (a AzureDevOpsPullRequests) RemoveLabel(ctx context.Context, number int, label string) error {
	return a.Client.RemoveLabel(ctx, a.Repo, number, label)
}

// OpenPullRequest opens a pull request from branch into base, or retitles and
// rewrites the open one the branch already has. base empty means the
// repository's default branch. It returns the pull request's page.
func OpenPullRequest(ctx context.Context, client *azdo.Client, repo forge.Repo, branch, base, title, description string) (string, bool, error) {
	existing, err := client.BranchPullRequest(ctx, repo, branch)
	if err != nil {
		return "", false, err
	}
	if existing != nil && existing.State() == forge.StateOpen {
		if _, err := client.EditPullRequest(ctx, repo, existing.ID, title, description); err != nil {
			return "", false, err
		}
		return repo.PullRequestURL(existing.ID), false, nil
	}
	if base == "" {
		repository, err := client.Repository(ctx, repo)
		if err != nil {
			return "", false, err
		}
		base = trimHeads(repository.DefaultBranch)
		if base == "" {
			return "", false, fmt.Errorf("%s has no default branch; pass --base", repo)
		}
	}
	created, err := client.CreatePullRequest(ctx, repo, azdo.NewPullRequest{Branch: branch, Base: base, Title: title, Description: description})
	if err != nil {
		return "", false, err
	}
	return repo.PullRequestURL(created.ID), true, nil
}

func trimHeads(ref string) string {
	const heads = "refs/heads/"
	if len(ref) > len(heads) && ref[:len(heads)] == heads {
		return ref[len(heads):]
	}
	return ref
}
