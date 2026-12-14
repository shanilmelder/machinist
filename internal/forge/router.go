package forge

import (
	"context"
	"fmt"
)

// Router is a Forge that sends each call to the host of the repository it
// names, and keeps the host's Class with every error it returns.
type Router struct {
	hosts map[Provider]Forge
}

// NewRouter routes to hosts. A host left nil is not routed to, and a call for
// one of its repositories fails.
func NewRouter(hosts map[Provider]Forge) *Router {
	router := &Router{hosts: map[Provider]Forge{}}
	for provider, host := range hosts {
		if host != nil {
			router.hosts[provider] = host
		}
	}
	return router
}

// Host returns the host that holds repository.
func (r *Router) Host(repository string) (Forge, error) {
	provider := ProviderOf(repository)
	host, ok := r.hosts[provider]
	if !ok {
		return nil, &Failure{Err: fmt.Errorf("%s: Machinist is not set up for %s", repository, provider), Class: Class{Permanent: true}}
	}
	return host, nil
}

func (r *Router) FindPR(ctx context.Context, repository, branch string) (*PR, error) {
	host, err := r.Host(repository)
	if err != nil {
		return nil, err
	}
	pr, err := host.FindPR(ctx, repository, branch)
	return pr, classify(host, err)
}

func (r *Router) PullRequest(ctx context.Context, repository string, number int) (PullRequest, error) {
	host, err := r.Host(repository)
	if err != nil {
		return PullRequest{}, err
	}
	pr, err := host.PullRequest(ctx, repository, number)
	return pr, classify(host, err)
}

func (r *Router) Checks(ctx context.Context, repository string, number int) ([]Check, error) {
	host, err := r.Host(repository)
	if err != nil {
		return nil, err
	}
	checks, err := host.Checks(ctx, repository, number)
	return checks, classify(host, err)
}

func (r *Router) Merge(ctx context.Context, repository string, number int, head string) (string, error) {
	host, err := r.Host(repository)
	if err != nil {
		return "", err
	}
	sha, err := host.Merge(ctx, repository, number, head)
	return sha, classify(host, err)
}

func (r *Router) UpdateBranch(ctx context.Context, repository string, number int) error {
	host, err := r.Host(repository)
	if err != nil {
		return err
	}
	return classify(host, host.UpdateBranch(ctx, repository, number))
}

func (r *Router) Reviews(ctx context.Context, repository string, number int) ([]Review, error) {
	host, err := r.Host(repository)
	if err != nil {
		return nil, err
	}
	reviews, err := host.Reviews(ctx, repository, number)
	return reviews, classify(host, err)
}

func (r *Router) Comment(ctx context.Context, repository string, number int, body string) error {
	host, err := r.Host(repository)
	if err != nil {
		return err
	}
	return classify(host, host.Comment(ctx, repository, number, body))
}

// Classify reads the Class the Router kept with err.
func (r *Router) Classify(err error) Class {
	class, _ := classOf(err)
	return class
}

// classify keeps host's Class with err. An error that already carries one,
// such as a TransientError's, keeps it too.
func classify(host Forge, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := classOf(err); ok {
		return err
	}
	return &Failure{Err: err, Class: host.Classify(err)}
}
