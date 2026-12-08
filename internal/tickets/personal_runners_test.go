package tickets

import (
	"errors"
	"testing"
)

func TestMayClaim(t *testing.T) {
	shared := RunnerOwner{}
	private := RunnerOwner{UserID: "alice"}
	shareable := RunnerOwner{UserID: "bob", Shareable: true}
	for _, test := range []struct {
		name           string
		runner         RunnerOwner
		ticketOwner    string
		ownerHasRunner bool
		want           bool
	}{
		{"a shared runner takes a job with no person", shared, "", false, true},
		{"a shared runner takes the job of someone without a runner", shared, "carol", false, true},
		{"a shared runner leaves a job for its owner's runner", shared, "alice", true, false},
		{"a private runner takes its owner's job", private, "alice", true, true},
		{"a private runner leaves someone else's job", private, "carol", false, false},
		{"a private runner leaves a job with no person", private, "", false, false},
		{"a shareable runner takes its owner's job", shareable, "bob", true, true},
		{"a shareable runner takes the job of someone without a runner", shareable, "carol", false, true},
		{"a shareable runner takes a job with no person", shareable, "", false, true},
		{"a shareable runner leaves a job for its owner's runner", shareable, "alice", true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := MayClaim(test.runner, test.ticketOwner, test.ownerHasRunner); got != test.want {
				t.Fatalf("MayClaim(%+v, %q, %t) = %t, want %t", test.runner, test.ticketOwner, test.ownerHasRunner, got, test.want)
			}
		})
	}
}

func TestPersonalRunnerTokens(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	if _, err := store.CreateOwnedToken(ctx, NewToken{Name: "alice-pc", Role: RoleRunner, OwnerUserID: "usr_alice", Shareable: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateToken(ctx, "shared", RoleRunner); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateOwnedToken(ctx, NewToken{Name: "alice-api", Role: RoleOperator, OwnerUserID: "usr_alice"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateOwnedToken(ctx, NewToken{Name: "bad", Role: RoleOperator, Shareable: true}); err == nil {
		t.Fatal("made a shareable operator token")
	}

	owner, err := store.RunnerOwnership(ctx, "alice-pc")
	if err != nil || owner != (RunnerOwner{UserID: "usr_alice", Shareable: true}) {
		t.Fatalf("RunnerOwnership(alice-pc) = %+v, %v", owner, err)
	}
	if owner, err := store.RunnerOwnership(ctx, "shared"); err != nil || owner != (RunnerOwner{}) {
		t.Fatalf("RunnerOwnership(shared) = %+v, %v", owner, err)
	}
	// An API token makes no one a runner owner.
	users, err := store.UsersWithRunners(ctx)
	if err != nil || len(users) != 1 || !users["usr_alice"] {
		t.Fatalf("UsersWithRunners = %v, %v", users, err)
	}

	// Regenerating keeps who the runner belongs to.
	if _, _, err := store.RegenerateTokenWithID(ctx, "alice-pc"); err != nil {
		t.Fatal(err)
	}
	if owner, _ := store.RunnerOwnership(ctx, "alice-pc"); owner != (RunnerOwner{UserID: "usr_alice", Shareable: true}) {
		t.Fatalf("after regenerate, owner = %+v", owner)
	}

	// Only the owner may change or remove their runner.
	if err := store.SetRunnerShareable(ctx, "alice-pc", "usr_bob", false); !errors.Is(err, ErrNotYourRunner) {
		t.Fatalf("bob changed alice's runner: %v", err)
	}
	if err := store.RevokeUserRunner(ctx, "shared", "usr_alice"); !errors.Is(err, ErrNotYourRunner) {
		t.Fatalf("alice removed the shared runner: %v", err)
	}
	if err := store.RevokeUserRunner(ctx, "alice-api", "usr_alice"); !errors.Is(err, ErrNotYourRunner) {
		t.Fatalf("alice removed an API token as a runner: %v", err)
	}
	if err := store.SetRunnerShareable(ctx, "alice-pc", "usr_alice", false); err != nil {
		t.Fatal(err)
	}
	runners, err := store.UserRunners(ctx, "usr_alice")
	if err != nil || len(runners) != 1 || runners[0].Name != "alice-pc" || runners[0].Shareable {
		t.Fatalf("UserRunners = %+v, %v", runners, err)
	}
	if err := store.RevokeUserRunner(ctx, "alice-pc", "usr_alice"); err != nil {
		t.Fatal(err)
	}
	if users, _ := store.UsersWithRunners(ctx); len(users) != 0 {
		t.Fatalf("after removing her runner, UsersWithRunners = %v", users)
	}
}

func TestTicketKeepsItsOwner(t *testing.T) {
	store := openStore(t)
	ticket, _, err := store.CreateTicket(t.Context(), NewTicket{Source: "api", Repo: "owner/repo", Title: "Title", Body: "Body", Agent: "default", CreatedBy: "alice", OwnerUserID: "usr_alice", SourceKey: "owned"})
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Ticket(t.Context(), ticket.ID)
	if err != nil || loaded.OwnerUserID != "usr_alice" {
		t.Fatalf("owner = %q, %v", loaded.OwnerUserID, err)
	}
}
