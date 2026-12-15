package controlplane

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/secretbox"
	"github.com/owainlewis/machinist/internal/tickets"
)

// githubTestToken is the one token the fake GitHub takes.
const githubTestToken = "gho_super_secret_ephemeral_token"

// newPasswordFixture is a Machinist where people may also sign in with a
// password and that sends mail, with the owainlewis admin signed in with
// GitHub.
func newPasswordFixture(t *testing.T) (*oauthFixture, *fakeMailer, *http.Cookie) {
	t.Helper()
	of, _, admin := newLinkingFixture(t)
	cfg := of.server.state().config
	cfg.Auth.Password.Enabled = true
	of.server.mu.Lock()
	of.server.config = cfg
	of.server.mu.Unlock()
	mail := &fakeMailer{}
	of.server.mailer = mail
	return of, mail, admin
}

// post sends a JSON body with cookies, and returns the answer.
func (of *oauthFixture) post(t *testing.T, path string, body any, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Host = "machinist.example.com"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://machinist.example.com")
	for _, cookie := range cookies {
		if cookie != nil {
			req.AddCookie(cookie)
		}
	}
	rec := httptest.NewRecorder()
	of.h.ServeHTTP(rec, req)
	return rec
}

func handshakeCookie(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == secureOAuthCookie {
			return cookie
		}
	}
	return nil
}

// acceptWithPassword makes a member through an email invite, who signs in
// with a password, and returns their session.
func (of *oauthFixture) acceptWithPassword(t *testing.T, email, password string) *http.Cookie {
	t.Helper()
	_, secret, err := of.store.CreateInvite(t.Context(), tickets.UserRoleMember, "", email, "cli")
	if err != nil {
		t.Fatal(err)
	}
	prepared := of.post(t, "/api/v1/invites/prepare", map[string]string{"token": secret})
	handshake := handshakeCookie(prepared)
	if prepared.Code != http.StatusOK || handshake == nil {
		t.Fatalf("prepare = %d %s", prepared.Code, prepared.Body)
	}
	rec := of.post(t, "/api/v1/invites/accept-password", map[string]string{"name": "Ada Lovelace", "password": password}, handshake)
	session := findCookie(rec.Result())
	if rec.Code != http.StatusOK || session == nil {
		t.Fatalf("accept = %d %s", rec.Code, rec.Body)
	}
	return session
}

func TestAnEmailInviteeChoosesAPasswordAndSignsInWithIt(t *testing.T) {
	of, _, _ := newPasswordFixture(t)
	_, secret, err := of.store.CreateInvite(t.Context(), tickets.UserRoleMember, "", "ada@contoso.com", "cli")
	if err != nil {
		t.Fatal(err)
	}
	prepared := of.post(t, "/api/v1/invites/prepare", map[string]string{"token": secret})
	var invite map[string]any
	_ = json.Unmarshal(prepared.Body.Bytes(), &invite)
	if prepared.Code != http.StatusOK || invite["password"] != true || invite["email"] != "ada@contoso.com" {
		t.Fatalf("prepare = %d %v", prepared.Code, invite)
	}
	handshake := handshakeCookie(prepared)

	// A weak password is refused without using up the invite.
	if rec := of.post(t, "/api/v1/invites/accept-password", map[string]string{"password": "short"}, handshake); rec.Code != http.StatusBadRequest {
		t.Fatalf("weak password = %d %s", rec.Code, rec.Body)
	}
	if rec := of.post(t, "/api/v1/invites/accept-password", map[string]string{"password": "a long enough password"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("no invite = %d %s", rec.Code, rec.Body)
	}
	rec := of.post(t, "/api/v1/invites/accept-password", map[string]string{"name": "Ada Lovelace", "password": "a long enough password"}, handshake)
	session := findCookie(rec.Result())
	if rec.Code != http.StatusOK || session == nil {
		t.Fatalf("accept = %d %s", rec.Code, rec.Body)
	}
	status, me := of.call(t, http.MethodGet, "/api/v1/me", nil, session)
	if user, _ := me["user"].(map[string]any); status != http.StatusOK || user["email"] != "ada@contoso.com" || user["name"] != "Ada Lovelace" || me["role"] != "member" {
		t.Fatalf("me = %d %v", status, me)
	}

	// She signs in again with her address, written any way.
	signIn := of.post(t, "/api/v1/auth/password", map[string]string{"email": " ADA@contoso.com", "password": "a long enough password"})
	if signIn.Code != http.StatusOK || findCookie(signIn.Result()) == nil {
		t.Fatalf("sign in = %d %s", signIn.Code, signIn.Body)
	}
	wrong := of.post(t, "/api/v1/auth/password", map[string]string{"email": "ada@contoso.com", "password": "not the password"})
	nobody := of.post(t, "/api/v1/auth/password", map[string]string{"email": "nobody@contoso.com", "password": "not the password"})
	if wrong.Code != http.StatusUnauthorized || nobody.Code != http.StatusUnauthorized || wrong.Body.String() != nobody.Body.String() {
		t.Fatalf("wrong password = %d %s; no account = %d %s", wrong.Code, wrong.Body, nobody.Code, nobody.Body)
	}

	status, linked := of.call(t, http.MethodGet, "/api/v1/me/linked-accounts", nil, session)
	if view, _ := linked["password"].(map[string]any); status != http.StatusOK || view["linked"] != true || view["email"] != "ada@contoso.com" || view["sign_in"] != true {
		t.Fatalf("linked accounts = %d %v", status, linked)
	}
	if status, reply := of.call(t, http.MethodDelete, "/api/v1/me/linked-accounts/password", nil, session); status != http.StatusConflict {
		t.Fatalf("remove the only way to sign in = %d %v", status, reply)
	}
}

func TestPasswordSignInStopsGuessesAtOneAccount(t *testing.T) {
	of, _, _ := newPasswordFixture(t)
	of.acceptWithPassword(t, "ada@contoso.com", "a long enough password")
	for range int(passwordAttemptBurst) {
		if rec := of.post(t, "/api/v1/auth/password", map[string]string{"email": "ada@contoso.com", "password": "a guess at it"}); rec.Code != http.StatusUnauthorized {
			t.Fatalf("guess = %d", rec.Code)
		}
	}
	if rec := of.post(t, "/api/v1/auth/password", map[string]string{"email": "ada@contoso.com", "password": "a long enough password"}); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after %d guesses, sign in = %d", int(passwordAttemptBurst), rec.Code)
	}
}

func TestPasswordSignInIsOffUnlessTurnedOn(t *testing.T) {
	of, _, _ := newLinkingFixture(t)
	if rec := of.post(t, "/api/v1/auth/password", map[string]string{"email": "ada@contoso.com", "password": "a long enough password"}); rec.Code != http.StatusNotFound {
		t.Fatalf("sign in = %d", rec.Code)
	}
	status, auth := of.call(t, http.MethodGet, "/api/v1/auth/status", nil, nil)
	if methods, _ := auth["methods"].([]any); status != http.StatusOK || len(methods) != 2 {
		t.Fatalf("status = %d %v", status, auth)
	}
}

var resetLink = regexp.MustCompile(`https://machinist\.example\.com/#/reset-password#(mpwr_[0-9a-f]+)`)

func TestAForgottenPasswordIsResetByEmail(t *testing.T) {
	of, mail, _ := newPasswordFixture(t)
	old := of.acceptWithPassword(t, "ada@contoso.com", "a long enough password")
	status, auth := of.call(t, http.MethodGet, "/api/v1/auth/status", nil, nil)
	if status != http.StatusOK || auth["password_reset_email"] != true {
		t.Fatalf("status = %d %v", status, auth)
	}

	// The answer is the same for an address no one signs in with, and no
	// mail goes out for it.
	for _, email := range []string{"nobody@contoso.com", "Ada@Contoso.com"} {
		if rec := of.post(t, "/api/v1/auth/password/forgot", map[string]string{"email": email}); rec.Code != http.StatusAccepted || rec.Body.String() != "{\"accepted\":true}\n" {
			t.Fatalf("forgot %s = %d %s", email, rec.Code, rec.Body)
		}
	}
	var sent []string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		mail.mu.Lock()
		sent = append([]string(nil), mail.sent...)
		mail.mu.Unlock()
		if len(sent) > 0 {
			break
		}
	}
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "ada@contoso.com\nReset your Machinist password") {
		t.Fatalf("sent = %q", sent)
	}
	match := resetLink.FindStringSubmatch(sent[0])
	if match == nil {
		t.Fatalf("no reset link in %q", sent[0])
	}
	secret := match[1]

	check := of.post(t, "/api/v1/auth/password/reset/check", map[string]string{"token": secret})
	if check.Code != http.StatusOK || !strings.Contains(check.Body.String(), `"email":"ada@contoso.com"`) {
		t.Fatalf("check = %d %s", check.Code, check.Body)
	}
	if rec := of.post(t, "/api/v1/auth/password/reset", map[string]string{"token": secret, "password": "short"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("weak password = %d", rec.Code)
	}
	reset := of.post(t, "/api/v1/auth/password/reset", map[string]string{"token": secret, "password": "a brand new password"})
	if reset.Code != http.StatusOK || findCookie(reset.Result()) == nil {
		t.Fatalf("reset = %d %s", reset.Code, reset.Body)
	}
	if status, _ := of.call(t, http.MethodGet, "/api/v1/me", nil, old); status != http.StatusUnauthorized {
		t.Fatalf("old session after the reset = %d", status)
	}
	if rec := of.post(t, "/api/v1/auth/password/reset", map[string]string{"token": secret, "password": "yet another password"}); rec.Code != http.StatusNotFound {
		t.Fatalf("link used twice = %d", rec.Code)
	}
	if rec := of.post(t, "/api/v1/auth/password", map[string]string{"email": "ada@contoso.com", "password": "a brand new password"}); rec.Code != http.StatusOK {
		t.Fatalf("sign in with the new password = %d %s", rec.Code, rec.Body)
	}
}

func TestAMemberSetsAndChangesTheirPassword(t *testing.T) {
	of, _, admin := newPasswordFixture(t)
	other := of.post(t, "/api/v1/auth/password", map[string]string{"email": "owain@example.com", "password": "owain's new password"})
	if other.Code != http.StatusUnauthorized {
		t.Fatalf("sign in before setting one = %d", other.Code)
	}
	status, reply := of.call(t, http.MethodPut, "/api/v1/me/password", map[string]string{"email": "Owain@Example.com", "password": "owain's new password"}, admin)
	if status != http.StatusOK || reply["email"] != "owain@example.com" || reply["linked"] != true {
		t.Fatalf("set = %d %v", status, reply)
	}
	second := findCookie(of.post(t, "/api/v1/auth/password", map[string]string{"email": "owain@example.com", "password": "owain's new password"}).Result())
	if second == nil {
		t.Fatal("no session from the new password")
	}

	// Changing it needs the current one, and signs out other browsers.
	if status, _ := of.call(t, http.MethodPut, "/api/v1/me/password", map[string]string{"password": "a different password"}, admin); status != http.StatusBadRequest {
		t.Fatalf("change without the current password = %d", status)
	}
	status, reply = of.call(t, http.MethodPut, "/api/v1/me/password", map[string]string{"current_password": "owain's new password", "password": "a different password"}, admin)
	if status != http.StatusOK || reply["email"] != "owain@example.com" {
		t.Fatalf("change = %d %v", status, reply)
	}
	if status, _ := of.call(t, http.MethodGet, "/api/v1/me", nil, second); status != http.StatusUnauthorized {
		t.Fatalf("other browser after the change = %d", status)
	}
	if status, _ := of.call(t, http.MethodGet, "/api/v1/me", nil, admin); status != http.StatusOK {
		t.Fatalf("this browser after the change = %d", status)
	}

	// Nobody else may sign in with the same address.
	ada := of.acceptWithPassword(t, "ada@contoso.com", "a long enough password")
	if status, _ := of.call(t, http.MethodPut, "/api/v1/me/password", map[string]string{"email": "owain@example.com", "current_password": "a long enough password", "password": "a long enough password"}, ada); status != http.StatusConflict {
		t.Fatalf("take another member's address = %d", status)
	}
	// GitHub stays, so the admin may drop the password.
	if status, _ := of.call(t, http.MethodDelete, "/api/v1/me/linked-accounts/password", nil, admin); status != http.StatusNoContent {
		t.Fatalf("remove = %d", status)
	}
}

func TestAMemberLinksAGitHubTokenThatTheirJobsUse(t *testing.T) {
	of, _, _ := newPasswordFixture(t)
	ada := of.acceptWithPassword(t, "ada@contoso.com", "a long enough password")
	of.gh.setIdentity(303, "ada-codes", "Ada", "https://avatars.githubusercontent.com/u/303", []map[string]any{{"email": "ada@home.example", "primary": true, "verified": true}})

	// Without MACHINIST_SECRET_KEY, Machinist keeps no one's token.
	if status, _ := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/github", map[string]string{"token": githubTestToken}, ada); status != http.StatusConflict {
		t.Fatalf("link without a key = %d", status)
	}
	box, err := secretbox.New(testSecretKey)
	if err != nil {
		t.Fatal(err)
	}
	of.server.secrets = box

	if status, reply := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/github", map[string]string{"token": "ghp_wrong"}, ada); status != http.StatusBadRequest || !strings.Contains(reply["error"].(string), "did not accept that token") {
		t.Fatalf("refused token = %d %v", status, reply)
	}
	// An email the account does not have means the wrong token was pasted.
	if status, reply := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/github", map[string]string{"token": githubTestToken, "email": "ada@contoso.com"}, ada); status != http.StatusBadRequest || !strings.Contains(reply["error"].(string), "@ada-codes") {
		t.Fatalf("other email = %d %v", status, reply)
	}
	status, reply := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/github", map[string]string{"token": githubTestToken, "email": "Ada@Home.example"}, ada)
	if status != http.StatusOK || reply["login"] != "ada-codes" || reply["token"] != true || reply["token_email"] != "ada@home.example" {
		t.Fatalf("link = %d %v", status, reply)
	}
	status, linked := of.call(t, http.MethodGet, "/api/v1/me/linked-accounts", nil, ada)
	if github, _ := linked["github"].(map[string]any); status != http.StatusOK || github["linked"] != true || github["login"] != "ada-codes" || github["token"] != true {
		t.Fatalf("linked accounts = %d %v", status, linked)
	}

	// Her jobs act on GitHub with her token, and commit as her.
	user, err := of.store.FindUserByIDOrLogin(t.Context(), "ada-codes")
	if err != nil {
		t.Fatal(err)
	}
	apps := newGitHubApps(nil, nil, of.store, of.server.githubTokens())
	if token, err := apps.token(t.Context(), user.ID, "org/repo"); err != nil || token != githubTestToken {
		t.Fatalf("job token = %q, %v", token, err)
	}
	if name, email, err := apps.identity(t.Context(), user.ID, "org/repo"); err != nil || name != "ada-codes" || email != "303+ada-codes@users.noreply.github.com" {
		t.Fatalf("job identity = %q %q, %v", name, email, err)
	}
	if token, err := apps.token(t.Context(), "usr_someone_else", "org/repo"); token != "" || err == nil {
		t.Fatalf("someone else's job token = %q, %v", token, err)
	}
	stored, err := of.store.LinkedAccountOf(t.Context(), user.ID, tickets.ProviderGitHub)
	if err != nil || strings.Contains(stored.Secret, githubTestToken) {
		t.Fatalf("stored = %+v, %v", stored, err)
	}

	// A token that may not read emails links when no email is named.
	of.gh.setIdentity(303, "ada-codes", "Ada", "", nil)
	if status, reply := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/github", map[string]string{"token": githubTestToken, "email": "ada@home.example"}, ada); status != http.StatusBadRequest || !strings.Contains(reply["error"].(string), "Email addresses (read)") {
		t.Fatalf("unreadable emails = %d %v", status, reply)
	}
	if status, _ := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/github", map[string]string{"token": githubTestToken}, ada); status != http.StatusOK {
		t.Fatalf("link without an email = %d", status)
	}
	// The admin's GitHub account is not hers to link.
	of.gh.setIdentity(101, "owainlewis", "Owain Lewis", "", nil)
	if status, _ := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/github", map[string]string{"token": githubTestToken}, ada); status != http.StatusConflict {
		t.Fatalf("someone else's account = %d", status)
	}

	// Removing the token keeps the account linked.
	if status, _ := of.call(t, http.MethodDelete, "/api/v1/me/linked-accounts/github-token", nil, ada); status != http.StatusNoContent {
		t.Fatalf("remove token = %d", status)
	}
	if token, err := apps.token(t.Context(), user.ID, "org/repo"); token != "" || err == nil {
		t.Fatalf("job token after removing = %q, %v", token, err)
	}
	status, linked = of.call(t, http.MethodGet, "/api/v1/me/linked-accounts", nil, ada)
	if github, _ := linked["github"].(map[string]any); status != http.StatusOK || github["linked"] != true || github["token"] == true {
		t.Fatalf("after removing the token = %d %v", status, linked)
	}
}

func TestAnAzureDevOpsTokenMustBeForTheEmailNamed(t *testing.T) {
	of, _, admin := newLinkingFixture(t)
	fake := fakeAzureDevOps(t, map[string]string{"owain-pat": "Owain Lewis"})
	azure := newAzureDevOps(config.AzureDevOps{Organization: "contoso", PAT: "owain-pat", PATEnv: "AZURE_DEVOPS_PAT"}, of.store.UserLogin)
	azure.forge.Client.BaseURL = fake.URL
	of.server.azure = azure
	box, err := secretbox.New(testSecretKey)
	if err != nil {
		t.Fatal(err)
	}
	of.server.secrets = box
	if status, reply := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/azure-devops", map[string]string{"token": "owain-pat", "email": "owain@personal.example"}, admin); status != http.StatusBadRequest || !strings.Contains(reply["error"].(string), "owain.lewis@contoso.com") {
		t.Fatalf("other email = %d %v", status, reply)
	}
	if status, reply := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/azure-devops", map[string]string{"token": "owain-pat", "email": "Owain.Lewis@contoso.com"}, admin); status != http.StatusOK {
		t.Fatalf("its own email = %d %v", status, reply)
	}
}
