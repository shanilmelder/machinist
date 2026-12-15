package tickets

import (
	"errors"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/protocol"
)

func TestPauseRunningRunSignalsHeartbeatAndPausesOnCompletion(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	ticket := createTicket(t, store, "api:pause-running")
	claim := claimRun(t, store, ticket)

	if signal, err := store.RenewLease(ctx, claim.Run.ID, time.Now().Add(time.Minute)); err != nil || signal.Pause || signal.Cancel {
		t.Fatalf("RenewLease before pause = (%+v, %v)", signal, err)
	}
	pausing, err := store.Pause(ctx, ticket.ID, "alice")
	if err != nil {
		t.Fatalf("Pause: %v", err)
	}
	// The run is still going: the ticket stays working until it stops.
	if pausing.State != StateWorking {
		t.Fatalf("state while pausing = %q, want working", pausing.State)
	}
	if signal, err := store.RenewLease(ctx, claim.Run.ID, time.Now().Add(time.Minute)); err != nil || !signal.Pause || signal.Cancel {
		t.Fatalf("RenewLease after pause = (%+v, %v), want pause", signal, err)
	}
	run, err := store.Run(ctx, claim.Run.ID)
	if err != nil || !run.PauseRequested {
		t.Fatalf("run = (%+v, %v), want PauseRequested", run, err)
	}
	// Pausing twice is fine and says nothing more.
	if _, err := store.Pause(ctx, ticket.ID, "alice"); err != nil {
		t.Fatalf("second Pause: %v", err)
	}

	paused, transitioned, err := store.CompleteRun(ctx, RunCompletion{
		RunID:      claim.Run.ID,
		Status:     RunPaused,
		PausedStep: "implement",
		Checkpoint: &protocol.Checkpoint{FailedStep: "implement", HeadSHA: "deadbeef", BaseRef: "origin/main"},
	}, completeTo(StatePaused))
	if err != nil || !transitioned || paused.State != StatePaused {
		t.Fatalf("CompleteRun(paused) = (%+v, %v, %v)", paused, transitioned, err)
	}
	if run, err := store.Run(ctx, claim.Run.ID); err != nil || run.Status != RunPaused || run.PausedStep != "implement" {
		t.Fatalf("paused run = (%+v, %v)", run, err)
	}
	if _, cp, err := store.LatestCheckpoint(ctx, ticket.ID); err != nil || cp.FailedStep != "implement" {
		t.Fatalf("LatestCheckpoint = (%+v, %v), want the paused run's", cp, err)
	}
	// A paused job is active: it cannot be deleted, rerun or paused again.
	if err := store.DeleteTicket(ctx, ticket.ID); !errors.Is(err, ErrStillWorking) {
		t.Fatalf("DeleteTicket while paused = %v, want ErrStillWorking", err)
	}
	if _, err := store.Rerun(ctx, ticket.ID, "alice"); !errors.Is(err, ErrStillWorking) {
		t.Fatalf("Rerun while paused = %v, want ErrStillWorking", err)
	}
	if _, err := store.Pause(ctx, ticket.ID, "alice"); !errors.Is(err, ErrNotWorking) {
		t.Fatalf("Pause while paused = %v, want ErrNotWorking", err)
	}

	resumed, err := store.Resume(ctx, ticket.ID, "bob")
	if err != nil || resumed.State != StateWorking {
		t.Fatalf("Resume = (%+v, %v)", resumed, err)
	}
	next, err := store.QueueRun(ctx, ticket.ID, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if next.ResumeFromStep != "implement" || next.CheckpointRunID != claim.Run.ID {
		t.Fatalf("next run = %+v, want resume implement/%s", next, claim.Run.ID)
	}
	if _, err := store.Resume(ctx, ticket.ID, "bob"); !errors.Is(err, ErrNotPaused) {
		t.Fatalf("Resume while working = %v, want ErrNotPaused", err)
	}

	entries, err := store.Entries(ctx, ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, entry := range entries {
		if entry.Kind == EntryMessage {
			said = append(said, entry.Body)
		}
	}
	want := []string{"Pause requested by alice. The job stops before its next step.", "Resumed by bob."}
	if len(said) != len(want) || said[0] != want[0] || said[1] != want[1] {
		t.Fatalf("messages = %q, want %q", said, want)
	}
}

func TestPauseQueuedTicketPausesAtOnceAndKeepsItsResumeStep(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	ticket := createTicket(t, store, "api:pause-queued")
	gated, gateRun := pauseAtGate(t, store, ticket, Gate{Step: "approve"}, nil, true)
	if _, err := store.ApproveGate(ctx, gated.ID, "alice", "", "implement"); err != nil {
		t.Fatal(err)
	}
	queued, err := store.QueueRun(ctx, ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}

	paused, err := store.Pause(ctx, ticket.ID, "alice")
	if err != nil || paused.State != StatePaused {
		t.Fatalf("Pause = (%+v, %v)", paused, err)
	}
	if run, err := store.Run(ctx, queued.ID); err != nil || run.Status != RunCancelled {
		t.Fatalf("queued run = (%+v, %v), want cancelled", run, err)
	}

	if _, err := store.Resume(ctx, ticket.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	next, err := store.QueueRun(ctx, ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	if next.ResumeFromStep != "implement" || next.CheckpointRunID != gateRun.ID {
		t.Fatalf("next run = %+v, want resume implement/%s", next, gateRun.ID)
	}
}

func TestCancelPausedTicketAndPauseGuards(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	ticket := createTicket(t, store, "api:pause-cancel")

	if _, err := store.Pause(ctx, ticket.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	counts, err := store.ListTicketsPage(ctx, TicketFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if counts.Counts.Paused != 1 {
		t.Fatalf("counts = %+v, want one paused", counts.Counts)
	}
	cancelled, err := store.Cancel(ctx, ticket.ID, "alice")
	if err != nil || cancelled.State != StateCancelled {
		t.Fatalf("Cancel paused = (%+v, %v)", cancelled, err)
	}
	if _, err := store.Pause(ctx, ticket.ID, "alice"); !errors.Is(err, ErrNotWorking) {
		t.Fatalf("Pause cancelled = %v, want ErrNotWorking", err)
	}
	if _, err := store.Resume(ctx, ticket.ID, "alice"); !errors.Is(err, ErrNotPaused) {
		t.Fatalf("Resume cancelled = %v, want ErrNotPaused", err)
	}

	// A run someone cancelled cannot be paused.
	other := createTicket(t, store, "api:pause-cancelling")
	claim := claimRun(t, store, other)
	if _, err := store.Cancel(ctx, other.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Pause(ctx, other.ID, "alice"); !errors.Is(err, ErrNotWorking) {
		t.Fatalf("Pause after cancel = %v, want ErrNotWorking", err)
	}
	if signal, err := store.RenewLease(ctx, claim.Run.ID, time.Now().Add(time.Minute)); err != nil || !signal.Cancel || signal.Pause {
		t.Fatalf("RenewLease of cancelled run = (%+v, %v)", signal, err)
	}
}
