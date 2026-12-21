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

func TestBoardsReassignsAWorkItemToTheRunnersOwner(t *testing.T) {
	boards, fake := newBoards(t)
	boards.People = people{
		"usr_alice": {Organization: "contoso", Email: "alice@contoso.com", Name: "Alice"},
		"usr_dave":  {Organization: "contoso", Email: "dave@contoso.com", Name: "Dave"},
	}
	fake.items[7].Fields.AssignedTo.UniqueName = "alice@contoso.com"
	if err := boards.Reassign(t.Context(), "Platform/7", "usr_alice", "usr_dave"); err != nil {
		t.Fatal(err)
	}
	if got := fake.items[7].Fields.Assignee(); got != "dave@contoso.com" {
		t.Fatalf("assigned to %q, want dave", got)
	}
	if text := fake.comments[7][0]["text"].(string); !strings.Contains(text, "assigned this work item to Dave, whose runner is running the job") {
		t.Fatalf("comment = %q", text)
	}
}

func TestBoardsReassignKeepsAnAssigneeAPersonChose(t *testing.T) {
	boards, fake := newBoards(t)
	boards.People = people{
		"usr_alice": {Organization: "contoso", Email: "alice@contoso.com"},
		"usr_dave":  {Organization: "contoso", Email: "dave@contoso.com"},
	}
	// Someone gave the work item to Carol after Machinist gave it to Alice.
	fake.items[7].Fields.AssignedTo.UniqueName = "carol@contoso.com"
	if err := boards.Reassign(t.Context(), "Platform/7", "usr_alice", "usr_dave"); err != nil {
		t.Fatal(err)
	}
	if got := fake.items[7].Fields.Assignee(); got != "carol@contoso.com" || len(fake.patches) != 0 || len(fake.comments[7]) != 0 {
		t.Fatalf("assigned to %q, patches %+v, comments %+v; want carol's, untouched", got, fake.patches, fake.comments[7])
	}
}

func TestBoardsReassignSaysWhyItCannot(t *testing.T) {
	for _, test := range []struct {
		name    string
		people  people
		refused bool
		want    string
	}{
		{name: "no linked account", people: people{"usr_alice": {Organization: "contoso", Email: "alice@contoso.com"}}, want: "have not linked an Azure DevOps account for contoso"},
		{name: "someone the organization refuses", people: people{"usr_alice": {Organization: "contoso", Email: "alice@contoso.com"}, "usr_dave": {Organization: "contoso", Email: "dave@contoso.com"}}, refused: true, want: "runner is running this job, but Machinist could not assign this work item to them: TF401320"},
	} {
		t.Run(test.name, func(t *testing.T) {
			boards, fake := newBoards(t)
			boards.People = test.people
			if test.refused {
				fake.strangers = []string{"dave@contoso.com"}
			}
			fake.items[7].Fields.AssignedTo.UniqueName = "alice@contoso.com"
			if err := boards.Reassign(t.Context(), "Platform/7", "usr_alice", "usr_dave"); err != nil {
				t.Fatal(err)
			}
			if got := fake.items[7].Fields.Assignee(); got != "alice@contoso.com" {
				t.Fatalf("assigned to %q, want alice still", got)
			}
			if text := fake.comments[7][0]["text"].(string); !strings.Contains(text, test.want) {
				t.Fatalf("comment = %q, want it to say %q", text, test.want)
			}
		})
	}
}

// TestBoardsWorkItemFollowsTheRunnerThatRunsItsJob starts a job from a work
// item, has a teammate's runner take it, and then the owner's own runner take
// a retry: the work item goes to whoever's runner runs the job now.
func TestBoardsWorkItemFollowsTheRunnerThatRunsItsJob(t *testing.T) {
	boards, fake := newBoards(t)
	store, err := tickets.Open(filepath.Join(t.TempDir(), "tickets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	boards.People = store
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
		if err := store.LinkAccount(t.Context(), tickets.LinkedAccount{UserID: user.User.ID, Provider: tickets.ProviderAzureDevOps, Organization: "contoso", Subject: "vsid-" + name, Name: strings.ToUpper(name[:1]) + name[1:], Email: name + "@contoso.com"}); err != nil {
			t.Fatal(err)
		}
		return user.User
	}
	alice, dave := member("alice"), member("dave")
	makeTeam(t, store, "Platform", "team:platform", alice, dave)
	fake.items[7].Fields.Tags = "team:platform; machinist"
	fake.updates[7] = []map[string]any{tagUpdate("alice@contoso.com", boardsSince.Add(10*time.Minute), "", "team:platform; machinist")}

	var log bytes.Buffer
	poller := &Poller{
		Tracker: boards,
		Rules:   TrackerRules{AllowedUsers: []string{"alice@contoso.com"}, CaseInsensitiveUsers: true, Repositories: repos},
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
	assignee := func() string { return fake.items[7].Fields.Assignee() }

	poll()
	listed, err := store.ListTickets(t.Context(), tickets.TicketFilter{})
	if err != nil || len(listed) != 1 || listed[0].OwnerUserID != alice.ID {
		t.Fatalf("jobs = %+v, %v; want alice's job\n%s", listed, err, log.String())
	}
	job := listed[0]
	if got := assignee(); got != "alice@contoso.com" {
		t.Fatalf("after start, assigned to %q, want alice", got)
	}

	// Dave's runner, shared with Platform, takes Alice's job.
	if _, err := store.QueueRun(t.Context(), job.ID, protocol.StepsHarness); err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimRunAs(t.Context(), "dave-pc", []string{protocol.StepsHarness}, time.Now().Add(-time.Minute), func(tickets.Ticket) (bool, string) { return true, dave.ID })
	if err != nil || claim == nil {
		t.Fatalf("claim = %+v, %v", claim, err)
	}
	poll()
	if got := assignee(); got != "dave@contoso.com" {
		t.Fatalf("with dave's runner on it, assigned to %q, want dave\n%s", got, log.String())
	}
	var comments []string
	for _, comment := range fake.comments[7] {
		comments = append(comments, comment["text"].(string))
	}
	if !strings.Contains(strings.Join(comments, "\n"), "assigned this work item to Dave, whose runner is running the job") {
		t.Fatalf("comments = %q", comments)
	}
	// Another poll changes nothing.
	patches := len(fake.patches)
	poll()
	if len(fake.patches) != patches {
		t.Fatalf("a second poll patched the work item again: %+v", fake.patches[patches:])
	}

	// Dave's runner is lost; Alice's own runner takes the retry, and the
	// work item goes back to her.
	if _, err := store.ExpireLeases(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.QueueRun(t.Context(), job.ID, protocol.StepsHarness); err != nil {
		t.Fatal(err)
	}
	if claim, err := store.ClaimRun(t.Context(), "alice-pc", []string{protocol.StepsHarness}, time.Now().Add(time.Hour), nil); err != nil || claim == nil {
		t.Fatalf("claim = %+v, %v", claim, err)
	}
	poll()
	if got := assignee(); got != "alice@contoso.com" {
		t.Fatalf("with alice's runner on it, assigned to %q, want alice", got)
	}
}
