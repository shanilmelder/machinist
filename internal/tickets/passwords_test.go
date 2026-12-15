package tickets

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestAnEmailInviteIsAcceptedWithAPasswordForItsAddress(t *testing.T) {
	store, _ := openAuthTestStore(t)
	ctx := t.Context()
	byLogin, _, err := store.CreateInvite(ctx, UserRoleMember, "ada", "", "cli")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AcceptInviteWithPassword(ctx, byLogin.ID, "Ada", "hash-1"); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("a GitHub login invite took a password: %v", err)
	}
	invite, _, err := store.CreateInvite(ctx, UserRoleViewer, "", "Ada@Contoso.com", "cli")
	if err != nil {
		t.Fatal(err)
	}
	result, err := store.AcceptInviteWithPassword(ctx, invite.ID, " Ada Lovelace ", "hash-1")
	if err != nil || result.Outcome != "invited" || result.User.Role != UserRoleViewer || result.User.Email != "ada@contoso.com" || result.User.Name != "Ada Lovelace" {
		t.Fatalf("accept = %+v, %v", result, err)
	}
	if _, err := store.AcceptInviteWithPassword(ctx, invite.ID, "Again", "hash-2"); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("an invite was accepted twice: %v", err)
	}
	password, user, err := store.PasswordByEmail(ctx, " ADA@contoso.com ")
	if err != nil || password.Hash != "hash-1" || user.ID != result.User.ID {
		t.Fatalf("by email = %+v %+v, %v", password, user, err)
	}
	// The address is taken now: neither a new invite nor another member may
	// use it.
	if _, _, err := store.CreateInvite(ctx, UserRoleMember, "", "ada@contoso.com", "cli"); !errors.Is(err, ErrInviteConflict) {
		t.Fatalf("invite to a taken address: %v", err)
	}
	other, _, _ := store.CreateInvite(ctx, UserRoleMember, "grace", "", "cli")
	grace, err := store.ResolveGitHubLogin(ctx, GitHubProfile{ID: "9", Login: "grace"}, "", other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetPassword(ctx, grace.User.ID, "ada@contoso.com", "hash-g"); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("a second member took the address: %v", err)
	}
	if err := store.SetPassword(ctx, grace.User.ID, "grace@example.com", "hash-g"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetPassword(ctx, grace.User.ID, "not an email", "hash-g"); err == nil {
		t.Fatal("a password was set for something that is not an email address")
	}
}

func TestAPasswordIsOneWayToSignIn(t *testing.T) {
	store, _ := openAuthTestStore(t)
	ctx := t.Context()
	invite, _, _ := store.CreateInvite(ctx, UserRoleMember, "", "ada@contoso.com", "cli")
	ada, err := store.AcceptInviteWithPassword(ctx, invite.ID, "Ada", "hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RemovePassword(ctx, ada.User.ID); !errors.Is(err, ErrLastSignIn) {
		t.Fatalf("removed the only way to sign in: %v", err)
	}
	// With GitHub linked, either may go, but not both.
	if _, err := store.LinkGitHub(ctx, ada.User.ID, GitHubProfile{ID: "303", Login: "ada-codes"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UnlinkGitHub(ctx, ada.User.ID); err != nil {
		t.Fatalf("unlink GitHub beside a password: %v", err)
	}
	if _, err := store.LinkGitHub(ctx, ada.User.ID, GitHubProfile{ID: "303", Login: "ada-codes"}); err != nil {
		t.Fatal(err)
	}
	if err := store.RemovePassword(ctx, ada.User.ID); err != nil {
		t.Fatalf("remove the password beside GitHub: %v", err)
	}
	if err := store.UnlinkGitHub(ctx, ada.User.ID); !errors.Is(err, ErrLastSignIn) {
		t.Fatalf("unlinked the last way to sign in: %v", err)
	}
	if err := store.RemovePassword(ctx, ada.User.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed a password twice: %v", err)
	}
}

func TestAResetLinkWorksOnceAndSignsTheMemberOutEverywhere(t *testing.T) {
	store, now := openAuthTestStore(t)
	ctx := t.Context()
	invite, _, _ := store.CreateInvite(ctx, UserRoleMember, "", "ada@contoso.com", "cli")
	ada, err := store.AcceptInviteWithPassword(ctx, invite.ID, "Ada", "old")
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := store.CreateUserSession(ctx, ada.User.ID, "ua", "ip")
	if err != nil {
		t.Fatal(err)
	}
	first, _, err := store.CreatePasswordReset(ctx, ada.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, expires, err := store.CreatePasswordReset(ctx, ada.User.ID)
	if err != nil || !expires.Equal(now.Add(PasswordResetTTL)) {
		t.Fatalf("second link = %v, %v", expires, err)
	}
	if _, err := store.ResetPassword(ctx, first, "new"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a replaced link still worked: %v", err)
	}
	if _, password, err := store.PasswordResetFor(ctx, second); err != nil || password.Email != "ada@contoso.com" {
		t.Fatalf("check = %+v, %v", password, err)
	}
	user, err := store.ResetPassword(ctx, second, "new")
	if err != nil || user.ID != ada.User.ID {
		t.Fatalf("reset = %+v, %v", user, err)
	}
	if password, err := store.PasswordOf(ctx, ada.User.ID); err != nil || password.Hash != "new" {
		t.Fatalf("password = %+v, %v", password, err)
	}
	if _, err := store.AuthenticateSession(ctx, session); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a session outlived the reset: %v", err)
	}
	if _, err := store.ResetPassword(ctx, second, "again"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a link worked twice: %v", err)
	}

	late, _, _ := store.CreatePasswordReset(ctx, ada.User.ID)
	*now = now.Add(PasswordResetTTL + time.Second)
	if _, err := store.ResetPassword(ctx, late, "late"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an expired link worked: %v", err)
	}
	if err := store.PruneExpiredAuth(ctx); err != nil {
		t.Fatal(err)
	}

	// Someone with no password gets no link.
	other, _, _ := store.CreateInvite(ctx, UserRoleMember, "grace", "", "cli")
	grace, _ := store.ResolveGitHubLogin(ctx, GitHubProfile{ID: "9", Login: "grace"}, "", other.ID)
	if _, _, err := store.CreatePasswordReset(ctx, grace.User.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a link for a member with no password: %v", err)
	}
}

func TestAGitHubTokenLinksItsAccountToAMemberWithNone(t *testing.T) {
	store, _ := openAuthTestStore(t)
	ctx := t.Context()
	invite, _, _ := store.CreateInvite(ctx, UserRoleMember, "", "ada@contoso.com", "cli")
	ada, err := store.AcceptInviteWithPassword(ctx, invite.ID, "Ada", "hash")
	if err != nil {
		t.Fatal(err)
	}
	user, err := store.LinkGitHubToken(ctx, ada.User.ID, GitHubProfile{ID: "303", Login: "ada-codes", PrimaryEmail: "Ada@Home.example"}, "sealed-1")
	if err != nil || user.GitHubID != "303" || user.GitHubLogin != "ada-codes" {
		t.Fatalf("link = %+v, %v", user, err)
	}
	token, err := store.LinkedAccountOf(ctx, ada.User.ID, ProviderGitHub)
	if err != nil || token.Secret != "sealed-1" || token.Name != "ada-codes" || token.Email != "ada@home.example" || token.Subject != "303" {
		t.Fatalf("token = %+v, %v", token, err)
	}
	// A new token for the same account replaces the old.
	if _, err := store.LinkGitHubToken(ctx, ada.User.ID, GitHubProfile{ID: "303", Login: "ada-codes"}, "sealed-2"); err != nil {
		t.Fatal(err)
	}
	if token, _ := store.LinkedAccountOf(ctx, ada.User.ID, ProviderGitHub); token.Secret != "sealed-2" {
		t.Fatalf("token after replacing = %+v", token)
	}
	if _, err := store.LinkGitHubToken(ctx, ada.User.ID, GitHubProfile{ID: "404", Login: "someone"}, "sealed-3"); !errors.Is(err, ErrOtherGitHubAccount) {
		t.Fatalf("a token for another account: %v", err)
	}
	other, _, _ := store.CreateInvite(ctx, UserRoleMember, "grace", "", "cli")
	grace, _ := store.ResolveGitHubLogin(ctx, GitHubProfile{ID: "9", Login: "grace"}, "", other.ID)
	if _, err := store.LinkGitHubToken(ctx, grace.User.ID, GitHubProfile{ID: "303", Login: "ada-codes"}, "sealed-4"); !errors.Is(err, ErrAccountTaken) {
		t.Fatalf("a token for another member's account: %v", err)
	}
	// Unlinking GitHub takes its token too.
	if err := store.UnlinkGitHub(ctx, ada.User.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LinkedAccountOf(ctx, ada.User.ID, ProviderGitHub); !errors.Is(err, ErrNotFound) {
		t.Fatalf("token outlived its account: %v", err)
	}
}

func TestAnOlderSQLiteDatabaseKeepsItsLinkedAccountsAndTakesGitHubTokens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tickets.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	invite, _, _ := store.CreateInvite(ctx, UserRoleMember, "", "ada@contoso.com", "cli")
	ada, err := store.ResolveMicrosoftLogin(ctx, MicrosoftProfile{TenantID: "t", ObjectID: "ada", Email: "ada@contoso.com"}, invite.ID)
	if err != nil {
		t.Fatal(err)
	}
	store.Close()

	// Put back the table as a Machinist from before made it.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`ALTER TABLE linked_accounts RENAME TO old_accounts`,
		`DROP INDEX IF EXISTS idx_linked_accounts_email`,
		`CREATE TABLE linked_accounts (
  user_id TEXT NOT NULL REFERENCES users(id),
  provider TEXT NOT NULL CHECK (provider IN ('microsoft', 'azure_devops')),
  subject TEXT NOT NULL CHECK (subject != ''),
  name TEXT NOT NULL DEFAULT '',
  email TEXT NOT NULL DEFAULT '',
  secret TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (user_id, provider),
  UNIQUE (provider, subject))`,
		`CREATE INDEX idx_linked_accounts_email ON linked_accounts(provider, email)`,
		`INSERT INTO linked_accounts SELECT user_id, provider, subject, name, email, secret, created_at, updated_at FROM old_accounts`,
		`DROP TABLE old_accounts`,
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
	if account, err := store.LinkedAccountOf(ctx, ada.User.ID, ProviderMicrosoft); err != nil || account.Email != "ada@contoso.com" {
		t.Fatalf("Microsoft account after the upgrade = %+v, %v", account, err)
	}
	if _, err := store.LinkGitHubToken(ctx, ada.User.ID, GitHubProfile{ID: "303", Login: "ada-codes"}, "sealed"); err != nil {
		t.Fatalf("link a GitHub token after the upgrade: %v", err)
	}
	if id, err := store.UserByLinkedEmail(ctx, "ada@contoso.com", ProviderMicrosoft); err != nil || id != ada.User.ID {
		t.Fatalf("email index after the upgrade = %q, %v", id, err)
	}
}
