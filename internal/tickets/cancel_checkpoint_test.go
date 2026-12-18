package tickets

import (
	"errors"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/protocol"
)

// A job cancelled while its run is running keeps the checkpoint that run
// saved as it stopped, so it can be retried from the step it stopped in.
func TestACancelledRunsCheckpointIsKeptForARetry(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	ticket := createTicket(t, store, "api:cancel-keep")
	_, gateRun := pauseAtGate(t, store, ticket, Gate{Step: "approve-plan"}, nil, true)
	if _, err := store.ApproveGate(ctx, ticket.ID, "alice", "", "file-issues"); err != nil {
		t.Fatal(err)
	}
	run, err := store.QueueRun(ctx, ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimRun(ctx, "runner-1", []string{protocol.StepsHarness}, store.now().Add(time.Hour), nil)
	if err != nil || claim == nil || claim.Run.ID != run.ID {
		t.Fatalf("claim = %+v, err = %v", claim, err)
	}
	if _, err := store.Cancel(ctx, ticket.ID, "bob"); err != nil {
		t.Fatal(err)
	}
	// Until the run reports back, the gate's checkpoint stays.
	if _, err := store.RunCheckpoint(ctx, gateRun.ID); err != nil {
		t.Fatalf("the gate's checkpoint before the run stopped: %v", err)
	}

	if _, _, err := store.CompleteRun(ctx, RunCompletion{
		RunID:      run.ID,
		Status:     RunCancelled,
		FailedStep: "batches",
		Checkpoint: &protocol.Checkpoint{FailedStep: "batches", Kept: []byte("20 filed")},
		Stages:     []protocol.StageResult{{Name: "batches", Kind: protocol.StageKindLoop, State: RunCancelled}},
	}, func(Ticket, string) Transition {
		t.Fatal("a cancelled run must not move the ticket")
		return Transition{}
	}); err != nil {
		t.Fatal(err)
	}
	id, cp, err := store.LatestCheckpoint(ctx, ticket.ID)
	if err != nil || id != run.ID || cp.FailedStep != "batches" || string(cp.Kept) != "20 filed" {
		t.Fatalf("LatestCheckpoint = (%q, %+v, %v)", id, cp, err)
	}
	if _, err := store.RunCheckpoint(ctx, gateRun.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the gate's older checkpoint = %v, want it gone", err)
	}

	retried, err := store.RerunFromStep(ctx, ticket.ID, "bob", "plan")
	if err != nil || retried.State != StateWorking {
		t.Fatalf("RerunFromStep = (%+v, %v)", retried, err)
	}
	next, err := store.QueueRun(ctx, ticket.ID, protocol.StepsHarness)
	if err != nil || next.ResumeFromStep != "plan" || next.CheckpointRunID != run.ID {
		t.Fatalf("next run = %+v, err = %v", next, err)
	}
}

// A run that stops with no checkpoint, such as one from an older runner,
// leaves nothing to retry from: the checkpoint before it lacks what it did.
func TestACancelledRunWithoutACheckpointLeavesNoneToRetryFrom(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	ticket := createTicket(t, store, "api:cancel-none")
	pauseAtGate(t, store, ticket, Gate{Step: "approve-plan"}, nil, true)
	if _, err := store.ApproveGate(ctx, ticket.ID, "alice", "", "file-issues"); err != nil {
		t.Fatal(err)
	}
	run, err := store.QueueRun(ctx, ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimRun(ctx, "runner-1", []string{protocol.StepsHarness}, store.now().Add(time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Cancel(ctx, ticket.ID, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CompleteRun(ctx, RunCompletion{RunID: run.ID, Status: RunCancelled}, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.LatestCheckpoint(ctx, ticket.ID); !errors.Is(err, ErrNoCheckpoint) {
		t.Fatalf("LatestCheckpoint = %v, want ErrNoCheckpoint", err)
	}
}

// A job cancelled at a gate, or before its next run started, keeps the
// gate's checkpoint.
func TestAJobCancelledAtAGateKeepsTheGatesCheckpoint(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	ticket := createTicket(t, store, "api:cancel-gate")
	_, gateRun := pauseAtGate(t, store, ticket, Gate{Step: "approve-plan"}, nil, true)
	if _, err := store.ApproveGate(ctx, ticket.ID, "alice", "", "file-issues"); err != nil {
		t.Fatal(err)
	}
	// The run after the gate is queued, but no runner has taken it.
	if _, err := store.QueueRun(ctx, ticket.ID, protocol.StepsHarness); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Cancel(ctx, ticket.ID, "bob"); err != nil {
		t.Fatal(err)
	}
	if id, cp, err := store.LatestCheckpoint(ctx, ticket.ID); err != nil || id != gateRun.ID || cp.FailedStep != "approve-plan" {
		t.Fatalf("LatestCheckpoint = (%q, %+v, %v)", id, cp, err)
	}
}
