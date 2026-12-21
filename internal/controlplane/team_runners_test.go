package controlplane

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/tickets"
)

func TestPeopleShareTheirRunnersWithTheirTeams(t *testing.T) {
	of := newOAuthFixture(t, "github:boss")
	dev, devCookie := of.createUserWithSession(t, 2, "dev", "dev@team.example", tickets.UserRoleMember)

	rec := of.doReq(http.MethodPost, "/api/v1/me/runners", devCookie, "", map[string]any{"name": "dev-laptop", "team_shared": true})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: status %d: %s", rec.Code, rec.Body)
	}
	var created CreatedRunner
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if len(created.Runners) != 1 || !created.Runners[0].TeamShared || created.Runners[0].Shareable {
		t.Fatalf("created = %+v", created.Runners)
	}
	if owner, err := of.store.RunnerOwnership(t.Context(), "dev-laptop"); err != nil || owner != (tickets.RunnerOwner{UserID: dev.ID, TeamShared: true}) {
		t.Fatalf("ownership = %+v, %v", owner, err)
	}

	// Turning team sharing off leaves the other setting alone.
	if rec := of.doReq(http.MethodPatch, "/api/v1/me/runners/dev-laptop", devCookie, "", map[string]any{"shareable": true}); rec.Code != http.StatusOK {
		t.Fatalf("patch shareable: status %d: %s", rec.Code, rec.Body)
	}
	rec = of.doReq(http.MethodPatch, "/api/v1/me/runners/dev-laptop", devCookie, "", map[string]any{"team_shared": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch team_shared: status %d: %s", rec.Code, rec.Body)
	}
	var listed struct {
		Runners []MyRunner `json:"runners"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil || len(listed.Runners) != 1 || listed.Runners[0].TeamShared || !listed.Runners[0].Shareable {
		t.Fatalf("runners = %+v, %v", listed.Runners, err)
	}
	if rec := of.doReq(http.MethodPatch, "/api/v1/me/runners/dev-laptop", devCookie, "", map[string]any{}); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty patch: status %d", rec.Code)
	}
}

// A teammate's runner shared with the team can take a job whose owner's own
// runner is offline, so the job waits for nothing. On a repository Machinist
// has no accounts for as that teammate, it waits, and the job page and the
// Runners page say whose accounts are missing.
func TestQueuedRunsSayATeammatesRunnerCanTakeThem(t *testing.T) {
	of := newOAuthFixture(t, "github:boss")
	ctx := t.Context()
	alice, aliceCookie := of.createUserWithSession(t, 2, "alice", "alice@team.example", tickets.UserRoleMember)
	dave, _ := of.createUserWithSession(t, 3, "dave", "dave@team.example", tickets.UserRoleMember)
	platform, err := of.store.CreateTeam(ctx, tickets.NewTeam{Name: "Platform", Label: "team-pw"})
	if err != nil {
		t.Fatal(err)
	}
	for _, person := range []tickets.User{alice, dave} {
		if _, err := of.store.AddTeamMember(ctx, platform.ID, person.ID, "boss"); err != nil {
			t.Fatal(err)
		}
	}
	if err := of.store.SetTeamsEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := of.store.CreateOwnedToken(ctx, tickets.NewToken{Name: "alice-pc", Role: tickets.RoleRunner, OwnerUserID: alice.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := of.store.CreateOwnedToken(ctx, tickets.NewToken{Name: "dave-pc", Role: tickets.RoleRunner, OwnerUserID: dave.ID, TeamShared: true}); err != nil {
		t.Fatal(err)
	}
	if err := of.store.RecordRunner(ctx, "dave-pc", "local", []string{protocol.StepsHarness}, nil, 1, true, nil); err != nil {
		t.Fatal(err)
	}
	job := func(key, repo string) tickets.Ticket {
		t.Helper()
		ticket, _, err := of.store.CreateTicket(ctx, tickets.NewTicket{Source: "api", Repo: repo, Title: key, Body: "Do it", Agent: "default", CreatedBy: "alice", OwnerUserID: alice.ID, TeamID: platform.ID, SourceKey: key})
		if err != nil {
			t.Fatal(err)
		}
		return ticket
	}
	onGitHub := job("github-job", "owner/repo")
	// This Machinist is not connected to Azure DevOps, so it has no accounts
	// to run an Azure DevOps job as Dave.
	onAzure := job("azure-job", "dev.azure.com/contoso/proj/repo")
	if err := of.server.engine.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	detail := func(ticket tickets.Ticket) map[string]json.RawMessage {
		t.Helper()
		rec := of.doReq(http.MethodGet, "/api/v1/tickets/"+ticket.ID, aliceCookie, "", nil)
		var body map[string]json.RawMessage
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
			t.Fatalf("detail: status %d: %s", rec.Code, rec.Body)
		}
		return body
	}

	if wait, ok := detail(onGitHub)["waiting_for_runner"]; ok {
		t.Fatalf("github job waits for %s; dave's runner can take it", wait)
	}
	var wait runnerWait
	if err := json.Unmarshal(detail(onAzure)["waiting_for_runner"], &wait); err != nil || wait.Owner != "Alice" || !slices.Equal(wait.NoAccounts, []string{"Dave"}) {
		t.Fatalf("azure job waits for %+v, %v; want alice's runner, dave without accounts", wait, err)
	}

	rec := of.doReq(http.MethodGet, "/api/v1/runners", aliceCookie, "", nil)
	var fleet struct {
		Queue tickets.Queue `json:"queue"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &fleet) != nil {
		t.Fatalf("runners: status %d: %s", rec.Code, rec.Body)
	}
	if blocked := fleet.Queue.Blocked; len(blocked) != 1 || blocked[0].Owner != "alice" || blocked[0].OwnerName != "Alice" || !slices.Equal(blocked[0].NoAccounts, []string{"Dave"}) || blocked[0].Waiting != 1 {
		t.Fatalf("blocked = %+v; want only the azure job, waiting for alice's runner", blocked)
	}

	// Dave's runner takes the GitHub job as Dave, and the job page names him.
	request, err := of.server.engine.Assign(ctx, "dave-pc", tickets.RunnerOwner{UserID: dave.ID, TeamShared: true}, []string{protocol.StepsHarness}, nil, true, protocol.Features, nil)
	if err != nil || request == nil || request.TicketID != onGitHub.ID {
		t.Fatalf("dave's runner got %+v, %v; want the github job", request, err)
	}
	var acting map[string]string
	if err := json.Unmarshal(detail(onGitHub)["acting"], &acting); err != nil || acting[dave.ID] != "Dave" {
		t.Fatalf("acting = %v, %v; want dave named", acting, err)
	}
}
