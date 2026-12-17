package controlplane

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/tickets"
)

func TestTeamsLimitWhoSeesAndStartsJobs(t *testing.T) {
	of := newOAuthFixture(t, "github:boss")
	ctx := t.Context()
	if err := of.store.AddRepository(ctx, "owner/repo", "boss"); err != nil {
		t.Fatal(err)
	}
	giveProject(t, of.store, "owner/repo")
	of.gh.setIdentity(1, "boss", "Boss", "https://avatars.githubusercontent.com/u/1", []map[string]any{{"email": "boss@team.example", "primary": true, "verified": true}})
	_, admin := of.doOAuthLogin(t, "/", nil)
	alice, aliceCookie := of.createUserWithSession(t, 2, "alice", "alice@team.example", tickets.UserRoleMember)
	carol, carolCookie := of.createUserWithSession(t, 3, "carol", "carol@team.example", tickets.UserRoleMember)
	viewer, viewerCookie := of.createUserWithSession(t, 4, "obs", "obs@team.example", tickets.UserRoleViewer)
	_, loneCookie := of.createUserWithSession(t, 5, "lone", "lone@team.example", tickets.UserRoleMember)

	decode := func(rec interface{ Result() *http.Response }, into any) {
		t.Helper()
		if err := json.NewDecoder(rec.Result().Body).Decode(into); err != nil {
			t.Fatal(err)
		}
	}

	// Only admins manage teams.
	if rec := of.doReq(http.MethodPost, "/api/v1/teams", aliceCookie, "", map[string]string{"name": "Video", "label": "team:video"}); rec.Code != http.StatusForbidden {
		t.Fatalf("member creating a team = %d", rec.Code)
	}
	var video, platform teamView
	rec := of.doReq(http.MethodPost, "/api/v1/teams", admin, "", map[string]string{"name": "Video", "label": "team:video"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	decode(rec, &video)
	rec = of.doReq(http.MethodPost, "/api/v1/teams", admin, "", map[string]string{"name": "Platform", "label": "team:platform"})
	decode(rec, &platform)
	if rec := of.doReq(http.MethodPost, "/api/v1/teams", admin, "", map[string]string{"name": "video", "label": "team:other"}); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate name = %d", rec.Code)
	}
	if rec := of.doReq(http.MethodPost, "/api/v1/teams", admin, "", map[string]string{"name": "Bad", "label": "a;b"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad label = %d", rec.Code)
	}
	for _, member := range []struct{ team, user string }{{video.ID, alice.ID}, {video.ID, viewer.ID}, {platform.ID, carol.ID}} {
		if rec := of.doReq(http.MethodPost, "/api/v1/teams/"+member.team+"/members", admin, "", map[string]string{"user_id": member.user}); rec.Code != http.StatusOK {
			t.Fatalf("add member = %d: %s", rec.Code, rec.Body.String())
		}
	}

	job := func(key, team string) tickets.Ticket {
		t.Helper()
		ticket, _, err := of.store.CreateTicket(ctx, tickets.NewTicket{Source: "api", Origin: tickets.OriginAPI, Repo: "owner/repo", Title: key, Body: "b", Agent: "default", SourceKey: "api:" + key, TeamID: team})
		if err != nil {
			t.Fatal(err)
		}
		return ticket
	}
	videoJob, platformJob, noTeamJob := job("video-job", video.ID), job("platform-job", platform.ID), job("no-team-job", "")
	platformRun, err := of.store.QueueRun(ctx, platformJob.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	listed := func(cookie *http.Cookie) []string {
		t.Helper()
		rec := of.doReq(http.MethodGet, "/api/v1/tickets", cookie, "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("list = %d: %s", rec.Code, rec.Body.String())
		}
		var page tickets.TicketPage
		decode(rec, &page)
		var titles []string
		for _, ticket := range page.Tickets {
			titles = append(titles, ticket.Title)
		}
		slices.Sort(titles)
		return titles
	}
	all := []string{"no-team-job", "platform-job", "video-job"}

	// While teams are off, everyone sees every job.
	if got := listed(aliceCookie); !slices.Equal(got, all) {
		t.Fatalf("teams off: alice sees %v", got)
	}
	if rec := of.doReq(http.MethodPut, "/api/v1/settings/teams", aliceCookie, "", map[string]bool{"enabled": true}); rec.Code != http.StatusForbidden {
		t.Fatalf("member turning teams on = %d", rec.Code)
	}
	if rec := of.doReq(http.MethodPut, "/api/v1/settings/teams", admin, "", map[string]bool{"enabled": true}); rec.Code != http.StatusOK {
		t.Fatalf("turn teams on = %d: %s", rec.Code, rec.Body.String())
	}

	// With teams on, members and viewers see their teams' jobs; admins all.
	for name, want := range map[string][]string{"admin": all, "alice": {"video-job"}, "viewer": {"video-job"}, "carol": {"platform-job"}, "lone": nil} {
		cookie := map[string]*http.Cookie{"admin": admin, "alice": aliceCookie, "viewer": viewerCookie, "carol": carolCookie, "lone": loneCookie}[name]
		if got := listed(cookie); !slices.Equal(got, want) {
			t.Errorf("%s sees %v, want %v", name, got, want)
		}
	}
	// Another team's job, or one with no team, is not found.
	for _, path := range []string{
		"/api/v1/tickets/" + platformJob.ID,
		"/api/v1/tickets/" + noTeamJob.ID,
		"/machinist/jobs/" + platformJob.ID,
		"/api/v1/runs/" + platformRun.ID + "/events",
	} {
		if rec := of.doReq(http.MethodGet, path, aliceCookie, "", nil); rec.Code != http.StatusNotFound {
			t.Errorf("alice GET %s = %d, want 404", path, rec.Code)
		}
	}
	if rec := of.doReq(http.MethodPost, "/api/v1/tickets/"+platformJob.ID+"/cancel", aliceCookie, "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("alice cancelling Platform's job = %d, want 404", rec.Code)
	}
	if rec := of.doReq(http.MethodGet, "/api/v1/tickets/"+videoJob.ID, aliceCookie, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("alice GET her team's job = %d", rec.Code)
	}
	if rec := of.doReq(http.MethodGet, "/api/v1/tickets/"+platformJob.ID, admin, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("admin GET Platform's job = %d", rec.Code)
	}

	// A job someone starts is their team's; they cannot start one for
	// another team, nor any when they are in none.
	run := func(cookie *http.Cookie, key, team string) (int, string) {
		t.Helper()
		body := map[string]any{"key": key, "preset": "default", "vars": map[string]string{"repo": "owner/repo"}, "prompt": "hi"}
		if team != "" {
			body["team"] = team
		}
		rec := of.doReq(http.MethodPost, "/machinist/run", cookie, "", body)
		var started struct {
			Team string `json:"team"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &started)
		return rec.Code, started.Team
	}
	if code, team := run(aliceCookie, "a1", ""); code != http.StatusCreated || team != video.ID {
		t.Fatalf("alice's job: %d, team %q, want Video", code, team)
	}
	if code, _ := run(aliceCookie, "a2", "Platform"); code != http.StatusBadRequest {
		t.Fatalf("alice starting Platform's job = %d, want 400", code)
	}
	if code, _ := run(loneCookie, "l1", ""); code != http.StatusBadRequest {
		t.Fatalf("someone in no team starting a job = %d, want 400", code)
	}
	if code, team := run(admin, "b1", "team:platform"); code != http.StatusCreated || team != platform.ID {
		t.Fatalf("admin's job for Platform: %d, team %q", code, team)
	}

	// The teams a member may start jobs for.
	rec = of.doReq(http.MethodGet, "/api/v1/me/teams", aliceCookie, "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"Video"`) || strings.Contains(rec.Body.String(), "Platform") || strings.Contains(rec.Body.String(), "members") {
		t.Fatalf("alice's teams = %d: %s", rec.Code, rec.Body.String())
	}

	// A busy team is not deleted.
	if rec := of.doReq(http.MethodDelete, "/api/v1/teams/"+video.ID, admin, "", nil); rec.Code != http.StatusConflict {
		t.Fatalf("deleting a busy team = %d, want 409", rec.Code)
	}

	// MCP: a token acts for its owner, and sees what they see.
	token, err := of.store.CreateOwnedToken(ctx, tickets.NewToken{Name: "alice-mcp", Role: tickets.RoleOperator, Scope: tickets.ScopeRun, OwnerUserID: alice.ID})
	if err != nil {
		t.Fatal(err)
	}
	call := func(tool string, arguments map[string]any) string {
		rec := of.doReq(http.MethodPost, "/mcp", nil, token, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": arguments}})
		return rec.Body.String()
	}
	if body := call("list_jobs", map[string]any{}); !strings.Contains(body, "video-job") || strings.Contains(body, "platform-job") || strings.Contains(body, "no-team-job") {
		t.Fatalf("MCP list_jobs = %s", body)
	}
	if body := call("get_job", map[string]any{"id": platformJob.ID}); !strings.Contains(body, "not found") {
		t.Fatalf("MCP get_job of Platform's job = %s", body)
	}

	// Nor do the lists around jobs show another team's: a runner shows it only
	// as a busy slot, and an automation only that it is hidden.
	if err := of.store.RecordRunner(ctx, "desk", "local", nil, nil, 2, true, nil); err != nil {
		t.Fatal(err)
	}
	if claim, err := of.store.ClaimRun(ctx, "desk", []string{protocol.StepsHarness}, time.Now().Add(time.Hour), func(ticket tickets.Ticket) bool { return ticket.ID == platformJob.ID }); err != nil || claim == nil {
		t.Fatalf("claim = %v, %v", claim, err)
	}
	if rec := of.doReq(http.MethodGet, "/api/v1/runners", aliceCookie, "", nil); !strings.Contains(rec.Body.String(), `"hidden":true`) || strings.Contains(rec.Body.String(), platformJob.ID) || strings.Contains(rec.Body.String(), "platform-job") {
		t.Fatalf("alice's runners = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := of.doReq(http.MethodGet, "/api/v1/runners", carolCookie, "", nil); !strings.Contains(rec.Body.String(), platformJob.ID) {
		t.Fatalf("carol's runners = %d: %s", rec.Code, rec.Body.String())
	}

	// A repeated key does not hand back another team's job.
	if code, _ := run(aliceCookie, "b1", ""); code != http.StatusConflict {
		t.Fatalf("alice repeating the key of Platform's job = %d, want 409", code)
	}
	if code, _ := run(aliceCookie, "a1", ""); code != http.StatusOK {
		t.Fatalf("alice repeating her own key = %d, want 200", code)
	}
	if body := call("run_job", map[string]any{"repo": "owner/repo", "prompt": "hi", "key": "b1"}); !strings.Contains(body, "not one of your teams") {
		t.Fatalf("MCP run_job with the key of Platform's job = %s", body)
	}

	// Turned off again, teams limit nobody.
	if rec := of.doReq(http.MethodPut, "/api/v1/settings/teams", admin, "", map[string]bool{"enabled": false}); rec.Code != http.StatusOK {
		t.Fatalf("turn teams off = %d", rec.Code)
	}
	if got := listed(loneCookie); len(got) != 5 {
		t.Fatalf("teams off: lone sees %v, want every job", got)
	}
}
