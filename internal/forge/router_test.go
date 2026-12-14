package forge

import (
	"context"
	"errors"
	"testing"
)

// fakeHost answers every call with err and remembers the repositories asked
// about.
type fakeHost struct {
	err   error
	class Class
	asked []string
}

func (f *fakeHost) note(repository string) error {
	f.asked = append(f.asked, repository)
	return f.err
}

func (f *fakeHost) FindPR(_ context.Context, repository, _ string) (*PR, error) {
	if err := f.note(repository); err != nil {
		return nil, err
	}
	return &PR{Number: 1}, nil
}

func (f *fakeHost) PullRequest(_ context.Context, repository string, _ int) (PullRequest, error) {
	return PullRequest{}, f.note(repository)
}

func (f *fakeHost) Checks(_ context.Context, repository string, _ int) ([]Check, error) {
	return nil, f.note(repository)
}

func (f *fakeHost) Merge(_ context.Context, repository string, _ int, _ string) (string, error) {
	return "", f.note(repository)
}

func (f *fakeHost) UpdateBranch(_ context.Context, repository string, _ int) error {
	return f.note(repository)
}

func (f *fakeHost) Reviews(_ context.Context, repository string, _ int) ([]Review, error) {
	return nil, f.note(repository)
}

func (f *fakeHost) Comment(_ context.Context, repository string, _ int, _ string) error {
	return f.note(repository)
}

func (f *fakeHost) Classify(error) Class { return f.class }

func TestRouterSendsEachRepositoryToItsHost(t *testing.T) {
	github, azure := &fakeHost{}, &fakeHost{}
	router := NewRouter(map[Provider]Forge{GitHub: github, AzureDevOps: azure})
	ctx := t.Context()
	if _, err := router.FindPR(ctx, "owner/repo", "branch"); err != nil {
		t.Fatal(err)
	}
	if err := router.Comment(ctx, "dev.azure.com/org/project/repo", 1, "hi"); err != nil {
		t.Fatal(err)
	}
	if len(github.asked) != 1 || github.asked[0] != "owner/repo" {
		t.Errorf("GitHub was asked about %v", github.asked)
	}
	if len(azure.asked) != 1 || azure.asked[0] != "dev.azure.com/org/project/repo" {
		t.Errorf("Azure DevOps was asked about %v", azure.asked)
	}
}

func TestRouterRefusesAHostItWasNotGiven(t *testing.T) {
	router := NewRouter(map[Provider]Forge{GitHub: &fakeHost{}, AzureDevOps: nil})
	_, err := router.FindPR(t.Context(), "dev.azure.com/org/project/repo", "branch")
	if err == nil || !IsPermanent(err) || IsTransient(err) {
		t.Fatalf("err = %v, want a permanent failure", err)
	}
}

func TestRouterKeepsTheHostsClassAndError(t *testing.T) {
	hostErr := errors.New("API rate limit exceeded")
	host := &fakeHost{err: hostErr, class: Class{RateLimit: true, Transient: true}}
	router := NewRouter(map[Provider]Forge{GitHub: host})
	_, err := router.Checks(t.Context(), "owner/repo", 3)
	if !errors.Is(err, hostErr) || err.Error() != hostErr.Error() {
		t.Fatalf("err = %v, want the host's own error", err)
	}
	if !IsRateLimit(err) || !IsTransient(err) || IsPermanent(err) || IsNotFound(err) {
		t.Fatalf("class = %+v, want the host's", router.Classify(err))
	}
	wrapped := errors.Join(errors.New("job 1"), err)
	if !IsRateLimit(wrapped) {
		t.Fatal("a wrapped failure lost its class")
	}
}

func TestRouterLeavesATransientErrorFindable(t *testing.T) {
	refusal := &TransientError{Err: errors.New("timed out")}
	router := NewRouter(map[Provider]Forge{GitHub: &fakeHost{err: refusal, class: Class{Transient: true}}})
	_, err := router.Merge(t.Context(), "owner/repo", 3, "abc")
	var transient *TransientError
	if !errors.As(err, &transient) || !IsTransient(err) {
		t.Fatalf("err = %T %v, want a TransientError", err, err)
	}
}

func TestOwnerTravelsInTheContext(t *testing.T) {
	ctx := t.Context()
	if ForOwner(ctx, "") != ctx || OwnerOf(ctx) != "" {
		t.Fatal("an empty owner changed the context")
	}
	if got := OwnerOf(ForOwner(ctx, "user-1")); got != "user-1" {
		t.Fatalf("OwnerOf = %q", got)
	}
}
