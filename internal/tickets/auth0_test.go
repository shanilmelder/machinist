package tickets

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

func TestAuth0SignInNeedsAnInviteAndTakesItsRoleFromAuth0(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	// Another admin, so Ada may be disabled below.
	addUser(t, store, "u_root", "root", UserRoleAdmin)
	ada := Auth0Profile{Subject: "auth0|ada", Name: "Ada", Email: "Ada@Example.com", EmailVerified: true, Role: UserRoleMember}

	if _, err := store.ResolveAuth0Login(ctx, ada, "", ""); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("uninvited = %v, want ErrNotInvited", err)
	}
	// An unverified email matches no invite on its own.
	invite, _, err := store.CreateInvite(ctx, UserRoleViewer, "", "ada@example.com", "cli")
	if err != nil {
		t.Fatal(err)
	}
	unverified := ada
	unverified.EmailVerified = false
	if _, err := store.ResolveAuth0Login(ctx, unverified, "", ""); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("unverified email = %v, want ErrNotInvited", err)
	}
	// A verified one does, and the role is Auth0's, not the invite's.
	result, err := store.ResolveAuth0Login(ctx, ada, "", "")
	if err != nil || result.Outcome != "invited" || result.InviteID != invite.ID || result.User.Role != UserRoleMember || result.User.Email != "ada@example.com" {
		t.Fatalf("invited = %+v, %v", result, err)
	}
	// Next time Auth0 says admin, and she is one.
	ada.Role = UserRoleAdmin
	again, err := store.ResolveAuth0Login(ctx, ada, "", "")
	if err != nil || again.Outcome != "existing" || again.User.ID != result.User.ID || again.User.Role != UserRoleAdmin || again.RoleWas != UserRoleMember {
		t.Fatalf("again = %+v, %v", again, err)
	}
	if user, err := store.FindUserByIDOrLogin(ctx, result.User.ID); err != nil || user.Role != UserRoleAdmin {
		t.Fatalf("stored role = %q, %v", user.Role, err)
	}
	// The same role again changes nothing.
	if same, err := store.ResolveAuth0Login(ctx, ada, "", ""); err != nil || same.RoleWas != "" {
		t.Fatalf("same role = %+v, %v", same, err)
	}

	// Disabled in Machinist, she stays out whatever Auth0 says.
	disabled := true
	if _, err := store.UpdateUser(ctx, result.User.ID, nil, &disabled); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResolveAuth0Login(ctx, ada, "", ""); !errors.Is(err, ErrUserDisabled) {
		t.Fatalf("disabled = %v, want ErrUserDisabled", err)
	}
}

func TestAuth0SignInThroughAnInviteLinkTakesAnyAddressButNotAGitHubInvite(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	byLogin, _, err := store.CreateInvite(ctx, UserRoleMember, "ada-codes", "", "cli")
	if err != nil {
		t.Fatal(err)
	}
	ada := Auth0Profile{Subject: "google-oauth2|1", Email: "ada.personal@example.com", Role: UserRoleViewer}
	if _, err := store.ResolveAuth0Login(ctx, ada, "", byLogin.ID); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("GitHub invite = %v, want ErrNotInvited", err)
	}
	byEmail, _, err := store.CreateInvite(ctx, UserRoleMember, "", "ada@work.example", "cli")
	if err != nil {
		t.Fatal(err)
	}
	result, err := store.ResolveAuth0Login(ctx, ada, "", byEmail.ID)
	if err != nil || result.Outcome != "invited" || result.User.Role != UserRoleViewer {
		t.Fatalf("through link = %+v, %v", result, err)
	}
	accounts, err := store.LinkedAccounts(ctx, result.User.ID)
	if err != nil || len(accounts) != 1 || accounts[0].Provider != ProviderAuth0 || accounts[0].Subject != "google-oauth2|1" {
		t.Fatalf("linked = %+v, %v", accounts, err)
	}
	// The link works once.
	other := Auth0Profile{Subject: "auth0|other", Role: UserRoleViewer}
	if _, err := store.ResolveAuth0Login(ctx, other, "", byEmail.ID); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("used link = %v, want ErrNotInvited", err)
	}
	// Her only way to sign in stays.
	if err := store.UnlinkAccount(ctx, result.User.ID, ProviderAuth0); !errors.Is(err, ErrLastSignIn) {
		t.Fatalf("unlink = %v, want ErrLastSignIn", err)
	}
}

func TestAuth0SignInBootstrapsTheFirstAdminOnce(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	ada := Auth0Profile{Subject: "auth0|ada", Email: "ada@example.com", Role: UserRoleAdmin}
	if _, err := store.ResolveAuth0Login(ctx, ada, "email:ada@example.com", ""); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("unverified bootstrap = %v, want ErrNotInvited", err)
	}
	ada.EmailVerified = true
	result, err := store.ResolveAuth0Login(ctx, ada, "email:ada@example.com", "")
	if err != nil || result.Outcome != "bootstrapped" || result.User.Role != UserRoleAdmin || result.User.InvitedBy != "bootstrap" {
		t.Fatalf("bootstrap = %+v, %v", result, err)
	}
	// It works once: a second account with that email is not let in by it.
	if _, err := store.ResolveAuth0Login(ctx, Auth0Profile{Subject: "github|9", Email: "ada@example.com", EmailVerified: true, Role: UserRoleAdmin}, "email:ada@example.com", ""); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("second bootstrap = %v, want ErrNotInvited", err)
	}
}

func TestAuth0SignInTakesOverAnExistingMemberByVerifiedEmail(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	addUser(t, store, "u_bob", "bob", UserRoleAdmin)
	addUser(t, store, "u_twin1", "twin1", UserRoleMember)
	addUser(t, store, "u_twin2", "twin2", UserRoleMember)
	for id, email := range map[string]string{"u_bob": "bob@example.com", "u_twin1": "twin@example.com", "u_twin2": "twin@example.com"} {
		if _, err := store.q().ExecContext(ctx, `UPDATE users SET email = ? WHERE id = ?`, email, id); err != nil {
			t.Fatal(err)
		}
	}
	bob := Auth0Profile{Subject: "auth0|bob", Name: "Bob", Email: "bob@example.com", Role: UserRoleMember}
	if _, err := store.ResolveAuth0Login(ctx, bob, "", ""); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("unverified takeover = %v, want ErrNotInvited", err)
	}
	bob.EmailVerified = true
	result, err := store.ResolveAuth0Login(ctx, bob, "", "")
	if err != nil || result.Outcome != "linked" || result.User.ID != "u_bob" || result.User.Role != UserRoleMember || result.RoleWas != UserRoleAdmin {
		t.Fatalf("takeover = %+v, %v", result, err)
	}
	// Another Auth0 account with his email does not take him over too.
	if _, err := store.ResolveAuth0Login(ctx, Auth0Profile{Subject: "auth0|bob2", Email: "bob@example.com", EmailVerified: true, Role: UserRoleMember}, "", ""); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("second account = %v, want ErrNotInvited", err)
	}
	// An email two members share names neither.
	if _, err := store.ResolveAuth0Login(ctx, Auth0Profile{Subject: "auth0|twin", Email: "twin@example.com", EmailVerified: true, Role: UserRoleMember}, "", ""); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("shared email = %v, want ErrNotInvited", err)
	}
}

func TestAuth0SignInPutsTheMemberInExactlyTheTeamsAuth0Names(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	platform, err := store.CreateTeam(ctx, NewTeam{Name: "Platform", Label: "team-pf"})
	if err != nil {
		t.Fatal(err)
	}
	web, err := store.CreateTeam(ctx, NewTeam{Name: "Web", Label: "team-web"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CreateInvite(ctx, UserRoleMember, "", "ada@example.com", "cli"); err != nil {
		t.Fatal(err)
	}
	ada := Auth0Profile{Subject: "auth0|ada", Email: "ada@example.com", EmailVerified: true, Role: UserRoleMember, Teams: []string{"TEAM-PF", "Design"}}
	result, err := store.ResolveAuth0Login(ctx, ada, "", "")
	if err != nil || !slices.Equal(result.Joined, []string{platform.ID}) || len(result.Left) != 0 {
		t.Fatalf("first = %+v, %v", result, err)
	}
	ada.Teams = []string{"web"}
	result, err = store.ResolveAuth0Login(ctx, ada, "", "")
	if err != nil || !slices.Equal(result.Joined, []string{web.ID}) || !slices.Equal(result.Left, []string{platform.ID}) {
		t.Fatalf("moved = %+v, %v", result, err)
	}
	mine, err := store.UserTeams(ctx, result.User.ID)
	if err != nil || len(mine) != 1 || mine[0].ID != web.ID {
		t.Fatalf("teams = %+v, %v", mine, err)
	}
	// Teams left to Machinist are not touched.
	ada.Teams = nil
	if result, err = store.ResolveAuth0Login(ctx, ada, "", ""); err != nil || len(result.Joined)+len(result.Left) != 0 {
		t.Fatalf("unmanaged = %+v, %v", result, err)
	}
	// No teams from Auth0 is none at all.
	ada.Teams = []string{}
	if result, err = store.ResolveAuth0Login(ctx, ada, "", ""); err != nil || !slices.Equal(result.Left, []string{web.ID}) {
		t.Fatalf("none = %+v, %v", result, err)
	}
}

func TestAnOlderSQLiteDatabaseKeepsItsOrganizationsAndTakesAuth0(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tickets.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	addUser(t, store, "u_ada", "ada", UserRoleMember)
	store.Close()

	// The tables as a Machinist from before Auth0 made them, holding a token
	// for each of two organizations.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`DROP TABLE linked_accounts`,
		`CREATE TABLE linked_accounts (
  user_id TEXT NOT NULL REFERENCES users(id),
  provider TEXT NOT NULL CHECK (provider IN ('github', 'microsoft', 'azure_devops')),
  subject TEXT NOT NULL CHECK (subject != ''),
  name TEXT NOT NULL DEFAULT '',
  email TEXT NOT NULL DEFAULT '',
  secret TEXT NOT NULL DEFAULT '',
  organization TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (user_id, provider, organization),
  UNIQUE (provider, organization, subject))`,
		`INSERT INTO linked_accounts VALUES('u_ada', 'azure_devops', 'vsid-1', 'Ada', 'ada@contoso.com', 'contoso-token', 'contoso', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
		`INSERT INTO linked_accounts VALUES('u_ada', 'azure_devops', 'vsid-1', 'Ada', 'ada@contoso.com', 'fabrikam-token', 'fabrikam', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
		`DROP TABLE oauth_transactions`,
		`CREATE TABLE oauth_transactions (
  id_hash TEXT PRIMARY KEY,
  provider TEXT NOT NULL CHECK (provider IN ('github', 'microsoft', 'mcp')),
  state TEXT NOT NULL,
  pkce_verifier TEXT NOT NULL,
  return_to TEXT NOT NULL DEFAULT '/',
  invite_id TEXT REFERENCES invites(id),
  link_user_id TEXT NOT NULL DEFAULT '',
  nonce TEXT NOT NULL DEFAULT '',
  mcp_server TEXT NOT NULL DEFAULT '',
  mcp_account TEXT NOT NULL DEFAULT '',
  expires_at TEXT NOT NULL,
  created_at TEXT NOT NULL)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	db.Close()

	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for organization, secret := range map[string]string{"contoso": "contoso-token", "fabrikam": "fabrikam-token"} {
		if found, err := store.LinkedAzureDevOps(ctx, "u_ada", organization); err != nil || found.Secret != secret {
			t.Fatalf("%s token after the upgrade = %+v, %v", organization, found, err)
		}
	}
	if err := store.LinkAccount(ctx, LinkedAccount{UserID: "u_ada", Provider: ProviderAuth0, Subject: "auth0|ada"}); err != nil {
		t.Fatalf("link Auth0 after the upgrade: %v", err)
	}
	if _, err := store.BeginOAuth(ctx, OAuthTransaction{Provider: ProviderAuth0, State: "s", PKCEVerifier: "v", Nonce: "n"}); err != nil {
		t.Fatalf("begin an Auth0 handshake after the upgrade: %v", err)
	}
}
