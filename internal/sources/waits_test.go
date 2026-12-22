package sources

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/tickets"
)

// ask moves a running job to needs input, its question waiting on numbers.
func (p *ghPolling) ask(t *testing.T, id string, numbers ...int) {
	t.Helper()
	if _, applied, err := p.store.Apply(t.Context(), id, tickets.StateWorking, tickets.Transition{State: tickets.StateNeedsInput, Message: "The skeleton is not on main yet.", WaitsOn: numbers}); err != nil || !applied {
		t.Fatalf("applied = %v, err = %v", applied, err)
	}
}

// A job whose question waits on issues runs again by itself once they are
// all closed, with Machinist's answer in its log, and only once for the same
// issues: asked again, it waits for a person, until a person names them again.
func TestAJobThatWaitsOnIssuesRunsAgainOnceTheyAreDone(t *testing.T) {
	p := newGHPolling(t)
	p.poll(t)
	p.now = p.now.Add(time.Minute)
	p.fake.addIssue("owner/repo", 7, "The skeleton", "Make it.", "", "", p.now)
	p.fake.addIssue("owner/repo", 8, "The contracts", "Make them.", "", "", p.now)
	p.fake.addIssue("owner/repo", 9, "Add a module", "On the skeleton.", "machinist", "alice", p.now)
	p.poll(t)
	job := p.jobFor(t, 9)
	p.ask(t, job.ID, 7, 8)
	if got, _ := p.store.Ticket(t.Context(), job.ID); !slices.Equal(got.WaitsOn, []int{7, 8}) {
		t.Fatalf("waits on %v", got.WaitsOn)
	}

	// The issue says what the job waits on, and that it runs again by itself.
	p.now = p.now.Add(time.Minute)
	p.poll(t)
	if comments := strings.Join(p.fake.issueComments("owner/repo", 9), "\n"); !strings.Contains(comments, "It runs again by itself once #7 and #8 are done.") {
		t.Fatalf("comments on #9 = %q", comments)
	}

	// One of the two is done: the job still waits.
	p.fake.issues["owner/repo#7"].state = "closed"
	p.now = p.now.Add(time.Minute)
	p.poll(t)
	if got := p.state(t, job.ID); got != tickets.StateNeedsInput {
		t.Fatalf("state with #8 open = %q", got)
	}

	p.fake.issues["owner/repo#8"].state = "closed"
	p.now = p.now.Add(time.Minute)
	p.poll(t)
	got, err := p.store.Ticket(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != tickets.StateWorking || len(got.WaitsOn) != 0 || !slices.Equal(got.WaitsOnRestarted, []int{7, 8}) {
		t.Fatalf("job after #7 and #8 closed = %+v", got)
	}
	entries, err := p.store.Entries(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if log := tickets.RenderLog(entries); !strings.Contains(log, "#7 and #8, which this job waited on, are done now") {
		t.Fatalf("log:\n%s", log)
	}
	if !strings.Contains(p.log.String(), "job "+job.ID+": #7 and #8 done; running it again") {
		t.Fatalf("poller log = %s", p.log.String())
	}

	// It asks again, waiting on the same issues: it waits for a person.
	p.ask(t, job.ID, 7, 8)
	p.now = p.now.Add(time.Minute)
	p.poll(t)
	if got := p.state(t, job.ID); got != tickets.StateNeedsInput {
		t.Fatalf("state after asking again = %q", got)
	}

	// A person names them again: that runs it again.
	if _, err := p.store.SetWaitsOn(t.Context(), job.ID, "alice", []int{7, 8}); err != nil {
		t.Fatal(err)
	}
	p.now = p.now.Add(time.Minute)
	p.poll(t)
	if got := p.state(t, job.ID); got != tickets.StateWorking {
		t.Fatalf("state after a person named the issues again = %q", got)
	}
}

// An issue a plan filed counts as done when the plan's record says so, and
// one still waiting there blocks, whatever the tracker says.
func TestAJobWaitsOnAPlannedIssueUntilItIsDone(t *testing.T) {
	p := newGHPolling(t)
	p.poll(t)
	p.now = p.now.Add(time.Minute)
	p.fake.addIssue("owner/repo", 1, "The skeleton", "Make it.", "", "", p.now)
	p.fake.addIssue("owner/repo", 2, "The contracts", "Blocked by #1.", "", "", p.now)
	approvedPlan(t, p.store, "owner/repo", "1 2<1")
	p.fake.addIssue("owner/repo", 9, "Add a module", "On the skeleton.", "machinist", "alice", p.now)
	p.poll(t)
	job := p.jobFor(t, 9)
	p.ask(t, job.ID, 2)

	// #2 is closed on the tracker, but its plan still has it waiting on #1.
	p.fake.issues["owner/repo#2"].state = "closed"
	p.now = p.now.Add(time.Minute)
	p.poll(t)
	if got := p.state(t, job.ID); got != tickets.StateNeedsInput {
		t.Fatalf("state = %q", got)
	}
}

// A person can stop a job waiting, and a job that does not need input waits
// on nothing.
func TestAPersonCanStopAJobWaiting(t *testing.T) {
	p := newGHPolling(t)
	p.poll(t)
	p.now = p.now.Add(time.Minute)
	p.fake.addIssue("owner/repo", 7, "The skeleton", "Make it.", "", "", p.now)
	p.fake.addIssue("owner/repo", 9, "Add a module", "On the skeleton.", "machinist", "alice", p.now)
	p.poll(t)
	job := p.jobFor(t, 9)
	if _, err := p.store.SetWaitsOn(t.Context(), job.ID, "alice", []int{7}); err == nil {
		t.Fatal("a running job was made to wait")
	}
	p.ask(t, job.ID, 7)
	stopped, err := p.store.SetWaitsOn(t.Context(), job.ID, "alice", nil)
	if err != nil || len(stopped.WaitsOn) != 0 {
		t.Fatalf("stopped = %+v, err = %v", stopped, err)
	}
	p.fake.issues["owner/repo#7"].state = "closed"
	p.now = p.now.Add(time.Minute)
	p.poll(t)
	if got := p.state(t, job.ID); got != tickets.StateNeedsInput {
		t.Fatalf("state = %q", got)
	}
}

// A question on an open pull request is commented on the issue once, and the
// issue stays in progress.
func TestAQuestionOnAnOpenPullRequestIsCommentedOnTheIssue(t *testing.T) {
	p := newGHPolling(t)
	p.poll(t)
	p.now = p.now.Add(time.Minute)
	p.fake.addIssue("owner/repo", 9, "Add a module", "On the skeleton.", "machinist", "alice", p.now)
	p.poll(t)
	p.now = p.now.Add(time.Minute)
	p.poll(t)
	job := p.jobFor(t, 9)
	labels := slices.Clone(p.fake.issues["owner/repo#9"].labels)
	if _, applied, err := p.store.Apply(t.Context(), job.ID, tickets.StateWorking, tickets.Transition{State: tickets.StateNeedsInput, PRNumber: 42, PROpen: true, Message: "Where does the fake live?"}); err != nil || !applied {
		t.Fatalf("applied = %v, err = %v", applied, err)
	}
	for range 2 {
		p.now = p.now.Add(time.Minute)
		p.poll(t)
	}
	if comments := strings.Join(p.fake.issueComments("owner/repo", 9), "\n"); strings.Count(comments, "Where does the fake live?") != 1 {
		t.Fatalf("comments on #9 = %q", comments)
	}
	if got := p.fake.issues["owner/repo#9"].labels; !slices.Equal(got, labels) {
		t.Fatalf("labels = %v, want %v", got, labels)
	}
}
