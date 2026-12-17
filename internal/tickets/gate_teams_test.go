package tickets

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/protocol"
)

// planTeamsFixture is a store with teams on, an AP team with alice and a VI
// team with victor, and a plan job of AP's, which carol started.
type planTeamsFixture struct {
	store  *Store
	ap, vi Team
	plan   Ticket
}

func newPlanTeamsFixture(t *testing.T) planTeamsFixture {
	t.Helper()
	store := openStore(t)
	ctx := t.Context()
	if err := store.SetTeamsEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	addUser(t, store, "u_alice", "alice", UserRoleMember)
	addUser(t, store, "u_victor", "victor", UserRoleMember)
	addUser(t, store, "u_carol", "carol", UserRoleMember)
	addUser(t, store, "u_admin", "admin", UserRoleAdmin)
	ap, err := store.CreateTeam(ctx, NewTeam{Name: "AP", Label: "team-ap"})
	if err != nil {
		t.Fatal(err)
	}
	vi, err := store.CreateTeam(ctx, NewTeam{Name: "VI", Label: "team-vi"})
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range []struct{ team, user string }{{ap.ID, "u_alice"}, {ap.ID, "u_carol"}, {vi.ID, "u_victor"}} {
		if _, err := store.AddTeamMember(ctx, member.team, member.user, "admin"); err != nil {
			t.Fatal(err)
		}
	}
	newTicket := request("api:plan")
	newTicket.TeamID, newTicket.OwnerUserID = ap.ID, "u_carol"
	plan, created, err := store.CreateTicket(ctx, newTicket)
	if err != nil || !created {
		t.Fatalf("created = %v, err = %v", created, err)
	}
	return planTeamsFixture{store: store, ap: ap, vi: vi, plan: plan}
}

// pauseAtPlanGate runs the plan to its gate, with plan-summary saying its
// tasks are for teams. A step that ran an agent says so too, and counts for
// nothing.
func (f planTeamsFixture) pauseAtPlanGate(t *testing.T, teams string) Ticket {
	t.Helper()
	store := f.store
	run, err := store.QueueRun(t.Context(), f.plan.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimRun(t.Context(), "runner-1", []string{protocol.StepsHarness}, store.now().Add(time.Hour), func(candidate Ticket) bool { return candidate.ID == f.plan.ID })
	if err != nil || claim == nil {
		t.Fatalf("claim = %+v, err = %v", claim, err)
	}
	gate := Gate{Step: "approve-plan", Message: "File these tasks?"}
	updated, _, err := store.CompleteRun(t.Context(), RunCompletion{
		RunID:      run.ID,
		Status:     RunWaiting,
		Checkpoint: &protocol.Checkpoint{FailedStep: gate.Step, HeadSHA: "deadbeef", BaseRef: "origin/main"},
		Stages: []protocol.StageResult{
			{Name: "plan", Kind: "agent", State: RunSucceeded, Agents: []protocol.Agent{{Name: "planner"}}, Outputs: map[string]string{protocol.PlanTeamsOutput: "team-ap"}},
			{Name: "plan-summary", Kind: "step", State: RunSucceeded, Outputs: map[string]string{protocol.PlanTeamsOutput: teams}},
			{Name: gate.Step, Kind: "gate", State: RunWaiting},
		},
	}, func(Ticket, string) Transition { g := gate; return Transition{State: StateWaiting, Gate: &g} })
	if err != nil || updated.State != StateWaiting {
		t.Fatalf("CompleteRun = %+v, %v", updated, err)
	}
	return updated
}

func member(name, user string, teams ...string) GateApprover {
	return GateApprover{Name: name, UserID: user, TeamIDs: teams}
}

func TestAPlanGateWaitsForAPersonOfEachTeam(t *testing.T) {
	f := newPlanTeamsFixture(t)
	ctx := t.Context()
	waiting := f.pauseAtPlanGate(t, "team-ap,Team-VI")
	if waiting.Gate == nil || len(waiting.Gate.Teams) != 2 || waiting.Gate.Teams[0] != f.ap.ID || waiting.Gate.Teams[1] != f.vi.ID {
		t.Fatalf("gate teams = %+v, want AP then VI", waiting.Gate)
	}
	if len(waiting.PlanTeamIDs) != 1 || waiting.PlanTeamIDs[0] != f.vi.ID {
		t.Fatalf("plan teams = %v, want VI, the other team", waiting.PlanTeamIDs)
	}

	var notInTeam NotGateTeamError
	if _, err := f.store.ApproveGateFor(ctx, f.plan.ID, member("outsider", "u_x"), "", "file-issues"); !errors.As(err, &notInTeam) || len(notInTeam.Teams) != 2 {
		t.Fatalf("an outsider's approval = %v, want NotGateTeamError naming both teams", err)
	}

	partial, err := f.store.ApproveGateFor(ctx, f.plan.ID, member("alice", "u_alice", f.ap.ID), "fine for AP", "file-issues")
	if err != nil || partial.State != StateWaiting {
		t.Fatalf("AP's approval = %+v, %v; want it still waiting", partial.State, err)
	}
	status, err := f.store.GateTeams(ctx, partial)
	if err != nil || len(status) != 2 || status[0].ApprovedBy != "alice" || status[0].Name != "AP" || status[1].ApprovedBy != "" {
		t.Fatalf("gate teams = %+v, %v", status, err)
	}
	// Approving twice for the same team changes nothing.
	if again, err := f.store.ApproveGateFor(ctx, f.plan.ID, member("carol", "u_carol", f.ap.ID), "", "file-issues"); err != nil || again.State != StateWaiting {
		t.Fatalf("a second AP approval = %+v, %v", again.State, err)
	}

	approved, err := f.store.ApproveGateFor(ctx, f.plan.ID, member("victor", "u_victor", f.vi.ID), "", "file-issues")
	if err != nil || approved.State != StateWorking || approved.Gate == nil || approved.Gate.Decision != GateDecisionApproved || approved.Gate.DecidedBy != "victor" {
		t.Fatalf("VI's approval = %+v, %v; want the gate open", approved, err)
	}
	if len(approved.Gate.Teams) != 0 {
		t.Fatalf("an open gate still needs %v", approved.Gate.Teams)
	}
}

func TestAnAdminApprovesAPlanGateForEveryTeam(t *testing.T) {
	f := newPlanTeamsFixture(t)
	f.pauseAtPlanGate(t, "team-ap,team-vi")
	approved, err := f.store.ApproveGateFor(t.Context(), f.plan.ID, GateApprover{Name: "admin", UserID: "u_admin", Admin: true}, "", "file-issues")
	if err != nil || approved.State != StateWorking {
		t.Fatalf("admin's approval = %+v, %v", approved.State, err)
	}
}

func TestAPersonOfEveryTeamApprovesForAllOfThem(t *testing.T) {
	f := newPlanTeamsFixture(t)
	f.pauseAtPlanGate(t, "team-ap,team-vi")
	approved, err := f.store.ApproveGateFor(t.Context(), f.plan.ID, member("both", "u_both", f.vi.ID, f.ap.ID), "", "file-issues")
	if err != nil || approved.State != StateWorking {
		t.Fatalf("approval = %+v, %v", approved.State, err)
	}
}

func TestAGateOfNoTeamsTakesAnyonesApproval(t *testing.T) {
	f := newPlanTeamsFixture(t)
	f.pauseAtPlanGate(t, "")
	approved, err := f.store.ApproveGateFor(t.Context(), f.plan.ID, member("outsider", "u_x"), "", "file-issues")
	if err != nil || approved.State != StateWorking {
		t.Fatalf("approval = %+v, %v", approved.State, err)
	}
}

func TestConcurrentTeamApprovalsOpenTheGateOnce(t *testing.T) {
	f := newPlanTeamsFixture(t)
	f.pauseAtPlanGate(t, "team-ap,team-vi")
	var wg sync.WaitGroup
	results := make([]Ticket, 2)
	errs := make([]error, 2)
	for i, approver := range []GateApprover{member("alice", "u_alice", f.ap.ID), member("victor", "u_victor", f.vi.ID)} {
		wg.Go(func() {
			results[i], errs[i] = f.store.ApproveGateFor(t.Context(), f.plan.ID, approver, "", "file-issues")
		})
	}
	wg.Wait()
	opened := 0
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("approval %d: %v", i, errs[i])
		}
		if results[i].State == StateWorking {
			opened++
		}
	}
	if opened != 1 {
		t.Fatalf("%d approvals opened the gate, want 1", opened)
	}
}

func TestAPlansIssuesAreTheirTasksTeamsOwnedByWhoApprovedForIt(t *testing.T) {
	f := newPlanTeamsFixture(t)
	ctx := t.Context()
	f.pauseAtPlanGate(t, "team-ap,team-vi")
	if _, err := f.store.ApproveGateFor(ctx, f.plan.ID, member("victor", "u_victor", f.vi.ID), "", "file-issues"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ApproveGateFor(ctx, f.plan.ID, GateApprover{Name: "admin", UserID: "u_admin", Admin: true}, "", "file-issues"); err != nil {
		t.Fatal(err)
	}
	stages := filed("4 5<4 6")
	stages[1].Outputs[protocol.FiledIssueTeamsOutput] = "4=team-ap;5=TEAM-VI;6=team-unknown"
	plan, err := f.store.Ticket(ctx, f.plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	finishPlan(t, f.store, plan, false, stages)

	issues, err := f.store.OpenPlannedIssues(ctx)
	if err != nil || len(issues) != 3 {
		t.Fatalf("issues = %+v, %v", issues, err)
	}
	want := []struct{ team, owner string }{
		// An admin approved for AP: the plan's owner owns it.
		{f.ap.ID, "u_carol"},
		{f.vi.ID, "u_victor"},
		// No team's label: the plan's team's, as before.
		{"", ""},
	}
	for i, issue := range issues {
		if issue.TeamID != want[i].team || issue.OwnerUserID != want[i].owner {
			t.Errorf("issue %d: team %q owner %q, want %q %q", issue.Number, issue.TeamID, issue.OwnerUserID, want[i].team, want[i].owner)
		}
	}
	if team, err := f.store.PlannedIssueTeam(ctx, "OWNER/repo", 5); err != nil || team != f.vi.ID {
		t.Fatalf("PlannedIssueTeam = %q, %v", team, err)
	}
}

func TestAPlanShowsToTheTeamsItsTasksAreFor(t *testing.T) {
	f := newPlanTeamsFixture(t)
	ctx := t.Context()
	viScope := TeamScope{Restricted: true, TeamIDs: []string{f.vi.ID}}
	list := func() int {
		page, err := f.store.ListTickets(ctx, TicketFilter{Teams: viScope})
		if err != nil {
			t.Fatal(err)
		}
		return len(page)
	}
	if n := list(); n != 0 {
		t.Fatalf("VI sees %d jobs before the plan names it", n)
	}
	waiting := f.pauseAtPlanGate(t, "team-ap,team-vi")
	if n := list(); n != 1 || !viScope.AllowsJob(waiting) {
		t.Fatalf("VI sees %d jobs, allows = %v; want the plan", n, viScope.AllowsJob(waiting))
	}
	if other := (TeamScope{Restricted: true, TeamIDs: []string{"team_other"}}); other.AllowsJob(waiting) {
		t.Fatal("another team sees the plan")
	}
}
