package tickets

import (
	"maps"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/protocol"
)

func TestAStageKeepsItsOutputsDetailAndGroup(t *testing.T) {
	store := openStore(t)
	ticket, _, err := store.CreateTicket(t.Context(), NewTicket{Source: "api", Repo: "owner/repo", Title: "Flow", Body: "Do it", Agent: "default", CreatedBy: "alice", SourceKey: "api:flow"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := store.QueueRun(t.Context(), ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	if claim, err := store.ClaimRun(t.Context(), "runner-1", []string{protocol.StepsHarness}, store.now().Add(time.Minute), nil); err != nil || claim == nil {
		t.Fatalf("claim = %+v, err = %v", claim, err)
	}
	stages := []protocol.StageResult{
		{Name: "plan", Kind: "step", State: "succeeded", Outputs: map[string]string{"mode": "small", "why": "one line"}},
		{Name: "spec", Kind: "step", State: protocol.StageSkipped, Outcome: protocol.StageOutcomeConditionFalse, Detail: "Skipped: steps.plan.outputs.mode == 'full' was false."},
		{Name: "test", Kind: "step", State: "failed", Outcome: protocol.StageOutcomeContinued, Detail: "Failed, and continue_on_error let the run go on.", Error: "exit 2"},
		{Name: "review", Kind: protocol.StageKindGroup, State: "succeeded"},
		{Name: "blind", Kind: "step", State: "succeeded", Group: "review"},
		{Name: "polish", Kind: protocol.StageKindLoop, State: "succeeded"},
		{Name: "fix", Kind: "step", State: "succeeded", Group: "polish", Iteration: 1},
		{Name: "fix", Kind: "step", State: "succeeded", Group: "polish", Iteration: 2},
	}
	if _, _, err := store.CompleteRun(t.Context(), RunCompletion{RunID: run.ID, Status: RunSucceeded, Stages: stages}, func(Ticket, string) Transition {
		return Transition{State: StateDone, Message: "Done."}
	}); err != nil {
		t.Fatal(err)
	}
	runs, err := store.Runs(t.Context(), ticket.ID)
	if err != nil || len(runs) != 1 || len(runs[0].Stages) != 8 {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	got := runs[0].Stages
	if !maps.Equal(got[0].Outputs, stages[0].Outputs) || got[0].Detail != "" {
		t.Fatalf("plan = %+v", got[0])
	}
	if got[1].Outputs != nil || got[1].Detail != stages[1].Detail || got[1].Outcome != protocol.StageOutcomeConditionFalse {
		t.Fatalf("spec = %+v", got[1])
	}
	if got[2].Detail != stages[2].Detail || got[2].Outcome != protocol.StageOutcomeContinued {
		t.Fatalf("test = %+v", got[2])
	}
	if got[3].Kind != protocol.StageKindGroup || got[3].Group != "" || got[4].Group != "review" {
		t.Fatalf("group = %+v, branch = %+v", got[3], got[4])
	}
	if got[6].Iteration != 1 || got[7].Iteration != 2 || got[7].Name != "fix" || got[5].Iteration != 0 {
		t.Fatalf("loop = %+v", got[5:])
	}
}
