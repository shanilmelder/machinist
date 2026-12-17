package sources

import (
	"bytes"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/tickets"
)

// approvedPlan is a job in repo whose plan a person approved, and whose
// file-issues step filed issues.
func approvedPlan(t *testing.T, store *tickets.Store, repo, issues string) tickets.Ticket {
	t.Helper()
	return approvedPlanFor(t, store, repo, issues, "")
}

// approvedPlanFor is approvedPlan for a job of team teamID.
func approvedPlanFor(t *testing.T, store *tickets.Store, repo, issues, teamID string) tickets.Ticket {
	t.Helper()
	ctx := t.Context()
	plan, _, err := store.CreateTicket(ctx, tickets.NewTicket{Source: "api", Repo: repo, Title: "Plan", Body: "A big goal", Agent: "default", CreatedBy: "alice", SourceKey: "api:plan", TeamID: teamID})
	if err != nil {
		t.Fatal(err)
	}
	runTo := func(status string, stages []protocol.StageResult, transition tickets.Transition) {
		t.Helper()
		run, err := store.QueueRun(ctx, plan.ID, protocol.StepsHarness)
		if err != nil {
			t.Fatal(err)
		}
		claim, err := store.ClaimRun(ctx, "runner-1", []string{protocol.StepsHarness}, time.Now().Add(time.Hour), func(candidate tickets.Ticket) bool { return candidate.ID == plan.ID })
		if err != nil || claim == nil {
			t.Fatalf("claim = %+v, err = %v", claim, err)
		}
		if _, _, err := store.CompleteRun(ctx, tickets.RunCompletion{RunID: run.ID, Status: status, Stages: stages, Checkpoint: &protocol.Checkpoint{FailedStep: "approve-plan"}}, func(tickets.Ticket, string) tickets.Transition { return transition }); err != nil {
			t.Fatal(err)
		}
	}
	runTo(tickets.RunWaiting, []protocol.StageResult{{Name: "approve-plan", Kind: "gate", State: tickets.RunWaiting}},
		tickets.Transition{State: tickets.StateWaiting, Gate: &tickets.Gate{Step: "approve-plan", Message: "File these tasks?"}})
	if _, err := store.ApproveGate(ctx, plan.ID, "alice", "", "file-issues"); err != nil {
		t.Fatal(err)
	}
	runTo(tickets.RunSucceeded, []protocol.StageResult{{Name: "file-issues", Kind: "step", State: tickets.RunSucceeded, Outputs: map[string]string{protocol.FiledIssuesOutput: issues}}},
		tickets.Transition{State: tickets.StateDone})
	return plan
}

func TestAPlansIssuesStartOnceWhatBlocksThemCloses(t *testing.T) {
	p := newGHPolling(t)
	at := p.now.Add(-time.Hour)
	// Nobody labeled these: a person approved them in the plan instead.
	p.fake.addIssue("owner/repo", 1, "Add the users table", "Make it.", "", "", at)
	p.fake.addIssue("owner/repo", 2, "Add sign-up", "Blocked by #1.", "pipeline:fast", "", at)
	p.fake.addIssue("owner/repo", 3, "Add login", "Blocked by #1, #2.", "", "", at)
	plan := approvedPlan(t, p.store, "owner/repo", "1 2<1 3<1,2")

	p.poll(t)
	first := p.jobFor(t, 1)
	if first.ParentTicketID != plan.ID || first.Repo != "owner/repo" || first.Title != "Add the users table" {
		t.Fatalf("job for #1 = %+v", first)
	}
	if p.hasJob(t, 2) || p.hasJob(t, 3) {
		t.Fatal("a blocked issue started")
	}
	// Starting it labeled the issue in the same poll, so nobody waits a poll
	// to see Machinist has it, and a second poll starts nothing again.
	if labels := p.fake.issues["owner/repo#1"].labels; !strings.Contains(strings.Join(labels, ","), "machinist") {
		t.Fatalf("labels of #1 after the poll that started it = %v", labels)
	}
	p.now = p.now.Add(time.Minute)
	p.poll(t)
	if count := len(p.tickets(t)); count != 2 {
		t.Fatalf("%d jobs, want the plan and #1", count)
	}

	// #1's work is done and its issue closed: #2 starts on its own pipeline.
	if _, err := p.store.Cancel(t.Context(), first.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	p.fake.issues["owner/repo#1"].state = "closed"
	// #3 was closed by hand before its turn, so it never starts.
	p.fake.issues["owner/repo#3"].state = "closed"
	p.now = p.now.Add(time.Minute)
	p.poll(t)
	second := p.jobFor(t, 2)
	if second.Agent != "fast" {
		t.Fatalf("job for #2 runs %q, want its label's pipeline", second.Agent)
	}
	if p.hasJob(t, 3) {
		t.Fatal("#3 waits on #2, which is still open")
	}
	if _, err := p.store.Cancel(t.Context(), second.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	p.fake.issues["owner/repo#2"].state = "closed"
	p.now = p.now.Add(time.Minute)
	p.poll(t)
	if p.hasJob(t, 3) {
		t.Fatal("a closed issue started")
	}
	if open, err := p.store.OpenPlannedIssues(t.Context()); err != nil || len(open) != 0 {
		t.Fatalf("open planned issues = %+v, err = %v", open, err)
	}
	if !strings.Contains(p.log.String(), "of plan "+plan.ID+" is closed; not starting it") {
		t.Fatalf("log = %s", p.log.String())
	}
}

func TestAPlanInARepositoryMachinistDoesNotWatchWaits(t *testing.T) {
	p := newGHPolling(t)
	giveProject(t, p.store, "other/repo")
	approvedPlan(t, p.store, "other/repo", "1")
	p.poll(t)
	if len(p.tickets(t)) != 1 {
		t.Fatalf("jobs = %+v", p.tickets(t))
	}
	if open, err := p.store.OpenPlannedIssues(t.Context()); err != nil || len(open) != 1 || open[0].State != tickets.PlannedWaiting {
		t.Fatalf("open planned issues = %+v, err = %v", open, err)
	}
}

func (p *ghPolling) jobFor(t *testing.T, number int) tickets.Ticket {
	t.Helper()
	ticket, err := p.store.TicketBySourceKey(t.Context(), "github:owner/repo#"+strconv.Itoa(number))
	if err != nil {
		t.Fatalf("no job for #%d: %v\nlog: %s", number, err, p.log.String())
	}
	return ticket
}

func (p *ghPolling) hasJob(t *testing.T, number int) bool {
	t.Helper()
	_, err := p.store.TicketBySourceKey(t.Context(), "github:owner/repo#"+strconv.Itoa(number))
	return err == nil
}

func TestAnAzurePlansWorkItemsStartOnceWhatTheyWaitOnIsDone(t *testing.T) {
	boards, fake := newBoards(t)
	store, err := tickets.Open(filepath.Join(t.TempDir(), "tickets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	repos := boards.Routes.Repositories()
	for _, repo := range repos {
		giveProject(t, store, repo)
	}
	// The plan filed two User Stories, untagged: a person approved them in
	// the plan instead.
	fake.items[10] = workItem(10, "User Story", "New", "", `Platform`, boardsSince.Add(-time.Hour))
	fake.items[11] = workItem(11, "User Story", "New", "", `Platform`, boardsSince.Add(-time.Hour))
	fake.items[11].Fields.Title = "Add sign-up"
	const repo = "dev.azure.com/contoso/Platform/api"
	plan := approvedPlan(t, store, repo, "10 11<10")

	var log bytes.Buffer
	poller := &Poller{
		Tracker: boards,
		Rules:   TrackerRules{CaseInsensitiveUsers: true, Repositories: repos},
		Intake: &Intake{
			Store:         store,
			DefaultPreset: "default",
			Repositories:  repos,
			Presets:       func(name string) (factory.Preset, bool) { return factory.Preset{Name: name}, name == "default" },
		},
		Store:          store,
		Interval:       time.Minute,
		MaxJobsPerHour: 10,
		Log:            &log,
		now:            func() time.Time { return boardsSince },
	}
	poll := func() {
		t.Helper()
		if err := poller.Poll(t.Context()); err != nil {
			t.Fatalf("poll: %v\n%s", err, log.String())
		}
	}
	jobFor := func(id int) (tickets.Ticket, bool) {
		ticket, err := store.TicketBySourceKey(t.Context(), AzureBoardsName+":Platform/"+strconv.Itoa(id))
		return ticket, err == nil
	}

	poll()
	first, ok := jobFor(10)
	if !ok || first.ParentTicketID != plan.ID || first.Repo != repo {
		t.Fatalf("job for 10 = %+v (%v)\nlog:\n%s", first, ok, log.String())
	}
	if _, ok := jobFor(11); ok {
		t.Fatal("a work item that waits started")
	}
	// The next poll says the job started: it tags the work item and moves it
	// to Active, so the poll after keeps its job going.
	poll()
	if item := fake.items[10]; !strings.Contains(item.Fields.Tags, "machinist") || item.Fields.State != "Active" {
		t.Fatalf("work item 10 = %+v", item.Fields)
	}
	poll()
	if again, _ := store.Ticket(t.Context(), first.ID); again.State == tickets.StateCancelled {
		t.Fatalf("the job for 10 was cancelled\nlog:\n%s", log.String())
	}

	// 10 is done: 11 starts.
	if _, err := store.Cancel(t.Context(), first.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.items[10].Fields.State = "Closed"
	fake.mu.Unlock()
	poll()
	second, ok := jobFor(11)
	if !ok || second.Title != "Add sign-up" || second.ParentTicketID != plan.ID {
		t.Fatalf("job for 11 = %+v (%v)\nlog:\n%s", second, ok, log.String())
	}
}

func TestGitHubIssuesLeavesAnAzurePlanAlone(t *testing.T) {
	p := newGHPolling(t)
	const repo = "dev.azure.com/contoso/Platform/api"
	giveProject(t, p.store, repo)
	approvedPlan(t, p.store, repo, "10 11<10")
	if err := p.store.SetPlannedIssue(t.Context(), repo, 10, tickets.PlannedStarted, ""); err != nil {
		t.Fatal(err)
	}
	p.poll(t)
	if open, err := p.store.OpenPlannedIssues(t.Context()); err != nil || len(open) != 2 || open[0].State != tickets.PlannedStarted {
		t.Fatalf("open planned issues = %+v, err = %v", open, err)
	}
}
