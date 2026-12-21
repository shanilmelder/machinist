package tickets

import (
	"errors"
	"testing"
	"time"
)

func TestMayClaim(t *testing.T) {
	shared := RunnerOwner{}
	private := RunnerOwner{UserID: "alice"}
	shareable := RunnerOwner{UserID: "bob", Shareable: true}
	teamShared := RunnerOwner{UserID: "dave", TeamShared: true}
	both := RunnerOwner{UserID: "dave", Shareable: true, TeamShared: true}
	daveTeams := []string{"team_pw"}
	for _, test := range []struct {
		name       string
		runner     RunnerOwner
		teams      []string
		job        JobOwner
		want       bool
		wantActing string
	}{
		{"a shared runner takes a job with no person", shared, nil, JobOwner{}, true, ""},
		{"a shared runner takes the job of someone without a runner", shared, nil, JobOwner{UserID: "carol"}, true, ""},
		{"a shared runner leaves a job for its owner's runner", shared, nil, JobOwner{UserID: "alice", HasRunner: true}, false, ""},
		{"a private runner takes its owner's job", private, nil, JobOwner{UserID: "alice", HasRunner: true}, true, ""},
		{"a private runner leaves someone else's job", private, nil, JobOwner{UserID: "carol"}, false, ""},
		{"a private runner leaves a job with no person", private, nil, JobOwner{}, false, ""},
		{"a shareable runner takes its owner's job", shareable, nil, JobOwner{UserID: "bob", HasRunner: true}, true, ""},
		{"a shareable runner takes the job of someone without a runner", shareable, nil, JobOwner{UserID: "carol"}, true, ""},
		{"a shareable runner takes a job with no person", shareable, nil, JobOwner{}, true, ""},
		{"a shareable runner leaves a job for its owner's runner", shareable, nil, JobOwner{UserID: "alice", HasRunner: true}, false, ""},
		{"a team runner takes a teammate's job as its owner", teamShared, daveTeams, JobOwner{UserID: "alice", TeamID: "team_pw", HasRunner: true}, true, "dave"},
		{"a team runner takes the job of a teammate without a runner as its owner", teamShared, daveTeams, JobOwner{UserID: "carol", TeamID: "team_pw"}, true, "dave"},
		{"a team runner leaves a teammate's job their own free runner can take", teamShared, daveTeams, JobOwner{UserID: "alice", TeamID: "team_pw", HasRunner: true, RunnerFree: true}, false, ""},
		{"a team runner leaves another team's job", teamShared, daveTeams, JobOwner{UserID: "alice", TeamID: "team_vi", HasRunner: true}, false, ""},
		{"a team runner leaves a job with no team", teamShared, daveTeams, JobOwner{UserID: "alice", HasRunner: true}, false, ""},
		{"a team runner leaves a job with no person", teamShared, daveTeams, JobOwner{}, false, ""},
		{"a team runner takes its owner's job as the owner", teamShared, daveTeams, JobOwner{UserID: "dave", TeamID: "team_pw", HasRunner: true}, true, ""},
		{"a runner shared both ways runs a teammate's job as its owner", both, daveTeams, JobOwner{UserID: "carol", TeamID: "team_pw"}, true, "dave"},
		{"a runner shared both ways runs a stranger's job as the job owner", both, daveTeams, JobOwner{UserID: "carol", TeamID: "team_vi"}, true, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, acting := MayClaim(test.runner, test.teams, test.job)
			if got != test.want || acting != test.wantActing {
				t.Fatalf("MayClaim(%+v, %v, %+v) = %t, %q, want %t, %q", test.runner, test.teams, test.job, got, acting, test.want, test.wantActing)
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
	if err := store.SetRunnerTeamShared(ctx, "alice-pc", "usr_bob", true); !errors.Is(err, ErrNotYourRunner) {
		t.Fatalf("bob shared alice's runner with his teams: %v", err)
	}
	if err := store.SetRunnerTeamShared(ctx, "alice-pc", "usr_alice", true); err != nil {
		t.Fatal(err)
	}
	runners, err := store.UserRunners(ctx, "usr_alice")
	if err != nil || len(runners) != 1 || runners[0].Name != "alice-pc" || runners[0].Shareable || !runners[0].TeamShared {
		t.Fatalf("UserRunners = %+v, %v", runners, err)
	}
	if owner, _ := store.RunnerOwnership(ctx, "alice-pc"); owner != (RunnerOwner{UserID: "usr_alice", TeamShared: true}) {
		t.Fatalf("after sharing with her teams, owner = %+v", owner)
	}
	// Regenerating keeps the runner shared with its owner's teams.
	if _, _, err := store.RegenerateTokenWithID(ctx, "alice-pc"); err != nil {
		t.Fatal(err)
	}
	if owner, _ := store.RunnerOwnership(ctx, "alice-pc"); !owner.TeamShared {
		t.Fatalf("after regenerate, owner = %+v", owner)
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

func TestClaimRunAsRecordsWhoTheRunActsAs(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	ticket, _, err := store.CreateTicket(ctx, NewTicket{Source: "api", Repo: "owner/repo", Title: "Title", Body: "Body", Agent: "default", CreatedBy: "alice", OwnerUserID: "usr_alice", SourceKey: "acting"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.QueueRun(ctx, ticket.ID, "steps"); err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimRunAs(ctx, "dave-pc", []string{"steps"}, store.now().Add(time.Hour), func(Ticket) (bool, string) { return true, "usr_dave" })
	if err != nil || claim == nil {
		t.Fatalf("ClaimRunAs = %+v, %v", claim, err)
	}
	if claim.Run.ActingUserID != "usr_dave" {
		t.Fatalf("claimed run acts as %q, want usr_dave", claim.Run.ActingUserID)
	}
	run, err := store.Run(ctx, claim.Run.ID)
	if err != nil || run.ActingUserID != "usr_dave" || run.Runner != "dave-pc" {
		t.Fatalf("stored run = %+v, %v", run, err)
	}
}
