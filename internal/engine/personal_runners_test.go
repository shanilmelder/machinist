package engine

import (
	"context"
	"errors"
	"testing"

	"github.com/owainlewis/machinist/internal/tickets"
)

// ownedTicket queues a job that belongs to owner ("" for no one).
func ownedTicket(t *testing.T, e *Engine, key, owner string) tickets.Ticket {
	t.Helper()
	ticket, _, err := e.Store.CreateTicket(t.Context(), tickets.NewTicket{Source: "api", Repo: "owner/repo", Title: key, Body: "THE REQUEST", Agent: "default", CreatedBy: "someone", OwnerUserID: owner, SourceKey: "key:" + key})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	return ticket
}

// takes reports which ticket the runner is given, or "" for none.
func takes(t *testing.T, e *Engine, name string, owner tickets.RunnerOwner) string {
	t.Helper()
	request, err := e.Assign(t.Context(), name, owner, []string{"steps"}, nil, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if request == nil {
		return ""
	}
	run, err := e.Store.Run(t.Context(), request.RunID)
	if err != nil {
		t.Fatal(err)
	}
	return run.TicketID
}

func TestAssignKeepsAPersonsJobsOnTheirOwnRunner(t *testing.T) {
	e := newEngine(t)
	ctx := t.Context()
	alice := tickets.RunnerOwner{UserID: "usr_alice"}
	bob := tickets.RunnerOwner{UserID: "usr_bob", Shareable: true}
	for name, owner := range map[string]tickets.RunnerOwner{"alice-pc": alice, "bob-pc": bob} {
		if _, err := e.Store.CreateOwnedToken(ctx, tickets.NewToken{Name: name, Role: tickets.RoleRunner, OwnerUserID: owner.UserID, Shareable: owner.Shareable}); err != nil {
			t.Fatal(err)
		}
	}
	job := ownedTicket(t, e, "alice-job", "usr_alice")

	// Alice has a runner, so her job waits for it, even while it is offline:
	// neither a shared runner nor Bob's shareable one takes it.
	if got := takes(t, e, "shared", tickets.RunnerOwner{}); got != "" {
		t.Fatalf("shared runner took %s; want nothing", got)
	}
	if got := takes(t, e, "bob-pc", bob); got != "" {
		t.Fatalf("bob's runner took %s; want nothing", got)
	}
	if got := takes(t, e, "alice-pc", alice); got != job.ID {
		t.Fatalf("alice's runner took %q; want %s", got, job.ID)
	}
}

func TestAssignLetsAShareableRunnerHelpPeopleWithoutOne(t *testing.T) {
	e := newEngine(t)
	ctx := t.Context()
	alice := tickets.RunnerOwner{UserID: "usr_alice"}
	bob := tickets.RunnerOwner{UserID: "usr_bob", Shareable: true}
	for name, owner := range map[string]tickets.RunnerOwner{"alice-pc": alice, "bob-pc": bob} {
		if _, err := e.Store.CreateOwnedToken(ctx, tickets.NewToken{Name: name, Role: tickets.RoleRunner, OwnerUserID: owner.UserID, Shareable: owner.Shareable}); err != nil {
			t.Fatal(err)
		}
	}
	// Carol has no runner of her own.
	carols := ownedTicket(t, e, "carol-job", "usr_carol")

	if got := takes(t, e, "alice-pc", alice); got != "" {
		t.Fatalf("alice's private runner took %s; want nothing", got)
	}
	if got := takes(t, e, "bob-pc", bob); got != carols.ID {
		t.Fatalf("bob's shareable runner took %q; want carol's job %s", got, carols.ID)
	}
}

func TestAssignGivesJobsWithNoPersonToSharedRunners(t *testing.T) {
	e := newEngine(t)
	alice := tickets.RunnerOwner{UserID: "usr_alice"}
	if _, err := e.Store.CreateOwnedToken(t.Context(), tickets.NewToken{Name: "alice-pc", Role: tickets.RoleRunner, OwnerUserID: alice.UserID}); err != nil {
		t.Fatal(err)
	}
	scheduled := ownedTicket(t, e, "scheduled-job", "")

	if got := takes(t, e, "alice-pc", alice); got != "" {
		t.Fatalf("alice's private runner took %s; want nothing", got)
	}
	if got := takes(t, e, "shared", tickets.RunnerOwner{}); got != scheduled.ID {
		t.Fatalf("shared runner took %q; want %s", got, scheduled.ID)
	}
}

// teamRunners sets up a Platform team of Alice and Dave, and Erin in Video.
// Alice has a runner of her own, alice-pc. Dave and Erin share theirs with
// their teams. A job's token names the person it was made for.
type teamRunners struct {
	e                 *Engine
	alice, dave, erin tickets.User
	platform          tickets.Team
	daveOwner         tickets.RunnerOwner
	erinOwner         tickets.RunnerOwner
	aliceOwner        tickets.RunnerOwner
}

func newTeamRunners(t *testing.T) *teamRunners {
	t.Helper()
	e := newEngine(t)
	ctx := t.Context()
	e.GitHubToken = func(_ context.Context, owner, _ string) (string, error) { return "token-for-" + owner, nil }
	f := &teamRunners{e: e}
	f.alice, f.dave, f.erin = member(t, e.Store, "alice"), member(t, e.Store, "dave"), member(t, e.Store, "erin")
	f.platform = team(t, e.Store, "Platform", "team-pw", f.alice, f.dave)
	team(t, e.Store, "Video", "team-vi", f.erin)
	f.aliceOwner = tickets.RunnerOwner{UserID: f.alice.ID}
	f.daveOwner = tickets.RunnerOwner{UserID: f.dave.ID, TeamShared: true}
	f.erinOwner = tickets.RunnerOwner{UserID: f.erin.ID, TeamShared: true}
	for name, owner := range map[string]tickets.RunnerOwner{"alice-pc": f.aliceOwner, "dave-pc": f.daveOwner, "erin-pc": f.erinOwner} {
		if _, err := e.Store.CreateOwnedToken(ctx, tickets.NewToken{Name: name, Role: tickets.RoleRunner, OwnerUserID: owner.UserID, TeamShared: owner.TeamShared}); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// job queues a Platform job of Alice's.
func (f *teamRunners) job(t *testing.T, key string) tickets.Ticket {
	t.Helper()
	ticket, _, err := f.e.Store.CreateTicket(t.Context(), tickets.NewTicket{Source: "api", Repo: "owner/repo", Title: key, Body: "THE REQUEST", Agent: "default", CreatedBy: "alice", OwnerUserID: f.alice.ID, TeamID: f.platform.ID, SourceKey: "key:" + key})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	return ticket
}

// online says a runner asked for work just now, with slots slots.
func (f *teamRunners) online(t *testing.T, name string, slots int) {
	t.Helper()
	if err := f.e.Store.RecordRunner(t.Context(), name, "local", []string{"steps"}, nil, slots, true, nil); err != nil {
		t.Fatal(err)
	}
}

func member(t *testing.T, store *tickets.Store, login string) tickets.User {
	t.Helper()
	if _, _, err := store.CreateInvite(t.Context(), tickets.UserRoleMember, login, "", "test"); err != nil {
		t.Fatal(err)
	}
	result, err := store.ResolveGitHubLogin(t.Context(), tickets.GitHubProfile{ID: "id-" + login, Login: login}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return result.User
}

func team(t *testing.T, store *tickets.Store, name, label string, members ...tickets.User) tickets.Team {
	t.Helper()
	ctx := t.Context()
	created, err := store.CreateTeam(ctx, tickets.NewTeam{Name: name, Label: label})
	if err != nil {
		t.Fatal(err)
	}
	for _, person := range members {
		if created, err = store.AddTeamMember(ctx, created.ID, person.ID, "test"); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetTeamsEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	return created
}

func TestAssignRunsATeammatesJobOnASharedRunnerAsItsOwner(t *testing.T) {
	f := newTeamRunners(t)
	ctx := t.Context()
	job := f.job(t, "alice-job")

	// Alice's runner is offline, so Dave's runner, shared with Platform,
	// takes her job, and runs it with Dave's accounts, not hers.
	request, err := f.e.Assign(ctx, "dave-pc", f.daveOwner, []string{"steps"}, nil, false, nil, nil)
	if err != nil || request == nil || request.TicketID != job.ID {
		t.Fatalf("dave's runner got %+v, %v; want alice's job", request, err)
	}
	if want := "token-for-" + f.dave.ID; request.GitHubToken != want {
		t.Fatalf("token = %q, want %q", request.GitHubToken, want)
	}
	run, err := f.e.Store.Run(ctx, request.RunID)
	if err != nil || run.ActingUserID != f.dave.ID {
		t.Fatalf("run acts as %q, %v; want dave", run.ActingUserID, err)
	}
	// A new token for the run is Dave's too.
	if token, err := f.e.RunToken(ctx, request.RunID); err != nil || token != "token-for-"+f.dave.ID {
		t.Fatalf("RunToken = %q, %v; want dave's", token, err)
	}
}

func TestAssignLeavesATeammatesJobToTheirOwnFreeRunner(t *testing.T) {
	f := newTeamRunners(t)
	job := f.job(t, "alice-job")
	f.online(t, "alice-pc", 1)

	if got := takes(t, f.e, "dave-pc", f.daveOwner); got != "" {
		t.Fatalf("dave's runner took %s while alice's was free; want nothing", got)
	}
	request, err := f.e.Assign(t.Context(), "alice-pc", f.aliceOwner, []string{"steps"}, nil, false, nil, nil)
	if err != nil || request == nil || request.TicketID != job.ID {
		t.Fatalf("alice's runner got %+v, %v; want her job", request, err)
	}
	if want := "token-for-" + f.alice.ID; request.GitHubToken != want {
		t.Fatalf("token = %q, want alice's own %q", request.GitHubToken, want)
	}
}

func TestAssignGivesABusyTeammatesJobToASharedRunner(t *testing.T) {
	f := newTeamRunners(t)
	first := f.job(t, "alice-first")
	f.online(t, "alice-pc", 1)
	if got := takes(t, f.e, "alice-pc", f.aliceOwner); got != first.ID {
		t.Fatalf("alice's runner took %q; want %s", got, first.ID)
	}
	second := f.job(t, "alice-second")

	// Alice's one slot is busy, so her second job goes to Dave's runner.
	if got := takes(t, f.e, "dave-pc", f.daveOwner); got != second.ID {
		t.Fatalf("dave's runner took %q; want %s", got, second.ID)
	}
}

func TestAssignKeepsTeamRunnersToTheirTeams(t *testing.T) {
	f := newTeamRunners(t)
	f.job(t, "alice-job")

	if got := takes(t, f.e, "erin-pc", f.erinOwner); got != "" {
		t.Fatalf("erin's Video runner took Platform job %s; want nothing", got)
	}
	// Without sharing, Dave's runner keeps to his own jobs.
	if got := takes(t, f.e, "dave-pc", tickets.RunnerOwner{UserID: f.dave.ID}); got != "" {
		t.Fatalf("dave's unshared runner took %s; want nothing", got)
	}
}

func TestAssignNeedsAccountsToRunAsTheRunnersOwner(t *testing.T) {
	f := newTeamRunners(t)
	job := f.job(t, "alice-job")
	f.e.CanAct = func(_ context.Context, userID, _ string) error {
		if userID == f.dave.ID {
			return errors.New("dave has no token for this organization")
		}
		return nil
	}
	if got := takes(t, f.e, "dave-pc", f.daveOwner); got != "" {
		t.Fatalf("dave's runner took %s without accounts to run it as dave; want nothing", got)
	}
	f.e.CanAct = nil
	if got := takes(t, f.e, "dave-pc", f.daveOwner); got != job.ID {
		t.Fatalf("dave's runner took %q; want %s", got, job.ID)
	}
}
