package tickets

import (
	"errors"
	"slices"
	"testing"
)

// addUser puts a person in the store, as an invite or sign-in would.
func addUser(t *testing.T, store *Store, id, login, role string) {
	t.Helper()
	if _, err := store.q().ExecContext(t.Context(), `INSERT INTO users(id,role,github_login,name,created_at,updated_at) VALUES(?,?,?,?,?,?)`, id, role, login, login, stamp(store.now()), stamp(store.now())); err != nil {
		t.Fatal(err)
	}
}

func TestTeamsAreOffUntilTurnedOn(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	if on, err := store.TeamsEnabled(ctx); err != nil || on {
		t.Fatalf("TeamsEnabled = %v, %v; want off", on, err)
	}
	if err := store.SetTeamsEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	if on, err := store.TeamsEnabled(ctx); err != nil || !on {
		t.Fatalf("TeamsEnabled = %v, %v; want on", on, err)
	}
	if err := store.SetTeamsEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	if on, err := store.TeamsEnabled(ctx); err != nil || on {
		t.Fatalf("TeamsEnabled = %v, %v; want off again", on, err)
	}
}

func TestTeamsAreMadeChangedAndDeleted(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	addUser(t, store, "u_alice", "alice", UserRoleMember)
	addUser(t, store, "u_bob", "bob", UserRoleViewer)

	video, err := store.CreateTeam(ctx, NewTeam{Name: " Video ", Label: " team:video ", CreatedBy: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	if video.Name != "Video" || video.Label != "team:video" || video.CreatedBy != "admin" || len(video.Members) != 0 || video.ID == "" {
		t.Fatalf("team = %+v", video)
	}
	if _, err := store.CreateTeam(ctx, NewTeam{Name: "VIDEO", Label: "team:other"}); !errors.Is(err, ErrTeamExists) {
		t.Fatalf("same name: err = %v, want ErrTeamExists", err)
	}
	if _, err := store.CreateTeam(ctx, NewTeam{Name: "Other", Label: "Team:Video"}); !errors.Is(err, ErrTeamExists) {
		t.Fatalf("same label: err = %v, want ErrTeamExists", err)
	}
	for _, label := range []string{"", "a;b", "a,b", "tab\there"} {
		if _, err := store.CreateTeam(ctx, NewTeam{Name: "Bad", Label: label}); err == nil {
			t.Errorf("label %q was accepted", label)
		}
	}
	platform, err := store.CreateTeam(ctx, NewTeam{Name: "Platform", Label: "team:platform"})
	if err != nil {
		t.Fatal(err)
	}

	if video, err = store.AddTeamMember(ctx, video.ID, "u_alice", "admin"); err != nil {
		t.Fatal(err)
	}
	if video, err = store.AddTeamMember(ctx, video.ID, "u_alice", "admin"); err != nil || !slices.Equal(video.Members, []string{"u_alice"}) {
		t.Fatalf("adding twice: members = %v, err = %v", video.Members, err)
	}
	if _, err := store.AddTeamMember(ctx, video.ID, "u_nobody", "admin"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown user: err = %v, want ErrNotFound", err)
	}
	// One person can be in several teams.
	if _, err := store.AddTeamMember(ctx, platform.ID, "u_alice", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddTeamMember(ctx, platform.ID, "u_bob", "admin"); err != nil {
		t.Fatal(err)
	}
	mine, err := store.UserTeams(ctx, "u_alice")
	if err != nil || len(mine) != 2 || mine[0].Name != "Platform" || mine[1].Name != "Video" {
		t.Fatalf("UserTeams = %+v, err = %v", mine, err)
	}

	name, label := "Video & Audio", "team:av"
	if _, err := store.UpdateTeam(ctx, video.ID, TeamChange{Label: ptr("team:platform")}); !errors.Is(err, ErrTeamExists) {
		t.Fatalf("taking another team's label: err = %v", err)
	}
	video, err = store.UpdateTeam(ctx, video.ID, TeamChange{Name: &name, Label: &label})
	if err != nil || video.Name != name || video.Label != label || !video.HasMember("u_alice") {
		t.Fatalf("updated = %+v, err = %v", video, err)
	}
	if platform, err = store.RemoveTeamMember(ctx, platform.ID, "u_alice"); err != nil || !slices.Equal(platform.Members, []string{"u_bob"}) {
		t.Fatalf("after removal: members = %v, err = %v", platform.Members, err)
	}

	// A team with a job going cannot be deleted; once the job ends it can.
	ticket, _, err := store.CreateTicket(ctx, NewTicket{Source: "api", Repo: "owner/repo", Title: "t", Body: "b", Agent: "default", SourceKey: "api:1", TeamID: video.ID})
	if err != nil || ticket.TeamID != video.ID {
		t.Fatalf("ticket = %+v, err = %v", ticket, err)
	}
	if err := store.DeleteTeam(ctx, video.ID); !errors.Is(err, ErrTeamBusy) {
		t.Fatalf("delete busy team: err = %v, want ErrTeamBusy", err)
	}
	if _, err := store.Cancel(ctx, ticket.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteTeam(ctx, video.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Team(ctx, video.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted team: err = %v", err)
	}
	if mine, err := store.UserTeams(ctx, "u_alice"); err != nil || len(mine) != 0 {
		t.Fatalf("UserTeams after delete = %+v, err = %v", mine, err)
	}
	// The ended job keeps the team, so only admins see it from then on.
	if kept, err := store.Ticket(ctx, ticket.ID); err != nil || kept.TeamID != video.ID {
		t.Fatalf("ticket after delete = %+v, err = %v", kept, err)
	}
}

func TestTeamScopeLimitsJobLists(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	for i, team := range []string{"team_a", "team_b", ""} {
		if _, _, err := store.CreateTicket(ctx, NewTicket{Source: "api", Origin: OriginWeb, Repo: "owner/repo", Title: "t", Body: "b", Agent: "default", SourceKey: "api:" + string(rune('a'+i)), TeamID: team}); err != nil {
			t.Fatal(err)
		}
	}
	count := func(scope TeamScope) (int, int) {
		page, err := store.ListTicketsPage(ctx, TicketFilter{Teams: scope})
		if err != nil {
			t.Fatal(err)
		}
		board, err := store.ListBoardTickets(ctx, TicketFilter{Teams: scope}, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(board.Tickets) != len(page.Tickets) {
			t.Fatalf("board lists %d jobs, list %d", len(board.Tickets), len(page.Tickets))
		}
		return len(page.Tickets), page.Counts.Queued
	}
	if listed, queued := count(TeamScope{}); listed != 3 || queued != 3 {
		t.Fatalf("unrestricted: listed %d, counted %d; want 3, 3", listed, queued)
	}
	if listed, queued := count(TeamScope{Restricted: true, TeamIDs: []string{"team_a"}}); listed != 1 || queued != 1 {
		t.Fatalf("team a: listed %d, counted %d; want 1, 1", listed, queued)
	}
	if listed, queued := count(TeamScope{Restricted: true, TeamIDs: []string{"team_a", "team_b"}}); listed != 2 || queued != 2 {
		t.Fatalf("teams a and b: listed %d, counted %d; want 2, 2", listed, queued)
	}
	// Someone in no team sees no job, not even one with no team.
	if listed, queued := count(TeamScope{Restricted: true}); listed != 0 || queued != 0 {
		t.Fatalf("no team: listed %d, counted %d; want 0, 0", listed, queued)
	}
	if !(TeamScope{}).Allows("") || (TeamScope{Restricted: true}).Allows("") || !(TeamScope{Restricted: true, TeamIDs: []string{"x"}}).Allows("x") {
		t.Fatal("TeamScope.Allows")
	}
}

func TestTeamOfLabels(t *testing.T) {
	all := []Team{{ID: "a", Label: "team:video"}, {ID: "b", Label: "team:platform"}}
	if team, found, err := TeamOfLabels(all, []string{"bug", " Team:Video "}); err != nil || !found || team.ID != "a" {
		t.Fatalf("one label: %+v, %v, %v", team, found, err)
	}
	if _, found, err := TeamOfLabels(all, []string{"bug"}); err != nil || found {
		t.Fatalf("no label: %v, %v", found, err)
	}
	if _, _, err := TeamOfLabels(all, []string{"team:video", "team:platform"}); err == nil {
		t.Fatal("two teams' labels were accepted")
	}
}

func ptr(value string) *string { return &value }
