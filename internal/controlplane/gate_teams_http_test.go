package controlplane

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/tickets"
)

// A plan's gate waits for a person of each team its tasks are for, or an
// admin; those teams see the plan, and a person of none of them cannot
// approve it.
func TestAPlanGateNeedsAPersonOfEachOfItsTeams(t *testing.T) {
	of := newOAuthFixture(t, "github:boss")
	ctx := t.Context()
	loaded := gatedFactory()
	of.server.factory = loaded
	of.server.engine.Factory = loaded
	if err := of.store.AddRepository(ctx, "owner/repo", "boss"); err != nil {
		t.Fatal(err)
	}
	giveProject(t, of.store, "owner/repo")
	of.gh.setIdentity(1, "boss", "Boss", "https://avatars.githubusercontent.com/u/1", []map[string]any{{"email": "boss@team.example", "primary": true, "verified": true}})
	_, admin := of.doOAuthLogin(t, "/", nil)
	alice, aliceCookie := of.createUserWithSession(t, 2, "alice", "alice@team.example", tickets.UserRoleMember)
	carol, carolCookie := of.createUserWithSession(t, 3, "carol", "carol@team.example", tickets.UserRoleMember)
	_, loneCookie := of.createUserWithSession(t, 4, "lone", "lone@team.example", tickets.UserRoleMember)
	video, err := of.store.CreateTeam(ctx, tickets.NewTeam{Name: "Video", Label: "team:video"})
	if err != nil {
		t.Fatal(err)
	}
	platform, err := of.store.CreateTeam(ctx, tickets.NewTeam{Name: "Platform", Label: "team:platform"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := of.store.AddTeamMember(ctx, video.ID, alice.ID, "boss"); err != nil {
		t.Fatal(err)
	}
	if _, err := of.store.AddTeamMember(ctx, platform.ID, carol.ID, "boss"); err != nil {
		t.Fatal(err)
	}
	if err := of.store.SetTeamsEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}

	// waitingPlan is a Video job whose plan has tasks for planTeams, at its
	// gate.
	waitingPlan := func(key, planTeams string) string {
		t.Helper()
		ticket, _, err := of.store.CreateTicket(ctx, tickets.NewTicket{Source: "api", Origin: tickets.OriginAPI, Repo: "owner/repo", Title: key, Body: "b", Agent: "default", SourceKey: "api:" + key, TeamID: video.ID})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := of.store.QueueRun(ctx, ticket.ID, protocol.StepsHarness); err != nil {
			t.Fatal(err)
		}
		runReq, err := of.server.engine.Assign(ctx, "vm-runner", tickets.RunnerOwner{}, []string{protocol.StepsHarness}, nil, false, nil, nil)
		if err != nil || runReq == nil || runReq.TicketID != ticket.ID {
			t.Fatalf("assign = %+v (want %s), err = %v", runReq, ticket.ID, err)
		}
		if len(runReq.TeamLabels) != 2 || runReq.TeamLabel != "team:video" {
			t.Fatalf("run request teams = %q %q, want the job's and every team's labels", runReq.TeamLabel, runReq.TeamLabels)
		}
		if err := of.server.engine.Complete(ctx, runReq.RunID, protocol.Completion{
			State:      tickets.RunWaiting,
			GateStep:   "approve-spec",
			Checkpoint: &protocol.Checkpoint{FailedStep: "approve-spec", HeadSHA: "111", Patch: []byte("p")},
			Stages: []protocol.StageResult{
				{Name: "spec", Kind: "step", State: "succeeded", Outputs: map[string]string{protocol.PlanTeamsOutput: planTeams}},
				{Name: "approve-spec", Kind: "gate", State: protocol.StageWaiting},
			},
		}); err != nil {
			t.Fatal(err)
		}
		return ticket.ID
	}
	approve := func(id string, cookie *http.Cookie) (int, tickets.Ticket) {
		t.Helper()
		rec := of.doReq(http.MethodPost, "/api/v1/tickets/"+id+"/approve", cookie, "", nil)
		var ticket tickets.Ticket
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &ticket); err != nil {
				t.Fatal(err)
			}
		}
		return rec.Code, ticket
	}

	both := waitingPlan("both-teams", "team:video,team:platform")
	// Platform sees the Video job its tasks are in; someone of no team of it
	// does not.
	if code := of.doReq(http.MethodGet, "/api/v1/tickets/"+both, carolCookie, "", nil).Code; code != http.StatusOK {
		t.Fatalf("carol reading the plan = %d, want 200", code)
	}
	if code, _ := approve(both, loneCookie); code != http.StatusNotFound {
		t.Fatalf("lone approving = %d, want 404", code)
	}
	code, partial := approve(both, carolCookie)
	if code != http.StatusOK || partial.State != tickets.StateWaiting || partial.Gate == nil || len(partial.Gate.TeamStatus) != 2 {
		t.Fatalf("carol approving = %d %+v, want the plan still waiting for Video", code, partial)
	}
	if status := partial.Gate.TeamStatus; status[0].Name != "Video" || status[0].ApprovedBy != "" || status[1].Name != "Platform" || status[1].ApprovedBy != "carol" {
		t.Fatalf("team status = %+v", status)
	}
	if code, opened := approve(both, aliceCookie); code != http.StatusOK || opened.State != tickets.StateWorking {
		t.Fatalf("alice approving = %d %s, want the gate open", code, opened.State)
	}

	// A Video member sees a plan of Video's whose tasks are all
	// Platform's, but only Platform, or an admin, approves it.
	platformOnly := waitingPlan("platform-only", "team:platform")
	if code, _ := approve(platformOnly, aliceCookie); code != http.StatusForbidden {
		t.Fatalf("alice approving Platform's tasks = %d, want 403", code)
	}
	if code, opened := approve(platformOnly, admin); code != http.StatusOK || opened.State != tickets.StateWorking {
		t.Fatalf("admin approving = %d %s, want the gate open", code, opened.State)
	}
}
