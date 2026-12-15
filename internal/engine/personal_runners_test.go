package engine

import (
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
