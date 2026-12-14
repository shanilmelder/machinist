package engine

import (
	"context"
	"testing"

	"github.com/owainlewis/machinist/internal/ghclient"
	"github.com/owainlewis/machinist/internal/tickets"
)

func newOwnedIssueTicket(t *testing.T, e *Engine, owner string) tickets.Ticket {
	t.Helper()
	ticket, _, err := e.Store.CreateTicket(t.Context(), tickets.NewTicket{Source: "github", Repo: "owner/repo", IssueNumber: 3, Title: "Title", Body: "THE REQUEST", Agent: "default", CreatedBy: "alice", OwnerUserID: owner, SourceKey: "github:comment:" + t.Name()})
	if err != nil {
		t.Fatal(err)
	}
	return ticket
}

// A job's token and commit author come from its owner's GitHub App, so the
// engine names the owner when it asks for them.
func TestAssignAsksForTheJobOwnersTokenAndIdentity(t *testing.T) {
	e := newEngine(t)
	var tokenFor, identityFor string
	e.GitHubToken = func(_ context.Context, owner, _ string) (string, error) {
		tokenFor = owner
		return "ghs_alice", nil
	}
	e.Identity = func(_ context.Context, owner, _ string) (string, string, error) {
		identityFor = owner
		return "alice-machinist[bot]", "2+alice-machinist[bot]@users.noreply.github.com", nil
	}
	newOwnedIssueTicket(t, e, "user-alice")
	request := assignRun(t, e)
	if tokenFor != "user-alice" || identityFor != "user-alice" {
		t.Fatalf("token for %q, identity for %q", tokenFor, identityFor)
	}
	if request.GitHubToken != "ghs_alice" || request.GitName != "alice-machinist[bot]" {
		t.Fatalf("token = %q, author = %q", request.GitHubToken, request.GitName)
	}
}

// When no app serves a job, its run uses the runner's GH_TOKEN and commits
// as the handle, as on a control plane with no app at all.
func TestAssignFallsBackToTheRunnerWhenNoAppServesTheJob(t *testing.T) {
	e := newEngine(t)
	e.GitHubToken = func(context.Context, string, string) (string, error) { return "", ErrNoGitHubApp }
	e.Identity = func(context.Context, string, string) (string, string, error) { return "", "", ErrNoGitHubApp }
	ticket := newTicket(t, e, "api")
	request := assignRun(t, e)
	if request.GitHubToken != "" || request.GitName != "machinist-bot" || request.GitEmail != BotEmail("machinist-bot") {
		t.Fatalf("token = %q, author = %q <%s>", request.GitHubToken, request.GitName, request.GitEmail)
	}
	if got := state(t, e, ticket.ID); got == tickets.StateFailed {
		t.Fatalf("state = %s", got)
	}
}

func TestRunTokenNamesTheJobOwner(t *testing.T) {
	e := newEngine(t)
	var asked []string
	e.GitHubToken = func(_ context.Context, owner, _ string) (string, error) {
		asked = append(asked, owner)
		return "ghs_" + owner, nil
	}
	newOwnedIssueTicket(t, e, "user-alice")
	request := assignRun(t, e)
	token, err := e.RunToken(t.Context(), request.RunID)
	if err != nil || token != "ghs_user-alice" {
		t.Fatalf("token = %q, err = %v", token, err)
	}
}

// The control plane's own GitHub calls for a job carry its owner, so they use
// the owner's app too.
func TestGitHubCallsForAJobCarryItsOwner(t *testing.T) {
	e := newEngine(t)
	var posted, found string
	e.Post = func(ctx context.Context, _ string, _ int, _ string) error {
		posted = ghclient.OwnerOf(ctx)
		return nil
	}
	e.FindPR = func(ctx context.Context, _, _ string) (*PR, error) {
		found = ghclient.OwnerOf(ctx)
		return &PR{Number: 42}, nil
	}
	ticket := newOwnedIssueTicket(t, e, "user-alice")
	if err := e.Deliver(t.Context()); err != nil {
		t.Fatal(err)
	}
	prReady(t, e, ticket)
	if err := e.CheckPRs(t.Context()); err != nil {
		t.Fatal(err)
	}
	if posted != "user-alice" || found != "user-alice" {
		t.Fatalf("posted for %q, found the PR for %q", posted, found)
	}
}

func TestForOwnerLeavesAJobWithNoOwnerAlone(t *testing.T) {
	ctx := t.Context()
	if ghclient.ForOwner(ctx, "") != ctx || ghclient.OwnerOf(ctx) != "" {
		t.Fatal("an empty owner changed the context")
	}
}
