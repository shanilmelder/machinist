package tickets

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestMicrosoftSignInTakesAnEmailInviteThroughItsLinkOnly(t *testing.T) {
	store, _ := openAuthTestStore(t)
	ctx := t.Context()
	profile := MicrosoftProfile{TenantID: "TID", ObjectID: "OID", Name: "Ada", Email: "Ada@Contoso.com"}

	if _, err := store.ResolveMicrosoftLogin(ctx, profile, ""); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("no invite: %v", err)
	}
	// An invite for a GitHub login takes only that login.
	byLogin, _, err := store.CreateInvite(ctx, UserRoleMember, "ada", "", "cli")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResolveMicrosoftLogin(ctx, profile, byLogin.ID); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("GitHub login invite: %v", err)
	}
	// The link of an email invite takes the account, though its email differs.
	byEmail, _, err := store.CreateInvite(ctx, UserRoleViewer, "", "ada.personal@example.com", "cli")
	if err != nil {
		t.Fatal(err)
	}
	result, err := store.ResolveMicrosoftLogin(ctx, profile, byEmail.ID)
	if err != nil || result.Outcome != "invited" || result.User.Role != UserRoleViewer || result.User.GitHubLogin != "" || result.User.Email != "ada@contoso.com" {
		t.Fatalf("invited = %+v, %v", result, err)
	}
	again, err := store.ResolveMicrosoftLogin(ctx, MicrosoftProfile{TenantID: "tid", ObjectID: "oid", Name: "Ada L", Email: "ada@contoso.com"}, "")
	if err != nil || again.Outcome != "existing" || again.User.ID != result.User.ID || again.User.Name != "Ada L" {
		t.Fatalf("returning = %+v, %v", again, err)
	}
	if _, err := store.ResolveMicrosoftLogin(ctx, MicrosoftProfile{TenantID: "tid", ObjectID: "other"}, byEmail.ID); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("an accepted invite let a second account in: %v", err)
	}

	disabled := true
	if _, err := store.UpdateUser(ctx, result.User.ID, nil, &disabled); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResolveMicrosoftLogin(ctx, profile, ""); !errors.Is(err, ErrUserDisabled) {
		t.Fatalf("disabled member signed in: %v", err)
	}
}

func TestGitHubInviteLinkTakesAnyAccountForAnEmailInvite(t *testing.T) {
	store, _ := openAuthTestStore(t)
	ctx := t.Context()
	invite, _, err := store.CreateInvite(ctx, UserRoleMember, "", "ada@contoso.com", "cli")
	if err != nil {
		t.Fatal(err)
	}
	profile := GitHubProfile{ID: "7", Login: "ada-codes", VerifiedEmails: []string{"ada@home.example"}}
	if _, err := store.ResolveGitHubLogin(ctx, profile, "", ""); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("without the link, a different email matched: %v", err)
	}
	result, err := store.ResolveGitHubLogin(ctx, profile, "", invite.ID)
	if err != nil || result.Outcome != "invited" {
		t.Fatalf("with the link = %+v, %v", result, err)
	}
}

func TestLinkingAccountsKeepsOneWayToSignIn(t *testing.T) {
	store, _ := openAuthTestStore(t)
	ctx := t.Context()
	invite, _, _ := store.CreateInvite(ctx, UserRoleMember, "", "ada@contoso.com", "cli")
	ada, err := store.ResolveMicrosoftLogin(ctx, MicrosoftProfile{TenantID: "t", ObjectID: "ada", Email: "ada@contoso.com"}, invite.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, _, _ := store.CreateInvite(ctx, UserRoleMember, "grace", "", "cli")
	grace, err := store.ResolveGitHubLogin(ctx, GitHubProfile{ID: "9", Login: "grace"}, "", other.ID)
	if err != nil {
		t.Fatal(err)
	}

	if err := store.UnlinkAccount(ctx, ada.User.ID, ProviderMicrosoft); !errors.Is(err, ErrLastSignIn) {
		t.Fatalf("unlinked the only sign-in: %v", err)
	}
	if _, err := store.LinkGitHub(ctx, ada.User.ID, GitHubProfile{ID: "9", Login: "grace"}); !errors.Is(err, ErrAccountTaken) {
		t.Fatalf("linked grace's GitHub to ada: %v", err)
	}
	linked, err := store.LinkGitHub(ctx, ada.User.ID, GitHubProfile{ID: "8", Login: "ada-codes", AvatarURL: "https://avatars.githubusercontent.com/u/8"})
	if err != nil || linked.GitHubLogin != "ada-codes" {
		t.Fatalf("LinkGitHub = %+v, %v", linked, err)
	}
	if _, err := store.LinkGitHub(ctx, ada.User.ID, GitHubProfile{ID: "10", Login: "ada-two"}); !errors.Is(err, ErrAlreadyLinked) {
		t.Fatalf("replaced a linked GitHub account: %v", err)
	}
	// Signing in with the linked GitHub account reaches the same member.
	if result, err := store.ResolveGitHubLogin(ctx, GitHubProfile{ID: "8", Login: "ada-codes"}, "", ""); err != nil || result.User.ID != ada.User.ID {
		t.Fatalf("GitHub sign-in = %+v, %v", result, err)
	}
	if err := store.UnlinkAccount(ctx, ada.User.ID, ProviderMicrosoft); err != nil {
		t.Fatalf("unlink Microsoft with GitHub left: %v", err)
	}
	if err := store.UnlinkGitHub(ctx, ada.User.ID); !errors.Is(err, ErrLastSignIn) {
		t.Fatalf("unlinked the last sign-in: %v", err)
	}

	// An Azure DevOps identity belongs to one member, and is found by email.
	azure := LinkedAccount{UserID: ada.User.ID, Provider: ProviderAzureDevOps, Organization: "contoso", Subject: "vsid-1", Name: "Ada", Email: "Ada@Contoso.com", Secret: "v1:sealed"}
	if err := store.LinkAccount(ctx, azure); err != nil {
		t.Fatal(err)
	}
	azure.UserID = grace.User.ID
	if err := store.LinkAccount(ctx, azure); !errors.Is(err, ErrAccountTaken) {
		t.Fatalf("linked ada's Azure DevOps identity to grace: %v", err)
	}
	if id, err := store.UserByLinkedEmail(ctx, "ADA@contoso.com", ProviderAzureDevOps, ProviderMicrosoft); err != nil || id != ada.User.ID {
		t.Fatalf("UserByLinkedEmail = %q, %v", id, err)
	}
	stored, err := store.LinkedAccountOf(ctx, ada.User.ID, ProviderAzureDevOps)
	if err != nil || stored.Secret != "v1:sealed" || stored.Email != "ada@contoso.com" {
		t.Fatalf("LinkedAccountOf = %+v, %v", stored, err)
	}
	disabled := true
	if _, err := store.UpdateUser(ctx, ada.User.ID, nil, &disabled); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UserByLinkedEmail(ctx, "ada@contoso.com", ProviderAzureDevOps); !errors.Is(err, ErrNotFound) {
		t.Fatalf("found a disabled member: %v", err)
	}
	if err := store.UnlinkAccount(ctx, ada.User.ID, ProviderAzureDevOps); err != nil {
		t.Fatal(err)
	}
	if err := store.UnlinkAccount(ctx, ada.User.ID, ProviderAzureDevOps); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unlinked twice: %v", err)
	}
}

func TestAnOlderSQLiteDatabaseTakesMicrosoftHandshakes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tickets.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE oauth_transactions (
  id_hash TEXT PRIMARY KEY,
  provider TEXT NOT NULL CHECK (provider IN ('github')),
  state TEXT NOT NULL,
  pkce_verifier TEXT NOT NULL,
  return_to TEXT NOT NULL DEFAULT '/',
  invite_id TEXT,
  expires_at TEXT NOT NULL,
  created_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	secret, err := store.BeginOAuth(t.Context(), OAuthTransaction{Provider: "microsoft", State: "s", PKCEVerifier: "v", LinkUserID: "usr_1", Nonce: "n"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.ConsumeOAuthTransaction(t.Context(), secret)
	if err != nil || got.Provider != "microsoft" || got.LinkUserID != "usr_1" || got.Nonce != "n" {
		t.Fatalf("handshake = %+v, %v", got, err)
	}
}

func TestAMemberLinksAnAzureDevOpsAccountForEachOrganization(t *testing.T) {
	store, _ := openAuthTestStore(t)
	ctx := t.Context()
	invite, _, _ := store.CreateInvite(ctx, UserRoleMember, "", "ada@contoso.com", "cli")
	ada, err := store.ResolveMicrosoftLogin(ctx, MicrosoftProfile{TenantID: "t", ObjectID: "ada", Email: "ada@contoso.com"}, invite.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.LinkAccount(ctx, LinkedAccount{UserID: ada.User.ID, Provider: ProviderAzureDevOps, Subject: "vsid-1"}); err == nil {
		t.Fatal("linked an Azure DevOps account for no organization")
	}
	contoso := LinkedAccount{UserID: ada.User.ID, Provider: ProviderAzureDevOps, Organization: "contoso", Subject: "vsid-1", Email: "ada@contoso.com", Secret: "contoso-token"}
	fabrikam := LinkedAccount{UserID: ada.User.ID, Provider: ProviderAzureDevOps, Organization: "Fabrikam", Subject: "vsid-1", Email: "ada@fabrikam.com", Secret: "fabrikam-token"}
	for _, account := range []LinkedAccount{contoso, fabrikam} {
		if err := store.LinkAccount(ctx, account); err != nil {
			t.Fatalf("link for %s: %v", account.Organization, err)
		}
	}
	// A new token for an organization, spelled another way, replaces its own.
	fabrikam.Organization, fabrikam.Secret = "fabrikam", "new-fabrikam-token"
	if err := store.LinkAccount(ctx, fabrikam); err != nil {
		t.Fatal(err)
	}
	accounts, err := store.LinkedAccounts(ctx, ada.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	var secrets []string
	for _, account := range accounts {
		if account.Provider == ProviderAzureDevOps {
			secrets = append(secrets, account.Organization+"="+account.Secret)
		}
	}
	if got := strings.Join(secrets, " "); got != "contoso=contoso-token fabrikam=new-fabrikam-token" {
		t.Fatalf("linked Azure DevOps accounts = %s", got)
	}
	if found, err := store.LinkedAzureDevOps(ctx, ada.User.ID, "CONTOSO"); err != nil || found.Secret != "contoso-token" {
		t.Fatalf("LinkedAzureDevOps(CONTOSO) = %+v, %v", found, err)
	}
	if err := store.UnlinkAzureDevOps(ctx, ada.User.ID, "Fabrikam"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LinkedAzureDevOps(ctx, ada.User.ID, "fabrikam"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("fabrikam's token outlived unlinking: %v", err)
	}
	if _, err := store.LinkedAzureDevOps(ctx, ada.User.ID, "contoso"); err != nil {
		t.Fatalf("unlinking fabrikam took contoso's token: %v", err)
	}
}

func TestAnOlderSQLiteDatabaseFilesItsAzureDevOpsTokenUnderAnOrganization(t *testing.T) {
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

	// The table as a Machinist from before organizations made it, holding a
	// token linked then.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`ALTER TABLE linked_accounts RENAME TO old_accounts`,
		`DROP INDEX IF EXISTS idx_linked_accounts_email`,
		`CREATE TABLE linked_accounts (
  user_id TEXT NOT NULL REFERENCES users(id),
  provider TEXT NOT NULL CHECK (provider IN ('github', 'microsoft', 'azure_devops')),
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
		`INSERT INTO linked_accounts VALUES('` + ada.User.ID + `', 'azure_devops', 'vsid-1', 'Ada', 'ada@contoso.com', 'old-token', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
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
	if err := store.AdoptAzureDevOpsOrganization(ctx, "contoso"); err != nil {
		t.Fatal(err)
	}
	if found, err := store.LinkedAzureDevOps(ctx, ada.User.ID, "contoso"); err != nil || found.Secret != "old-token" {
		t.Fatalf("the token linked before = %+v, %v", found, err)
	}
	if found, err := store.LinkedAccountOf(ctx, ada.User.ID, ProviderMicrosoft); err != nil || found.Email != "ada@contoso.com" {
		t.Fatalf("Microsoft account after the upgrade = %+v, %v", found, err)
	}
	if err := store.LinkAccount(ctx, LinkedAccount{UserID: ada.User.ID, Provider: ProviderAzureDevOps, Organization: "fabrikam", Subject: "vsid-1", Secret: "fabrikam-token"}); err != nil {
		t.Fatalf("link a second organization after the upgrade: %v", err)
	}
	// Adopting again leaves filed tokens where they are.
	if err := store.AdoptAzureDevOpsOrganization(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LinkedAzureDevOps(ctx, ada.User.ID, "other"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("adopted a filed token again: %v", err)
	}
}
