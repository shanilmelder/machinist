package tickets

import (
	"slices"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/protocol"
)

// finishPlan runs ticket's steps to the end with stages, after a person
// approved its gate when approve is true.
func finishPlan(t *testing.T, store *Store, ticket Ticket, approve bool, stages []protocol.StageResult) {
	t.Helper()
	if approve {
		pauseAtGate(t, store, ticket, Gate{Step: "approve-plan", Message: "File these tasks?"}, nil, true)
		if _, err := store.ApproveGate(t.Context(), ticket.ID, "alice", "", "file-issues"); err != nil {
			t.Fatal(err)
		}
	}
	run, err := store.QueueRun(t.Context(), ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimRun(t.Context(), "runner-1", []string{protocol.StepsHarness}, store.now().Add(time.Hour), func(candidate Ticket) bool { return candidate.ID == ticket.ID })
	if err != nil || claim == nil || claim.Run.ID != run.ID {
		t.Fatalf("claim = %+v, err = %v", claim, err)
	}
	if _, _, err := store.CompleteRun(t.Context(), RunCompletion{RunID: run.ID, Status: RunSucceeded, Stages: stages}, completeTo(StateDone)); err != nil {
		t.Fatal(err)
	}
}

func filed(value string) []protocol.StageResult {
	return []protocol.StageResult{
		{Name: "approve-plan", Kind: "gate", State: protocol.StageSkipped, Outcome: protocol.StageOutcomeResumed},
		{Name: "file-issues", Kind: "step", State: RunSucceeded, Outputs: map[string]string{protocol.FiledIssuesOutput: value}},
	}
}

// A whole backlog's list spreads over filed_issues, filed_issues_2 and on;
// every part counts.
func TestAPlanSpreadOverOutputsFilesEveryIssue(t *testing.T) {
	store := openStore(t)
	plan := createTicket(t, store, "api:plan")
	stages := filed("4 5<4")
	stages[1].Outputs[protocol.FiledIssuesOutput+"_2"] = "6<4,5 7"
	finishPlan(t, store, plan, true, stages)

	issues, err := store.OpenPlannedIssues(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 4 || issues[2].Number != 6 || !slices.Equal(issues[2].BlockedBy, []int{4, 5}) {
		t.Fatalf("issues = %+v", issues)
	}
}

func TestAnApprovedPlansIssuesWaitToStart(t *testing.T) {
	store := openStore(t)
	plan := createTicket(t, store, "api:plan")
	finishPlan(t, store, plan, true, filed("4 5<4 6<4,5"))

	issues, err := store.OpenPlannedIssues(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 3 {
		t.Fatalf("issues = %+v", issues)
	}
	for i, want := range []struct {
		number    int
		blockedBy []int
	}{{4, nil}, {5, []int{4}}, {6, []int{4, 5}}} {
		got := issues[i]
		if got.Repo != "owner/repo" || got.Number != want.number || !slices.Equal(got.BlockedBy, want.blockedBy) || got.PlanTicket != plan.ID || got.State != PlannedWaiting || got.TicketID != "" {
			t.Fatalf("issue %d = %+v", i, got)
		}
	}

	// An issue moves on as its job starts and closes; a closed one is no
	// longer open, but its state still answers for what waits on it.
	if err := store.SetPlannedIssue(t.Context(), "Owner/Repo", 4, PlannedStarted, "t_job"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetPlannedIssue(t.Context(), "owner/repo", 5, PlannedDone, ""); err != nil {
		t.Fatal(err)
	}
	issues, err = store.OpenPlannedIssues(t.Context())
	if err != nil || len(issues) != 2 || issues[0].State != PlannedStarted || issues[0].TicketID != "t_job" || issues[1].Number != 6 {
		t.Fatalf("issues = %+v, err = %v", issues, err)
	}
	if state, found, err := store.PlannedIssueState(t.Context(), "owner/repo", 5); err != nil || !found || state != PlannedDone {
		t.Fatalf("state of #5 = %q, %v, %v", state, found, err)
	}
	if _, found, err := store.PlannedIssueState(t.Context(), "owner/repo", 9); err != nil || found {
		t.Fatalf("an issue no plan filed was found: %v", err)
	}

	// A later plan that files #6 again leaves it with the first.
	again := createTicket(t, store, "api:plan-again")
	finishPlan(t, store, again, true, filed("6 7<6"))
	issues, err = store.OpenPlannedIssues(t.Context())
	if err != nil || len(issues) != 3 || issues[1].Number != 6 || issues[1].PlanTicket != plan.ID || issues[2].Number != 7 || issues[2].PlanTicket != again.ID {
		t.Fatalf("issues = %+v, err = %v", issues, err)
	}
}

// An issue may wait on one its plan did not file, such as an earlier
// batch's or another plan's; it is kept, waiting on it.
func TestAPlannedIssueMayWaitOnOneThePlanDidNotFile(t *testing.T) {
	store := openStore(t)
	finishPlan(t, store, createTicket(t, store, "api:later-batch"), true, filed("4<9"))
	issues, err := store.OpenPlannedIssues(t.Context())
	if err != nil || len(issues) != 1 || issues[0].Number != 4 || !slices.Equal(issues[0].BlockedBy, []int{9}) {
		t.Fatalf("issues = %+v, err = %v", issues, err)
	}
}

func TestOnlyAPersonApprovedPlanFromAShellStepStartsIssues(t *testing.T) {
	store := openStore(t)
	// No gate: nobody approved the plan.
	finishPlan(t, store, createTicket(t, store, "api:unapproved"), false, filed("1"))
	// An agent's step reads text anyone may have written.
	agentStages := filed("2")
	agentStages[1].Agents = []protocol.Agent{{Name: "planner"}}
	finishPlan(t, store, createTicket(t, store, "api:agent"), true, agentStages)
	// A failed step, and a list that does not parse.
	failedStages := filed("3")
	failedStages[1].State = RunFailed
	finishPlan(t, store, createTicket(t, store, "api:failed"), true, failedStages)
	finishPlan(t, store, createTicket(t, store, "api:garbled"), true, filed("4<x"))

	issues, err := store.OpenPlannedIssues(t.Context())
	if err != nil || len(issues) != 0 {
		t.Fatalf("issues = %+v, err = %v", issues, err)
	}
}
