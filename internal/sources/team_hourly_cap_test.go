package sources

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/tickets"
)

// Each team has its own hourly cap, so a team at its cap holds up only its
// own issues, and a team's own jobs per hour replaces the tracker's.
func TestEachTeamHasItsOwnHourlyCap(t *testing.T) {
	p := newGHPolling(t, "owner/repo")
	p.poller.MaxJobsPerHour = 1
	p.poller.Rules.AllowedUsers = []string{"alice", "carol"}
	alice := githubMember(t, p.store, "alice", tickets.UserRoleMember)
	carol := githubMember(t, p.store, "carol", tickets.UserRoleMember)
	makeTeam(t, p.store, "Video", "team:video", alice)
	platform := makeTeam(t, p.store, "Platform", "team:platform", carol)
	p.poll(t)

	handOver := func(number int, who, label string) {
		p.now = p.now.Add(time.Minute)
		issue := p.fake.addIssue("owner/repo", number, fmt.Sprintf("Issue %d", number), "Body", "unused", "", p.now)
		issue.labels = nil
		p.labelIssue(issue, who, true, label, "machinist")
	}
	started := func() map[int]bool {
		t.Helper()
		numbers := map[int]bool{}
		for _, job := range p.tickets(t) {
			var number int
			if _, err := fmt.Sscanf(job.Title, "Issue %d", &number); err != nil {
				t.Fatalf("job title %q: %v", job.Title, err)
			}
			if numbers[number] {
				t.Fatalf("issue %d has two jobs", number)
			}
			numbers[number] = true
		}
		return numbers
	}

	// Video's second issue waits, but Platform's, handed over after it,
	// still starts.
	handOver(1, "alice", "team:video")
	handOver(2, "alice", "team:video")
	handOver(3, "carol", "team:platform")
	p.poll(t)
	if got := started(); len(got) != 2 || !got[1] || !got[3] {
		t.Fatalf("started = %v, want Video's #1 and Platform's #3\nlog:\n%s", got, p.log.String())
	}
	if !strings.Contains(p.log.String(), "1 jobs of its team started in the last hour") {
		t.Fatalf("log does not say why #2 waits:\n%s", p.log.String())
	}

	// Platform's own limit of 2 lets one more of its issues start this hour.
	perHour := 2
	if _, err := p.store.UpdateTeam(t.Context(), platform.ID, tickets.TeamChange{JobsPerHour: &perHour}); err != nil {
		t.Fatal(err)
	}
	handOver(4, "carol", "team:platform")
	handOver(5, "carol", "team:platform")
	p.poll(t)
	if got := started(); len(got) != 3 || !got[4] {
		t.Fatalf("started = %v, want Platform's #4 too\nlog:\n%s", got, p.log.String())
	}

	// An hour on, the held issues of both teams start, each once.
	p.now = p.now.Add(time.Hour)
	p.poll(t)
	if got := started(); len(got) != 5 {
		t.Fatalf("started = %v, want all five\nlog:\n%s", got, p.log.String())
	}
	p.poll(t)
	if got := started(); len(got) != 5 {
		t.Fatalf("a later poll started more: %v", got)
	}
}
