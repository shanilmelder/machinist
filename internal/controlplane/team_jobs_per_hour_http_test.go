package controlplane

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/owainlewis/machinist/internal/tickets"
)

func TestAnAdminSetsATeamsJobsPerHour(t *testing.T) {
	of := newOAuthFixture(t, "github:boss")
	of.gh.setIdentity(1, "boss", "Boss", "https://avatars.githubusercontent.com/u/1", []map[string]any{{"email": "boss@team.example", "primary": true, "verified": true}})
	_, admin := of.doOAuthLogin(t, "/", nil)
	_, aliceCookie := of.createUserWithSession(t, 2, "alice", "alice@team.example", tickets.UserRoleMember)

	var video teamView
	rec := of.doReq(http.MethodPost, "/api/v1/teams", admin, "", map[string]string{"name": "Video", "label": "team:video"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.NewDecoder(rec.Body).Decode(&video); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/teams/" + video.ID

	if rec := of.doReq(http.MethodPatch, path, aliceCookie, "", map[string]int{"jobs_per_hour": 50}); rec.Code != http.StatusForbidden {
		t.Fatalf("a member setting jobs per hour = %d, want 403", rec.Code)
	}
	rec = of.doReq(http.MethodPatch, path, admin, "", map[string]int{"jobs_per_hour": 25})
	if rec.Code != http.StatusOK {
		t.Fatalf("set = %d: %s", rec.Code, rec.Body.String())
	}
	var updated teamView
	if err := json.NewDecoder(rec.Body).Decode(&updated); err != nil {
		t.Fatal(err)
	}
	if updated.JobsPerHour != 25 || updated.Label != "team:video" {
		t.Fatalf("updated = %+v, want 25 jobs per hour", updated)
	}
	for _, bad := range []int{-1, tickets.MaxTeamJobsPerHour + 1} {
		if rec := of.doReq(http.MethodPatch, path, admin, "", map[string]int{"jobs_per_hour": bad}); rec.Code != http.StatusBadRequest {
			t.Errorf("jobs per hour %d = %d, want 400", bad, rec.Code)
		}
	}
	rec = of.doReq(http.MethodGet, "/api/v1/teams", admin, "", nil)
	var listed struct {
		Teams []teamView `json:"teams"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Teams) != 1 || listed.Teams[0].JobsPerHour != 25 {
		t.Fatalf("listed = %+v, want the team with 25 jobs per hour", listed.Teams)
	}
}
