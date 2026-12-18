package sources

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/tickets"
)

// approvedTeamsPlan is a job of team teamID, owned by owner, whose plan has
// tasks for planTeams: each approver approves its gate, and its file-issues
// step filed issues for the teams teamsOutput says.
func approvedTeamsPlan(t *testing.T, store *tickets.Store, teamID, owner, planTeams, issues, teamsOutput string, approvers ...tickets.GateApprover) tickets.Ticket {
	t.Helper()
	return approvedTeamsPlanIn(t, store, "owner/repo", teamID, owner, planTeams, issues, teamsOutput, approvers...)
}

// approvedTeamsPlanIn is approvedTeamsPlan for a plan in repo.
func approvedTeamsPlanIn(t *testing.T, store *tickets.Store, repo, teamID, owner, planTeams, issues, teamsOutput string, approvers ...tickets.GateApprover) tickets.Ticket {
	t.Helper()
	ctx := t.Context()
	plan, _, err := store.CreateTicket(ctx, tickets.NewTicket{Source: "api", Repo: repo, Title: "Plan", Body: "A big goal", Agent: "default", CreatedBy: "alice", SourceKey: "api:plan", TeamID: teamID, OwnerUserID: owner})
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
	runTo(tickets.RunWaiting, []protocol.StageResult{
		{Name: "plan-summary", Kind: "step", State: tickets.RunSucceeded, Outputs: map[string]string{protocol.PlanTeamsOutput: planTeams}},
		{Name: "approve-plan", Kind: "gate", State: tickets.RunWaiting},
	}, tickets.Transition{State: tickets.StateWaiting, Gate: &tickets.Gate{Step: "approve-plan", Message: "File these tasks?"}})
	for _, approver := range approvers {
		if _, err := store.ApproveGateFor(ctx, plan.ID, approver, "", "file-issues"); err != nil {
			t.Fatal(err)
		}
	}
	runTo(tickets.RunSucceeded, []protocol.StageResult{{Name: "file-issues", Kind: "step", State: tickets.RunSucceeded, Outputs: map[string]string{
		protocol.FiledIssuesOutput:     issues,
		protocol.FiledIssueTeamsOutput: teamsOutput,
	}}}, tickets.Transition{State: tickets.StateDone})
	return plan
}

func TestAPlansIssuesStartForTheirTasksTeams(t *testing.T) {
	p := newGHPolling(t)
	alice := githubMember(t, p.store, "alice", tickets.UserRoleMember)
	carol := githubMember(t, p.store, "carol", tickets.UserRoleMember)
	starter := githubMember(t, p.store, "starter", tickets.UserRoleMember)
	video := makeTeam(t, p.store, "Video", "team:video", alice, starter)
	platform := makeTeam(t, p.store, "Platform", "team:platform", carol)
	at := p.now.Add(-time.Hour)
	p.fake.addIssue("owner/repo", 1, "Add the room", "Make it.", "team:video", "", at)
	p.fake.addIssue("owner/repo", 2, "Add the API", "Make it.", "team:platform", "", at)
	p.fake.addIssue("owner/repo", 3, "Add the page", "Make it.", "team:video", "", at)
	plan := approvedTeamsPlan(t, p.store, video.ID, starter.ID, "team:video,team:platform", "1 2 3", "1=team:video;2=team:platform;3=team:platform",
		tickets.GateApprover{Name: "alice", UserID: alice.ID, TeamIDs: []string{video.ID}},
		tickets.GateApprover{Name: "carol", UserID: carol.ID, TeamIDs: []string{platform.ID}})

	p.poll(t)
	room := p.jobFor(t, 1)
	if room.TeamID != video.ID || room.OwnerUserID != alice.ID || room.ParentTicketID != plan.ID {
		t.Fatalf("job for 1 = team %q owner %q, want Video's, owned by alice, who approved for it", room.TeamID, room.OwnerUserID)
	}
	api := p.jobFor(t, 2)
	if api.TeamID != platform.ID || api.OwnerUserID != carol.ID {
		t.Fatalf("job for 2 = team %q owner %q, want Platform's, owned by carol", api.TeamID, api.OwnerUserID)
	}
	// 3 is Platform's task, but someone gave it Video's label: it waits.
	if p.hasJob(t, 3) {
		t.Fatalf("issue 3, relabeled to another team, started\nlog:\n%s", p.log.String())
	}
	if !strings.Contains(p.log.String(), "issue owner/repo#3 waits: it carries team Video's label") {
		t.Fatalf("log:\n%s", p.log.String())
	}
}

func TestAnAdminApprovedPlansIssuesAreOwnedByItsStarter(t *testing.T) {
	p := newGHPolling(t)
	carol := githubMember(t, p.store, "carol", tickets.UserRoleMember)
	starter := githubMember(t, p.store, "starter", tickets.UserRoleMember)
	video := makeTeam(t, p.store, "Video", "team:video", starter)
	makeTeam(t, p.store, "Platform", "team:platform", carol)
	p.fake.addIssue("owner/repo", 1, "Add the API", "Make it.", "team:platform", "", p.now.Add(-time.Hour))
	approvedTeamsPlan(t, p.store, video.ID, starter.ID, "team:platform", "1", "1=team:platform",
		tickets.GateApprover{Name: "admin", UserID: "u_admin", Admin: true})

	p.poll(t)
	if job := p.jobFor(t, 1); job.OwnerUserID != starter.ID || job.TeamID == video.ID {
		t.Fatalf("job = team %q owner %q, want Platform's, owned by the plan's starter", job.TeamID, job.OwnerUserID)
	}
}

func TestAnAzurePlansWorkItemsGoToWhoApprovedThemForTheirTeam(t *testing.T) {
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
	ctx := t.Context()
	alice := githubMember(t, store, "alice", tickets.UserRoleMember)
	carol := githubMember(t, store, "carol", tickets.UserRoleMember)
	for _, member := range []tickets.User{alice, carol} {
		if err := store.LinkAccount(ctx, tickets.LinkedAccount{UserID: member.ID, Provider: tickets.ProviderAzureDevOps, Organization: "contoso", Subject: "vsid-" + member.GitHubLogin, Email: member.GitHubLogin + "@contoso.com"}); err != nil {
			t.Fatal(err)
		}
	}
	video := makeTeam(t, store, "Video", "team-vi", alice)
	platform := makeTeam(t, store, "Platform", "team-pw", carol)
	// The plan, Video's and started by alice, filed a task for each team,
	// tagged with it.
	fake.items[10] = workItem(10, "User Story", "New", "team-vi", `Platform`, boardsSince.Add(-time.Hour))
	fake.items[11] = workItem(11, "User Story", "New", "team-pw", `Platform`, boardsSince.Add(-time.Hour))
	const repo = "dev.azure.com/contoso/Platform/api"
	approvedTeamsPlanIn(t, store, repo, video.ID, alice.ID, "team-vi,team-pw", "10 11", "10=team-vi;11=team-pw",
		tickets.GateApprover{Name: "alice", UserID: alice.ID, TeamIDs: []string{video.ID}},
		tickets.GateApprover{Name: "carol", UserID: carol.ID, TeamIDs: []string{platform.ID}})

	boards.People = store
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
	if err := poller.Poll(ctx); err != nil {
		t.Fatalf("poll: %v\n%s", err, log.String())
	}
	for id, want := range map[int]string{10: "alice@contoso.com", 11: "carol@contoso.com"} {
		if item := fake.items[id]; item.Fields.State != "Active" || item.Fields.Assignee() != want {
			t.Fatalf("work item %d: state %q, assigned to %q; want Active and %s\nlog:\n%s", id, item.Fields.State, item.Fields.Assignee(), want, log.String())
		}
	}
}
