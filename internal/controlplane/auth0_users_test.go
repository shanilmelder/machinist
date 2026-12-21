package controlplane

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/tickets"
)

// fakeAuth0User is a user in the fake tenant.
type fakeAuth0User struct {
	ID            string              `json:"user_id"`
	Email         string              `json:"email"`
	EmailVerified bool                `json:"email_verified"`
	Name          string              `json:"name,omitempty"`
	Blocked       bool                `json:"blocked"`
	LoginsCount   int                 `json:"logins_count"`
	AppMetadata   map[string]any      `json:"app_metadata"`
	Identities    []map[string]string `json:"identities"`
	Roles         []string            `json:"-"`
}

// fakeManagement is the Management API of the fake tenant.
type fakeManagement struct {
	base    string
	mu      sync.Mutex
	users   map[string]*fakeAuth0User
	roles   map[string]string // name -> ID
	tickets []map[string]any
	made    int
	// down makes every change fail.
	down bool
}

func newFakeManagement(fa *fakeAuth0) *fakeManagement {
	fm := &fakeManagement{base: fa.server.URL, users: map[string]*fakeAuth0User{}, roles: map[string]string{"machinist-admin": "rol_a", "engineer": "rol_m", "guest": "rol_v", "billing": "rol_b"}}
	fa.mgmt = fm
	return fm
}

// add puts a user in the tenant, signed in through connection.
func (fm *fakeManagement) add(id, email, connection string, verified bool, roles ...string) {
	fm.mu.Lock()
	defer fm.mu.Unlock()
	fm.users[id] = &fakeAuth0User{ID: id, Email: email, EmailVerified: verified, LoginsCount: 3, AppMetadata: map[string]any{}, Identities: []map[string]string{{"connection": connection}}, Roles: roles}
}

// user is a copy of one user, or nil.
func (fm *fakeManagement) user(id string) *fakeAuth0User {
	fm.mu.Lock()
	defer fm.mu.Unlock()
	if user, ok := fm.users[id]; ok {
		copied := *user
		copied.Roles = slices.Clone(user.Roles)
		slices.Sort(copied.Roles)
		return &copied
	}
	return nil
}

// byEmail is the one user with email, or nil.
func (fm *fakeManagement) byEmail(email string) *fakeAuth0User {
	fm.mu.Lock()
	var id string
	for _, user := range fm.users {
		if user.Email == email {
			id = user.ID
		}
	}
	fm.mu.Unlock()
	return fm.user(id)
}

func (fm *fakeManagement) teams(id string) []string {
	user := fm.user(id)
	if user == nil {
		return nil
	}
	var names []string
	list, _ := user.AppMetadata["machinist_teams"].([]any)
	for _, name := range list {
		names = append(names, name.(string))
	}
	return names
}

func (fm *fakeManagement) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fm.mu.Lock()
	defer fm.mu.Unlock()
	answer := func(status int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if body != nil {
			_ = json.NewEncoder(w).Encode(body)
		}
	}
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	if r.URL.Path == "/oauth/token" {
		if in["grant_type"] != "client_credentials" || in["client_id"] != "a0-client" || in["client_secret"] != "a0-secret" || in["audience"] != fm.base+"/api/v2/" {
			answer(http.StatusForbidden, map[string]string{"error": "access_denied"})
			return
		}
		answer(http.StatusOK, map[string]any{"access_token": "mgmt-token", "expires_in": 86400})
		return
	}
	if r.Header.Get("Authorization") != "Bearer mgmt-token" {
		answer(http.StatusUnauthorized, map[string]string{"message": "no token"})
		return
	}
	if fm.down && r.Method != http.MethodGet {
		answer(http.StatusServiceUnavailable, map[string]string{"message": "the tenant is down"})
		return
	}
	path := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v2/"), "/")
	switch {
	case path[0] == "users-by-email":
		found := []*fakeAuth0User{}
		for _, user := range fm.users {
			if user.Email == r.URL.Query().Get("email") {
				found = append(found, user)
			}
		}
		answer(http.StatusOK, found)
	case path[0] == "roles":
		found := []map[string]string{}
		for name, id := range fm.roles {
			if strings.Contains(name, r.URL.Query().Get("name_filter")) {
				found = append(found, map[string]string{"id": id, "name": name})
			}
		}
		answer(http.StatusOK, found)
	case path[0] == "tickets":
		fm.tickets = append(fm.tickets, in)
		answer(http.StatusCreated, map[string]string{"ticket": fmt.Sprintf("%s/lo/reset?ticket=t%d#", fm.base, len(fm.tickets))})
	case path[0] == "users" && len(path) == 1:
		fm.made++
		id := fmt.Sprintf("auth0|made%d", fm.made)
		password, _ := in["password"].(string)
		if len(password) < 16 || in["connection"] != config.DefaultAuth0Connection {
			answer(http.StatusBadRequest, map[string]string{"message": "bad user"})
			return
		}
		metadata, _ := in["app_metadata"].(map[string]any)
		user := &fakeAuth0User{ID: id, Email: in["email"].(string), AppMetadata: metadata, Identities: []map[string]string{{"connection": config.DefaultAuth0Connection}}}
		fm.users[id] = user
		answer(http.StatusCreated, user)
	default:
		user, ok := fm.users[path[1]]
		if !ok {
			answer(http.StatusNotFound, map[string]string{"message": "no such user"})
			return
		}
		if len(path) == 3 && path[2] == "roles" {
			ids, _ := in["roles"].([]any)
			names := map[string]string{}
			for name, id := range fm.roles {
				names[id] = name
			}
			switch r.Method {
			case http.MethodGet:
				list := []map[string]string{}
				for _, name := range user.Roles {
					list = append(list, map[string]string{"id": fm.roles[name], "name": name})
				}
				answer(http.StatusOK, list)
			case http.MethodPost:
				for _, id := range ids {
					user.Roles = append(user.Roles, names[id.(string)])
				}
				answer(http.StatusNoContent, nil)
			case http.MethodDelete:
				user.Roles = slices.DeleteFunc(user.Roles, func(name string) bool { return slices.Contains(ids, any(fm.roles[name])) })
				answer(http.StatusNoContent, nil)
			}
			return
		}
		switch r.Method {
		case http.MethodGet:
			answer(http.StatusOK, user)
		case http.MethodDelete:
			delete(fm.users, user.ID)
			answer(http.StatusNoContent, nil)
		case http.MethodPatch:
			if blocked, ok := in["blocked"].(bool); ok {
				user.Blocked = blocked
			}
			if metadata, ok := in["app_metadata"].(map[string]any); ok {
				for key, value := range metadata {
					user.AppMetadata[key] = value
				}
			}
			answer(http.StatusOK, user)
		}
	}
}

// keepsUsersInAuth0 turns on auth.auth0.manage_users, with a role for each
// Machinist role.
func keepsUsersInAuth0(cfg *config.Config) {
	cfg.Auth.Auth0.ManageUsers = true
	cfg.Auth.Auth0.Connection = config.DefaultAuth0Connection
	cfg.Auth.Auth0.ManagementDomain = "tenant.example"
	cfg.Auth.Auth0.Roles = map[string]string{"machinist-admin": "admin", "engineer": "member", "guest": "viewer"}
}

func TestMachinistKeepsItsPeopleInAuth0(t *testing.T) {
	af := newAuth0Fixture(t, keepsUsersInAuth0)
	tenant := newFakeManagement(af.auth0)
	mail := &fakeMailer{}
	af.server.mailer = mail

	af.auth0.signIn("auth0|ada", "ada@example.com", true, []string{"machinist-admin"}, nil, nil)
	_, ada := af.signIn(t, "/auth/auth0/start")
	if status, reply := af.call(t, http.MethodGet, "/api/v1/team/members", nil, ada); status != http.StatusOK || reply["keeps_users"] != true || reply["roles_managed"] != false || reply["email_only"] != true {
		t.Fatalf("members = %d %v", status, reply)
	}

	// Inviting Bob makes his Auth0 user, gives it the member role and emails
	// him a link to choose his password, which then opens the invite.
	status, made := af.call(t, http.MethodPost, "/api/v1/team/invites", map[string]string{"role": "member", "email": "Bob@Example.com"}, ada)
	bob := tenant.byEmail("bob@example.com")
	if status != http.StatusCreated || made["emailed"] != true || bob == nil || !slices.Equal(bob.Roles, []string{"engineer"}) || bob.AppMetadata["machinist_invited"] != true {
		t.Fatalf("invite = %d %v, Auth0 user %+v", status, made, bob)
	}
	ticket := tenant.tickets[len(tenant.tickets)-1]
	if made["invite_url"] != tenant.base+"/lo/reset?ticket=t1#" || ticket["user_id"] != bob.ID || ticket["mark_email_as_verified"] != true || !strings.HasPrefix(ticket["result_url"].(string), "https://machinist.example.com/#/invite#") {
		t.Fatalf("invite link = %v, ticket %v", made["invite_url"], ticket)
	}
	if len(mail.sent) != 1 || !strings.Contains(mail.sent[0], "choose your password") || !strings.Contains(mail.sent[0], "as member") || !strings.Contains(mail.sent[0], "ticket=t1") {
		t.Fatalf("mail = %q", mail.sent)
	}

	// Carol signs in with Google already: her invite gives that user the
	// viewer role and goes straight to Machinist.
	tenant.add("google-oauth2|carol", "carol@example.com", "google-oauth2", true, "billing")
	status, made = af.call(t, http.MethodPost, "/api/v1/team/invites", map[string]string{"role": "viewer", "email": "carol@example.com"}, ada)
	if carol := tenant.user("google-oauth2|carol"); status != http.StatusCreated || !strings.HasPrefix(made["invite_url"].(string), "https://machinist.example.com/#/invite#") || !slices.Equal(carol.Roles, []string{"billing", "guest"}) {
		t.Fatalf("Carol's invite = %d %v, Auth0 %+v", status, made, carol)
	}
	carolInvite := made["invite"].(map[string]any)["id"].(string)

	// Revoking takes back what the invites gave: Carol keeps her own user
	// and other roles; the user made for Bob goes.
	if status, _ := af.call(t, http.MethodDelete, "/api/v1/team/invites/"+carolInvite, nil, ada); status != http.StatusNoContent {
		t.Fatalf("revoke Carol = %d", status)
	}
	if carol := tenant.user("google-oauth2|carol"); carol == nil || !slices.Equal(carol.Roles, []string{"billing"}) {
		t.Fatalf("Carol after revoke = %+v", carol)
	}
	_, invites := af.call(t, http.MethodGet, "/api/v1/team/invites", nil, ada)
	bobInvite := invites["invites"].([]any)[0].(map[string]any)["id"].(string)
	if status, _ := af.call(t, http.MethodDelete, "/api/v1/team/invites/"+bobInvite, nil, ada); status != http.StatusNoContent || tenant.user(bob.ID) != nil {
		t.Fatalf("revoke Bob = %d, Auth0 still has %+v", status, tenant.user(bob.ID))
	}

	// Asked again, Bob accepts: he chose his password, which verified his
	// email, and signs in as the member Auth0 now says he is.
	if status, _ := af.call(t, http.MethodPost, "/api/v1/team/invites", map[string]string{"role": "member", "email": "bob@example.com"}, ada); status != http.StatusCreated {
		t.Fatalf("invite Bob again = %d", status)
	}
	bob = tenant.byEmail("bob@example.com")
	af.auth0.signIn(bob.ID, "bob@example.com", true, []string{"engineer"}, []string{}, nil)
	where, bobSession := af.signIn(t, "/auth/auth0/start")
	if where != "/" {
		t.Fatalf("Bob signs in = %q", where)
	}
	bobID := af.me(t, bobSession)["user"].(map[string]any)["id"].(string)

	// Roles and access set in Machinist are Auth0's from then on.
	if status, reply := af.call(t, http.MethodPatch, "/api/v1/team/members/"+bobID, map[string]string{"role": "admin"}, ada); status != http.StatusOK || reply["role"] != "admin" || !slices.Equal(tenant.user(bob.ID).Roles, []string{"machinist-admin"}) {
		t.Fatalf("make Bob admin = %d %v, Auth0 %+v", status, reply, tenant.user(bob.ID))
	}
	if status, _ := af.call(t, http.MethodPatch, "/api/v1/team/members/"+bobID, map[string]bool{"disabled": true}, ada); status != http.StatusOK || !tenant.user(bob.ID).Blocked {
		t.Fatalf("disable Bob = %d, Auth0 %+v", status, tenant.user(bob.ID))
	}
	if status, _ := af.call(t, http.MethodPatch, "/api/v1/team/members/"+bobID, map[string]bool{"disabled": false}, ada); status != http.StatusOK || tenant.user(bob.ID).Blocked {
		t.Fatalf("enable Bob = %d", status)
	}

	// So are teams, by name, for the teams claim.
	status, created := af.call(t, http.MethodPost, "/api/v1/teams", map[string]string{"name": "Platform", "label": "team-pf"}, ada)
	if status != http.StatusCreated {
		t.Fatalf("make team = %d %v", status, created)
	}
	teamID := created["id"].(string)
	if status, _ := af.call(t, http.MethodPost, "/api/v1/teams/"+teamID+"/members", map[string]string{"user_id": bobID}, ada); status != http.StatusOK || !slices.Equal(tenant.teams(bob.ID), []string{"Platform"}) {
		t.Fatalf("add Bob = %d, Auth0 teams %v", status, tenant.teams(bob.ID))
	}
	if status, _ := af.call(t, http.MethodPatch, "/api/v1/teams/"+teamID, map[string]string{"name": "Platform Eng"}, ada); status != http.StatusOK || !slices.Equal(tenant.teams(bob.ID), []string{"Platform Eng"}) {
		t.Fatalf("rename = %d, Auth0 teams %v", status, tenant.teams(bob.ID))
	}
	if status, _ := af.call(t, http.MethodDelete, "/api/v1/teams/"+teamID+"/members/"+bobID, nil, ada); status != http.StatusOK || len(tenant.teams(bob.ID)) != 0 {
		t.Fatalf("remove Bob = %d, Auth0 teams %v", status, tenant.teams(bob.ID))
	}

	// When Auth0 refuses, Machinist changes nothing.
	tenant.mu.Lock()
	tenant.down = true
	tenant.mu.Unlock()
	if status, _ := af.call(t, http.MethodPatch, "/api/v1/team/members/"+bobID, map[string]string{"role": "viewer"}, ada); status != http.StatusBadGateway {
		t.Fatalf("role with Auth0 down = %d", status)
	}
	if member, _ := af.store.FindUserByIDOrLogin(t.Context(), bobID); member.Role != "admin" {
		t.Fatalf("Bob's role after a refusal = %q", member.Role)
	}
	if status, _ := af.call(t, http.MethodPost, "/api/v1/teams/"+teamID+"/members", map[string]string{"user_id": bobID}, ada); status != http.StatusBadGateway {
		t.Fatalf("team with Auth0 down = %d", status)
	}
	if team, _ := af.store.Team(t.Context(), teamID); team.HasMember(bobID) {
		t.Fatal("Bob joined a team Auth0 never heard of")
	}
	if status, _ := af.call(t, http.MethodPost, "/api/v1/team/invites", map[string]string{"role": "member", "email": "dan@example.com"}, ada); status != http.StatusBadGateway {
		t.Fatalf("invite with Auth0 down = %d", status)
	}
	if _, invites := af.call(t, http.MethodGet, "/api/v1/team/invites", nil, ada); len(invites["invites"].([]any)) != 0 {
		t.Fatalf("invites after a refusal = %v", invites)
	}
}

func TestMovingMembersToAuth0KeepsTheirHistory(t *testing.T) {
	af := newAuth0Fixture(t, keepsUsersInAuth0)
	tenant := newFakeManagement(af.auth0)
	mail := &fakeMailer{}
	af.server.mailer = mail
	ctx := t.Context()

	// Members from before Auth0: Boss and Dev signed in with GitHub, Ghost
	// gave no email, and Gone is disabled.
	member := func(id, login, email, role string) tickets.User {
		t.Helper()
		if login != "boss" {
			if _, _, err := af.store.CreateInvite(ctx, role, login, "", "cli"); err != nil {
				t.Fatal(err)
			}
		}
		profile := tickets.GitHubProfile{ID: id, Login: login, Name: login}
		if email != "" {
			profile.PrimaryEmail, profile.VerifiedEmails = email, []string{email}
		}
		if _, err := af.store.ResolveGitHubLogin(ctx, profile, "github:boss", ""); err != nil {
			t.Fatal(err)
		}
		user, err := af.store.FindUserByIDOrLogin(ctx, login)
		if err != nil {
			t.Fatal(err)
		}
		return user
	}
	boss := member("1", "boss", "boss@example.com", "admin")
	dev := member("2", "dev", "dev@example.com", "member")
	ghost := member("3", "ghost", "", "viewer")
	gone := member("4", "gone", "gone@example.com", "member")
	disabled := true
	if _, err := af.store.UpdateUser(ctx, gone.ID, nil, &disabled); err != nil {
		t.Fatal(err)
	}
	platform, err := af.store.CreateTeam(ctx, tickets.NewTeam{Name: "Platform", Label: "team-pf"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := af.store.AddTeamMember(ctx, platform.ID, dev.ID, "cli"); err != nil {
		t.Fatal(err)
	}
	// Dev already signs in to Auth0 with Google.
	tenant.add("google-oauth2|dev", "dev@example.com", "google-oauth2", true)
	secret, _, err := af.store.CreateUserSession(ctx, boss.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	session := &http.Cookie{Name: secureSessionCookie, Value: secret}

	_, members := af.call(t, http.MethodGet, "/api/v1/team/members", nil, session)
	if without := members["without_auth0"].([]any); len(without) != 4 {
		t.Fatalf("without Auth0 = %v", without)
	}
	status, reply := af.call(t, http.MethodPost, "/api/v1/team/members/auth0", nil, session)
	if status != http.StatusOK {
		t.Fatalf("move = %d %v", status, reply)
	}
	outcomes := map[string]string{}
	for _, raw := range reply["moves"].([]any) {
		move := raw.(map[string]any)
		outcomes[move["user_id"].(string)] = fmt.Sprint(move["outcome"], " ", move["reason"], " ", move["emailed"])
	}
	want := map[string]string{
		boss.ID:  "made <nil> true",
		dev.ID:   "found <nil> <nil>",
		ghost.ID: "skipped no email address <nil>",
		gone.ID:  "skipped disabled <nil>",
	}
	for id, outcome := range want {
		if outcomes[id] != outcome {
			t.Fatalf("moves = %v, want %v", outcomes, want)
		}
	}
	bossUser := tenant.byEmail("boss@example.com")
	if bossUser == nil || !slices.Equal(bossUser.Roles, []string{"machinist-admin"}) || bossUser.AppMetadata["machinist_invited"] != false {
		t.Fatalf("Boss in Auth0 = %+v", bossUser)
	}
	if devUser := tenant.user("google-oauth2|dev"); !slices.Equal(devUser.Roles, []string{"engineer"}) || !slices.Equal(tenant.teams(devUser.ID), []string{"Platform"}) {
		t.Fatalf("Dev in Auth0 = %+v", devUser)
	}
	if len(mail.sent) != 1 || !strings.HasPrefix(mail.sent[0], "boss@example.com\n") || !strings.Contains(mail.sent[0], "ticket=t1") {
		t.Fatalf("mail = %q", mail.sent)
	}
	if ticket := tenant.tickets[0]; ticket["result_url"] != "https://machinist.example.com/" || ticket["ttl_sec"] != float64(tickets.InviteTTL/time.Second) {
		t.Fatalf("ticket = %v", ticket)
	}

	// Boss signs in through Auth0 as the member he always was.
	af.auth0.signIn(bossUser.ID, "boss@example.com", true, []string{"machinist-admin"}, []string{}, nil)
	where, bossSession := af.signIn(t, "/auth/auth0/start")
	if where != "/" || af.me(t, bossSession)["user"].(map[string]any)["id"] != boss.ID {
		t.Fatalf("Boss signs in = %q", where)
	}

	// Moving again leaves alone those already moved.
	_, members = af.call(t, http.MethodGet, "/api/v1/team/members", nil, session)
	if without := members["without_auth0"].([]any); len(without) != 2 {
		t.Fatalf("without Auth0 after = %v", without)
	}
	_, reply = af.call(t, http.MethodPost, "/api/v1/team/members/auth0", nil, session)
	if moves := reply["moves"].([]any); len(moves) != 2 || tenant.made != 1 {
		t.Fatalf("second move = %v, made %d users", moves, tenant.made)
	}
	if !strings.Contains(af.logs.String(), "member.moved_to_auth0") {
		t.Fatal("the audit log does not say who was moved")
	}
}
