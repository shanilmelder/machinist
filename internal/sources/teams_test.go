package sources

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/tickets"
)

// githubMember makes a Machinist member who signs in with GitHub as login.
func githubMember(t *testing.T, store *tickets.Store, login, role string) tickets.User {
	t.Helper()
	if _, _, err := store.CreateInvite(t.Context(), role, login, "", "cli"); err != nil {
		t.Fatal(err)
	}
	result, err := store.ResolveGitHubLogin(t.Context(), tickets.GitHubProfile{ID: "id-" + login, Login: login}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return result.User
}

// makeTeam makes a team of members, and turns teams on.
func makeTeam(t *testing.T, store *tickets.Store, name, label string, members ...tickets.User) tickets.Team {
	t.Helper()
	ctx := t.Context()
	team, err := store.CreateTeam(ctx, tickets.NewTeam{Name: name, Label: label})
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range members {
		if team, err = store.AddTeamMember(ctx, team.ID, member.ID, "test"); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetTeamsEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	return team
}

// labelIssue puts labels on an issue, each by who, one second apart.
func (p *ghPolling) labelIssue(issue *fakeGHStoredIssue, who string, added bool, labels ...string) {
	p.fake.mu.Lock()
	defer p.fake.mu.Unlock()
	for _, label := range labels {
		p.now = p.now.Add(time.Second)
		event := "labeled"
		if added {
			if !strings.Contains(strings.Join(issue.labels, "\n"), label) {
				issue.labels = append(issue.labels, label)
			}
		} else {
			event = "unlabeled"
			for i, have := range issue.labels {
				if have == label {
					issue.labels = append(issue.labels[:i], issue.labels[i+1:]...)
					break
				}
			}
		}
		issue.timeline = append(issue.timeline, githubTimelineEvent{Event: event, CreatedAt: p.now, Actor: &githubUser{Login: who, Type: "User"}, Label: &githubLabel{Name: label}})
		issue.updatedAt = p.now
	}
}

func TestTeamsDecideWhoseGitHubIssuesStart(t *testing.T) {
	p := newGHPolling(t, "owner/repo")
	p.poller.Rules.AllowedUsers = []string{"alice", "carol", "boss"}
	alice := githubMember(t, p.store, "alice", tickets.UserRoleMember)
	carol := githubMember(t, p.store, "carol", tickets.UserRoleMember)
	githubMember(t, p.store, "boss", tickets.UserRoleAdmin)
	video := makeTeam(t, p.store, "Video", "team:video", alice)
	makeTeam(t, p.store, "Platform", "team:platform", carol)
	p.poll(t)

	issue := func(number int, title string) *fakeGHStoredIssue {
		p.now = p.now.Add(time.Minute)
		return p.fake.addIssue("owner/repo", number, title, "Body", "unused", "", p.now)
	}
	clear := func(iss *fakeGHStoredIssue) { iss.labels = nil }

	// Alice, in Video, labels the issue Video's and hands it over.
	ours := issue(30, "Video's own")
	clear(ours)
	p.labelIssue(ours, "alice", true, "team:video", "machinist")
	// Carol hands Video's issue over, but is not in Video.
	theirs := issue(31, "Carol hands over Video's")
	clear(theirs)
	p.labelIssue(theirs, "alice", true, "team:video")
	p.labelIssue(theirs, "carol", true, "machinist")
	// Carol moves Video's issue to Platform, and hands it over.
	moved := issue(32, "Carol moves Video's")
	clear(moved)
	p.labelIssue(moved, "alice", true, "team:video")
	p.labelIssue(moved, "carol", false, "team:video")
	p.labelIssue(moved, "carol", true, "team:platform", "machinist")
	// No team's label at all.
	none := issue(33, "No team")
	clear(none)
	p.labelIssue(none, "alice", true, "machinist")
	// Two teams' labels.
	both := issue(34, "Two teams")
	clear(both)
	p.labelIssue(both, "boss", true, "team:video", "team:platform", "machinist")
	// An admin may label and hand over for any team.
	boss := issue(35, "The admin's")
	clear(boss)
	p.labelIssue(boss, "boss", true, "team:video", "machinist")
	p.poll(t)

	jobs := map[string]tickets.Ticket{}
	for _, job := range p.tickets(t) {
		jobs[job.Title] = job
	}
	if len(jobs) != 2 || jobs["Video's own"].TeamID != video.ID || jobs["The admin's"].TeamID != video.ID {
		t.Fatalf("jobs = %+v, want only Video's own and the admin's, both Video's\nlog:\n%s", jobs, p.log.String())
	}
	for number, want := range map[int]string{
		31: "carol, who handed it to Machinist, is not in team Video",
		32: "carol took off the label team:video but is not in team Video",
		33: "it carries no team's label",
		34: "carries the labels of 2 teams",
	} {
		comments := strings.Join(p.fake.issueComments("owner/repo", number), "\n")
		if !strings.Contains(comments, want) {
			t.Errorf("issue %d comments = %q, want %q", number, comments, want)
		}
	}

	// The comment is not repeated on the next poll.
	p.now = p.now.Add(time.Minute)
	p.poll(t)
	if got := len(p.fake.issueComments("owner/repo", 31)); got != 1 {
		t.Fatalf("issue 31 has %d comments, want 1", got)
	}
}

func TestWithTeamsOffIssuesStartAsBefore(t *testing.T) {
	p := newGHPolling(t, "owner/repo")
	carol := githubMember(t, p.store, "carol", tickets.UserRoleMember)
	makeTeam(t, p.store, "Platform", "team:platform", carol)
	if err := p.store.SetTeamsEnabled(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	p.poll(t)
	p.now = p.now.Add(time.Minute)
	p.fake.addIssue("owner/repo", 40, "Anyone's", "Body", "machinist", "alice", p.now)
	p.poll(t)
	listed := p.tickets(t)
	if len(listed) != 1 || listed[0].TeamID != "" {
		t.Fatalf("jobs = %+v, want one job with no team", listed)
	}
}

func TestAPlansIssuesAreThePlansTeams(t *testing.T) {
	p := newGHPolling(t)
	alice := githubMember(t, p.store, "alice", tickets.UserRoleMember)
	carol := githubMember(t, p.store, "carol", tickets.UserRoleMember)
	video := makeTeam(t, p.store, "Video", "team:video", alice)
	makeTeam(t, p.store, "Platform", "team:platform", carol)
	at := p.now.Add(-time.Hour)
	p.fake.addIssue("owner/repo", 1, "Add the users table", "Make it.", "team:video", "", at)
	p.fake.addIssue("owner/repo", 2, "Add sign-up", "Make it.", "team:platform", "", at)
	p.fake.addIssue("owner/repo", 3, "Add login", "Make it.", "", "", at)
	plan := approvedPlanFor(t, p.store, "owner/repo", "1 2 3", video.ID)

	p.poll(t)
	for _, number := range []int{1, 3} {
		job := p.jobFor(t, number)
		if job.TeamID != video.ID || job.ParentTicketID != plan.ID {
			t.Fatalf("job for %d = %+v, want the plan's team", number, job)
		}
	}
	// Someone gave 2 another team's label: it waits.
	if p.hasJob(t, 2) {
		t.Fatalf("issue 2, now Platform's, started\nlog:\n%s", p.log.String())
	}
	if !strings.Contains(p.log.String(), "issue owner/repo#2 waits: it carries team Platform's label") {
		t.Fatalf("log:\n%s", p.log.String())
	}
}

func TestBoardsLabelHistoryNamesWhoPutOnAndTookOffEachTag(t *testing.T) {
	var updates []azdo.WorkItemUpdate
	raw, _ := json.Marshal([]map[string]any{
		tagUpdate("alice@contoso.com", boardsSince, "", "team:video; machinist"),
		tagUpdate("carol@contoso.com", boardsSince.Add(time.Minute), "team:video; machinist", "Machinist; team:platform"),
	})
	if err := json.Unmarshal(raw, &updates); err != nil {
		t.Fatal(err)
	}
	got := tagEvents(updates)
	want := []LabelEvent{
		{Label: "team:video", Added: true, Actor: "alice@contoso.com", At: boardsSince},
		{Label: "machinist", Added: true, Actor: "alice@contoso.com", At: boardsSince},
		{Label: "team:platform", Added: true, Actor: "carol@contoso.com", At: boardsSince.Add(time.Minute)},
		{Label: "team:video", Added: false, Actor: "carol@contoso.com", At: boardsSince.Add(time.Minute)},
	}
	if len(got) != len(want) {
		t.Fatalf("events = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].Label != want[i].Label || got[i].Added != want[i].Added || got[i].Actor != want[i].Actor || !got[i].At.Equal(want[i].At) {
			t.Fatalf("event %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestTeamsDecideWhoseBoardsWorkItemsStart(t *testing.T) {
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
	member := func(name string) tickets.User {
		invite, _, err := store.CreateInvite(t.Context(), tickets.UserRoleMember, "", name+"@home.example", "cli")
		if err != nil {
			t.Fatal(err)
		}
		user, err := store.ResolveMicrosoftLogin(t.Context(), tickets.MicrosoftProfile{TenantID: "t", ObjectID: name, Email: name + "@home.example"}, invite.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.LinkAccount(t.Context(), tickets.LinkedAccount{UserID: user.User.ID, Provider: tickets.ProviderAzureDevOps, Organization: "contoso", Subject: "vsid-" + name, Email: name + "@contoso.com"}); err != nil {
			t.Fatal(err)
		}
		return user.User
	}
	alice, carol := member("alice"), member("carol")
	video := makeTeam(t, store, "Video", "team:video", alice)
	makeTeam(t, store, "Platform", "team:platform", carol)

	// Work item 7: Alice tags it Video's and hands it over.
	fake.items[7].Fields.Tags = "team:video; machinist"
	fake.updates[7] = []map[string]any{tagUpdate("alice@contoso.com", boardsSince.Add(10*time.Minute), "", "team:video; machinist")}
	// Work item 6: Alice tags it Video's; Carol moves it to Platform and
	// hands it over.
	fake.items[6] = workItem(6, "User Story", "New", "team:platform; machinist", `Platform`, boardsSince.Add(time.Hour))
	fake.updates[6] = []map[string]any{
		tagUpdate("alice@contoso.com", boardsSince.Add(10*time.Minute), "", "team:video"),
		tagUpdate("carol@contoso.com", boardsSince.Add(20*time.Minute), "team:video", "team:platform; machinist"),
	}

	var log bytes.Buffer
	poller := &Poller{
		Tracker: boards,
		Rules:   TrackerRules{AllowedUsers: []string{"alice@contoso.com", "carol@contoso.com"}, CaseInsensitiveUsers: true, Repositories: repos},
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
	if err := poller.Poll(t.Context()); err != nil {
		t.Fatalf("poll: %v\n%s", err, log.String())
	}
	listed, err := store.ListTickets(t.Context(), tickets.TicketFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].SourceURL != "https://dev.azure.com/contoso/Platform/_workitems/edit/7" || listed[0].TeamID != video.ID || listed[0].OwnerUserID != alice.ID {
		t.Fatalf("jobs = %+v, want only work item 7, Video's and Alice's\nlog:\n%s", listed, log.String())
	}
	var comment string
	for _, c := range fake.comments[6] {
		comment += c["text"].(string)
	}
	if !strings.Contains(comment, "carol@contoso.com took off the label team:video but is not in team Video") {
		t.Fatalf("work item 6 comments = %q", comment)
	}
}

func TestAnAutomationHidesALastJobOutsideTheCallersTeams(t *testing.T) {
	status := func() AutomationStatus {
		return AutomationStatus{Name: "nightly", LastTicket: &LastTicket{Ticket: tickets.Ticket{ID: "t_1", TeamID: "video"}}}
	}
	for name, test := range map[string]struct {
		scope  tickets.TeamScope
		hidden bool
	}{
		"teams off":    {tickets.TeamScope{}, false},
		"own team":     {tickets.TeamScope{Restricted: true, TeamIDs: []string{"video"}}, false},
		"another team": {tickets.TeamScope{Restricted: true, TeamIDs: []string{"platform"}}, true},
	} {
		got := status()
		got.HideLast(test.scope)
		if got.LastHidden != test.hidden || (got.LastTicket == nil) != test.hidden {
			t.Errorf("%s: hidden %v, last %v", name, got.LastHidden, got.LastTicket)
		}
	}
	never := AutomationStatus{Name: "new"}
	never.HideLast(tickets.TeamScope{Restricted: true})
	if never.LastHidden {
		t.Error("an automation that never ran says its last job is hidden")
	}
}
