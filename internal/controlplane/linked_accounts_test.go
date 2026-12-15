package controlplane

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/azdo"
	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/forge"
	"github.com/owainlewis/machinist/internal/secretbox"
	"github.com/owainlewis/machinist/internal/tickets"
)

const (
	contosoTenant = "11111111-2222-3333-4444-555555555555"
	testSecretKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
)

// fakeMicrosoft is Microsoft's token endpoint, answering with an ID token for
// whoever the test says signs in.
type fakeMicrosoft struct {
	server *httptest.Server
	mu     sync.Mutex
	claims map[string]any
	// nonce, when set, replaces the nonce the sign-in asked for.
	nonce string
	// asked is the nonce of the last authorize request.
	asked string
}

func newFakeMicrosoft(t *testing.T) *fakeMicrosoft {
	t.Helper()
	fm := &fakeMicrosoft{}
	fm.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/oauth2/v2.0/token") || r.FormValue("client_secret") != "ms-secret" || r.FormValue("code_verifier") == "" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		fm.mu.Lock()
		claims := map[string]any{"aud": "ms-client", "exp": time.Now().Add(time.Hour).Unix(), "nonce": fm.asked}
		for name, value := range fm.claims {
			claims[name] = value
		}
		if fm.nonce != "" {
			claims["nonce"] = fm.nonce
		}
		fm.mu.Unlock()
		payload, _ := json.Marshal(claims)
		token := "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(payload) + ".c2lnbmF0dXJl"
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": token, "token_type": "Bearer"})
	}))
	t.Cleanup(fm.server.Close)
	return fm
}

// signIn sets who signs in next: an account in tenant.
func (fm *fakeMicrosoft) signIn(tenant, object, name, email string) {
	fm.mu.Lock()
	defer fm.mu.Unlock()
	fm.nonce = ""
	fm.claims = map[string]any{"tid": tenant, "oid": object, "name": name, "preferred_username": email, "iss": "https://login.microsoftonline.com/" + tenant + "/v2.0"}
}

// newLinkingFixture is a Machinist where people sign in with GitHub or
// Microsoft, with the owainlewis admin signed in.
func newLinkingFixture(t *testing.T) (*oauthFixture, *fakeMicrosoft, *http.Cookie) {
	t.Helper()
	of := newOAuthFixture(t, "github:owainlewis")
	fm := newFakeMicrosoft(t)
	cfg := of.server.state().config
	cfg.Auth.Microsoft = config.AuthMicrosoft{Enabled: true, Tenants: []string{contosoTenant, config.MicrosoftPersonalAccounts}, ClientID: "ms-client", ClientSecret: "ms-secret"}
	of.server.mu.Lock()
	of.server.config = cfg
	of.server.mu.Unlock()
	of.server.microsoftLoginBase = fm.server.URL
	of.gh.setIdentity(101, "owainlewis", "Owain Lewis", "https://avatars.githubusercontent.com/u/101", []map[string]any{{"email": "owain@example.com", "primary": true, "verified": true}})
	_, admin := of.doOAuthLogin(t, "/", nil)
	if admin == nil {
		t.Fatal("admin did not sign in")
	}
	return of, fm, admin
}

// roundTrip runs a sign-in from start to callback, carrying cookies, and
// returns the callback's answer and the session cookie it set, if any.
func (of *oauthFixture) roundTrip(t *testing.T, fm *fakeMicrosoft, startPath string, cookies ...*http.Cookie) (*http.Response, *http.Cookie) {
	t.Helper()
	start := httptest.NewRequest(http.MethodGet, startPath, nil)
	start.Host = "machinist.example.com"
	for _, cookie := range cookies {
		start.AddCookie(cookie)
	}
	startRec := httptest.NewRecorder()
	of.h.ServeHTTP(startRec, start)
	if startRec.Code != http.StatusFound {
		t.Fatalf("start %s = %d: %s", startPath, startRec.Code, startRec.Body.String())
	}
	location, err := url.Parse(startRec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if fm != nil {
		fm.mu.Lock()
		fm.asked = location.Query().Get("nonce")
		fm.mu.Unlock()
	} else {
		of.gh.mu.Lock()
		of.gh.expectedPKCE = location.Query().Get("code_challenge")
		of.gh.mu.Unlock()
	}
	var handshake *http.Cookie
	for _, cookie := range startRec.Result().Cookies() {
		if cookie.Name == secureOAuthCookie {
			handshake = cookie
		}
	}
	if handshake == nil {
		t.Fatalf("start %s set no handshake cookie; went to %s", startPath, location)
	}
	callbackPath := "/auth/github/callback"
	if fm != nil {
		callbackPath = "/auth/microsoft/callback"
	}
	callback := httptest.NewRequest(http.MethodGet, callbackPath+"?code=c&state="+url.QueryEscape(location.Query().Get("state")), nil)
	callback.Host = "machinist.example.com"
	callback.AddCookie(handshake)
	for _, cookie := range cookies {
		if cookie.Name != secureOAuthCookie {
			callback.AddCookie(cookie)
		}
	}
	rec := httptest.NewRecorder()
	of.h.ServeHTTP(rec, callback)
	return rec.Result(), findCookie(rec.Result())
}

func (of *oauthFixture) call(t *testing.T, method, path string, body any, cookie *http.Cookie) (int, map[string]any) {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Host = "machinist.example.com"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://machinist.example.com")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	of.h.ServeHTTP(rec, req)
	var reply map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &reply)
	return rec.Code, reply
}

func (of *oauthFixture) prepareInvite(t *testing.T, secret string) *http.Cookie {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/invites/prepare", strings.NewReader(`{"token":"`+secret+`"}`))
	req.Host = "machinist.example.com"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	of.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"microsoft":"/auth/microsoft/start"`) {
		t.Fatalf("prepare = %d: %s", rec.Code, rec.Body.String())
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == secureOAuthCookie {
			return cookie
		}
	}
	t.Fatal("prepare set no cookie")
	return nil
}

func TestAnEmailInviteIsAcceptedWithMicrosoftAndTheMemberLinksGitHub(t *testing.T) {
	of, fm, _ := newLinkingFixture(t)
	_, secret, err := of.store.CreateInvite(t.Context(), tickets.UserRoleMember, "", "ada.personal@example.com", "cli")
	if err != nil {
		t.Fatal(err)
	}

	// Another company's account is turned away before any invite is read.
	fm.signIn("99999999-2222-3333-4444-555555555555", "x", "Mallory", "mallory@fabrikam.com")
	if resp, cookie := of.roundTrip(t, fm, "/auth/microsoft/start", of.prepareInvite(t, secret)); resp.Header.Get("Location") != "/#/sign-in?error=tenant" || cookie != nil {
		t.Fatalf("other tenant = %q", resp.Header.Get("Location"))
	}
	// An ID token for another sign-in is refused.
	fm.signIn(contosoTenant, "ada-oid", "Ada Lovelace", "ada@contoso.com")
	fm.mu.Lock()
	fm.nonce = "replayed"
	fm.mu.Unlock()
	if resp, cookie := of.roundTrip(t, fm, "/auth/microsoft/start", of.prepareInvite(t, secret)); resp.Header.Get("Location") != "/#/sign-in?error=oauth_failed" || cookie != nil {
		t.Fatalf("replayed token = %q", resp.Header.Get("Location"))
	}
	// Without the invite link, an uninvited Microsoft account gets nowhere.
	fm.signIn(contosoTenant, "ada-oid", "Ada Lovelace", "ada@contoso.com")
	if resp, _ := of.roundTrip(t, fm, "/auth/microsoft/start"); resp.Header.Get("Location") != "/#/sign-in?error=not_invited" {
		t.Fatalf("no invite = %q", resp.Header.Get("Location"))
	}
	// Through the link, Ada's work account accepts the invite to her other
	// address.
	resp, ada := of.roundTrip(t, fm, "/auth/microsoft/start", of.prepareInvite(t, secret))
	if resp.Header.Get("Location") != "/" || ada == nil {
		t.Fatalf("accept = %q", resp.Header.Get("Location"))
	}
	status, me := of.call(t, http.MethodGet, "/api/v1/me", nil, ada)
	if user, _ := me["user"].(map[string]any); status != http.StatusOK || user["name"] != "Ada Lovelace" || user["email"] != "ada@contoso.com" || me["role"] != "member" {
		t.Fatalf("me = %d %v", status, me)
	}

	// She links her GitHub account, and can then sign in with either.
	of.gh.setIdentity(303, "ada-codes", "Ada", "https://avatars.githubusercontent.com/u/303", nil)
	resp, _ = of.roundTrip(t, nil, "/auth/github/start?link=1", ada)
	if resp.Header.Get("Location") != "/#/settings/account?linked=github" {
		t.Fatalf("link GitHub = %q", resp.Header.Get("Location"))
	}
	status, linked := of.call(t, http.MethodGet, "/api/v1/me/linked-accounts", nil, ada)
	github, _ := linked["github"].(map[string]any)
	microsoft, _ := linked["microsoft"].(map[string]any)
	if status != http.StatusOK || github["linked"] != true || github["login"] != "ada-codes" || microsoft["linked"] != true || microsoft["email"] != "ada@contoso.com" {
		t.Fatalf("linked accounts = %d %v", status, linked)
	}
	if resp, cookie := of.roundTrip(t, nil, "/auth/github/start"); resp.Header.Get("Location") != "/" || cookie == nil {
		t.Fatalf("GitHub sign-in after linking = %q", resp.Header.Get("Location"))
	}
	// Nobody else's GitHub account can be linked to her: owainlewis is the admin's.
	of.gh.setIdentity(101, "owainlewis", "Owain Lewis", "", nil)
	resp, _ = of.roundTrip(t, nil, "/auth/github/start?link=1", ada)
	if resp.Header.Get("Location") != "/#/settings/account?error=account_taken" {
		t.Fatalf("second GitHub = %q", resp.Header.Get("Location"))
	}
	// Linking needs someone signed in.
	start := httptest.NewRequest(http.MethodGet, "/auth/microsoft/start?link=1", nil)
	start.Host = "machinist.example.com"
	rec := httptest.NewRecorder()
	of.h.ServeHTTP(rec, start)
	if rec.Header().Get("Location") != "/#/sign-in" {
		t.Fatalf("link signed out = %q", rec.Header().Get("Location"))
	}

	// She may drop Microsoft, which leaves GitHub; not then GitHub too.
	if status, _ := of.call(t, http.MethodDelete, "/api/v1/me/linked-accounts/microsoft", nil, ada); status != http.StatusNoContent {
		t.Fatalf("unlink Microsoft = %d", status)
	}
	if status, reply := of.call(t, http.MethodDelete, "/api/v1/me/linked-accounts/github", nil, ada); status != http.StatusConflict {
		t.Fatalf("unlink the last sign-in = %d %v", status, reply)
	}
}

func TestAMemberLinksAnAzureDevOpsTokenThatTheirJobsUse(t *testing.T) {
	of, _, admin := newLinkingFixture(t)
	fake := fakeAzureDevOps(t, map[string]string{"shared-pat": "Machinist Bot", "owain-pat": "Owain Lewis"})
	azure := newAzureDevOps(config.AzureDevOps{Organization: "contoso", PAT: "shared-pat", PATEnv: "AZURE_DEVOPS_PAT"}, of.store.UserLogin)
	azure.forge.Client.BaseURL = fake.URL
	of.server.azure = azure

	// Without MACHINIST_SECRET_KEY, Machinist keeps no one's token.
	status, linked := of.call(t, http.MethodGet, "/api/v1/me/linked-accounts", nil, admin)
	if view, _ := linked["azure_devops"].(map[string]any); status != http.StatusOK || view["available"] != false || !strings.Contains(view["reason"].(string), "MACHINIST_SECRET_KEY") {
		t.Fatalf("without a key = %d %v", status, linked)
	}
	if status, _ := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/azure-devops", map[string]string{"token": "owain-pat"}, admin); status != http.StatusConflict {
		t.Fatalf("link without a key = %d", status)
	}

	box, err := secretbox.New(testSecretKey)
	if err != nil {
		t.Fatal(err)
	}
	of.server.secrets = box
	azure.linked = linkedAzureTokens(of.store, box)
	if status, reply := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/azure-devops", map[string]string{"token": "wrong"}, admin); status != http.StatusBadRequest || !strings.Contains(reply["error"].(string), "did not accept that token") {
		t.Fatalf("refused token = %d %v", status, reply)
	}
	status, reply := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/azure-devops", map[string]string{"token": "owain-pat"}, admin)
	if status != http.StatusOK || reply["name"] != "Owain Lewis" || reply["email"] != "owain.lewis@contoso.com" {
		t.Fatalf("link = %d %v", status, reply)
	}
	me, err := of.store.FindUserByIDOrLogin(t.Context(), "owainlewis")
	if err != nil {
		t.Fatal(err)
	}
	// The token is kept sealed, and the owner's jobs sign in with it alone.
	stored, err := of.store.LinkedAccountOf(t.Context(), me.ID, tickets.ProviderAzureDevOps)
	if err != nil || strings.Contains(stored.Secret, "owain-pat") {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
	if got, _ := azure.credentials.Authorization(forge.ForOwner(t.Context(), me.ID)); got != azdo.Authorization("owain-pat") {
		t.Fatalf("owner's jobs sign in with %q", got)
	}
	if got, _ := azure.credentials.Authorization(forge.ForOwner(t.Context(), "usr_someone_else")); got != azdo.Authorization("shared-pat") {
		t.Fatalf("other jobs sign in with %q", got)
	}
	// Azure Boards finds her by the email work item history names her with.
	if id, err := of.store.UserByLinkedEmail(t.Context(), "Owain.Lewis@contoso.com", tickets.ProviderAzureDevOps); err != nil || id != me.ID {
		t.Fatalf("Boards tagger = %q, %v", id, err)
	}
	if status, _ := of.call(t, http.MethodDelete, "/api/v1/me/linked-accounts/azure-devops", nil, admin); status != http.StatusNoContent {
		t.Fatalf("unlink = %d", status)
	}
	if got, _ := azure.credentials.Authorization(forge.ForOwner(t.Context(), me.ID)); got != azdo.Authorization("shared-pat") {
		t.Fatalf("after unlinking, owner's jobs sign in with %q", got)
	}
}

func TestAMemberLinksATokenForEachAzureDevOpsOrganization(t *testing.T) {
	of, _, admin := newLinkingFixture(t)
	fake := fakeAzureDevOps(t, map[string]string{"shared-pat": "Machinist Bot", "owain-pat": "Owain Lewis", "fabrikam/owain-fabrikam": "Owain Fabrikam"},
		"/Fabrikam/Q/_apis/git/repositories/s")
	azure := newAzureDevOps(config.AzureDevOps{Organization: "contoso", PAT: "shared-pat", PATEnv: "AZURE_DEVOPS_PAT"}, of.store.UserLogin)
	azure.forge.Client.BaseURL = fake.URL
	of.server.azure = azure
	box, err := secretbox.New(testSecretKey)
	if err != nil {
		t.Fatal(err)
	}
	of.server.secrets = box
	azure.linked = linkedAzureTokens(of.store, box)
	me, err := of.store.FindUserByIDOrLogin(t.Context(), "owainlewis")
	if err != nil {
		t.Fatal(err)
	}

	// A repository in another organization is connected though no one can
	// reach it yet: each job there signs in with its owner's token.
	const fabrikamRepo = "dev.azure.com/Fabrikam/Q/s"
	if err := of.store.AddRepository(t.Context(), fabrikamRepo, "test"); err != nil {
		t.Fatal(err)
	}
	if problem := azure.problem(forge.ForOwner(t.Context(), me.ID), fabrikamRepo, true); problem != "" {
		t.Fatalf("problem before linking = %q", problem)
	}
	_, linked := of.call(t, http.MethodGet, "/api/v1/me/linked-accounts", nil, admin)
	if view := linked["azure_devops"].(map[string]any); fmt.Sprint(view["known_organizations"]) != "[contoso Fabrikam]" {
		t.Fatalf("known organizations = %v", view["known_organizations"])
	}

	// A fabrikam token does not sign in to contoso, where it goes by default.
	if status, reply := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/azure-devops", map[string]string{"token": "owain-fabrikam"}, admin); status != http.StatusBadRequest || !strings.Contains(reply["error"].(string), "organization contoso did not accept") {
		t.Fatalf("fabrikam token for contoso = %d %v", status, reply)
	}
	if status, reply := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/azure-devops", map[string]string{"token": "owain-fabrikam", "organization": "not/one"}, admin); status != http.StatusBadRequest {
		t.Fatalf("bad organization = %d %v", status, reply)
	}
	status, reply := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/azure-devops", map[string]string{"token": "owain-fabrikam", "organization": "fabrikam"}, admin)
	if status != http.StatusOK || reply["organization"] != "Fabrikam" || reply["name"] != "Owain Fabrikam" {
		t.Fatalf("link for fabrikam = %d %v", status, reply)
	}
	if status, reply := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/azure-devops", map[string]string{"token": "owain-pat"}, admin); status != http.StatusOK || reply["organization"] != "contoso" {
		t.Fatalf("link for contoso = %d %v", status, reply)
	}
	_, linked = of.call(t, http.MethodGet, "/api/v1/me/linked-accounts", nil, admin)
	organizations := linked["azure_devops"].(map[string]any)["organizations"].([]any)
	if len(organizations) != 2 || organizations[0].(map[string]any)["organization"] != "contoso" || organizations[1].(map[string]any)["email"] != "owain.fabrikam@contoso.com" {
		t.Fatalf("linked organizations = %v", organizations)
	}

	// Each job signs in to its repository's organization with the owner's
	// token for it; no one else's reaches fabrikam, not even Machinist's own.
	tokens := runTokens(nil, azure)
	if token, err := tokens(t.Context(), me.ID, fabrikamRepo); err != nil || token != "owain-fabrikam" {
		t.Fatalf("fabrikam run token = %q, %v", token, err)
	}
	if token, err := tokens(t.Context(), me.ID, "dev.azure.com/contoso/P/r"); err != nil || token != "owain-pat" {
		t.Fatalf("contoso run token = %q, %v", token, err)
	}
	if _, err := tokens(t.Context(), "usr_someone_else", fabrikamRepo); !errors.Is(err, errNoAzureSignIn) || !strings.Contains(err.Error(), "Fabrikam") {
		t.Fatalf("someone else's fabrikam job: err = %v", err)
	}
	repo, _ := forge.ParseRepo(fabrikamRepo)
	if _, err := azure.forge.Client.Repository(forge.ForOwner(t.Context(), me.ID), repo); err != nil {
		t.Fatalf("read the fabrikam repository as its owner: %v", err)
	}

	if status, _ := of.call(t, http.MethodDelete, "/api/v1/me/linked-accounts/azure-devops?organization=fabrikam", nil, admin); status != http.StatusNoContent {
		t.Fatalf("unlink fabrikam = %d", status)
	}
	if _, err := tokens(t.Context(), me.ID, fabrikamRepo); !errors.Is(err, errNoAzureSignIn) {
		t.Fatalf("fabrikam after unlinking: err = %v", err)
	}
	if token, err := tokens(t.Context(), me.ID, "dev.azure.com/contoso/P/r"); err != nil || token != "owain-pat" {
		t.Fatalf("unlinking fabrikam took contoso's token: %q, %v", token, err)
	}
}

func TestMachinistsTokenForAnotherOrganizationCoversWorkNoOneLinkedATokenFor(t *testing.T) {
	of, _, admin := newLinkingFixture(t)
	fake := fakeAzureDevOps(t, map[string]string{"shared-pat": "Machinist Bot", "fabrikam/fabrikam-shared": "Machinist Fabrikam", "fabrikam/owain-fabrikam": "Owain Fabrikam"})
	settings := config.AzureDevOps{
		Organization: "contoso", PAT: "shared-pat", PATEnv: "AZURE_DEVOPS_PAT",
		Organizations: map[string]*config.AzureOrganization{"Fabrikam": {PATEnv: "FABRIKAM_PAT", PAT: "fabrikam-shared"}},
	}
	azure := newAzureDevOps(settings, of.store.UserLogin)
	azure.forge.Client.BaseURL = fake.URL
	of.server.azure = azure
	box, err := secretbox.New(testSecretKey)
	if err != nil {
		t.Fatal(err)
	}
	of.server.secrets = box
	azure.linked = linkedAzureTokens(of.store, box)
	me, err := of.store.FindUserByIDOrLogin(t.Context(), "owainlewis")
	if err != nil {
		t.Fatal(err)
	}

	// Work no one linked a token for signs in with Machinist's own for its
	// organization; an organization Machinist has none for still fails.
	tokens := runTokens(nil, azure)
	if token, err := tokens(t.Context(), "usr_someone_else", "dev.azure.com/fabrikam/Q/s"); err != nil || token != "fabrikam-shared" {
		t.Fatalf("someone else's fabrikam job = %q, %v", token, err)
	}
	if token, err := tokens(t.Context(), "", "dev.azure.com/Fabrikam/Q/s"); err != nil || token != "fabrikam-shared" {
		t.Fatalf("no one's fabrikam job = %q, %v", token, err)
	}
	if _, err := tokens(t.Context(), me.ID, "dev.azure.com/northwind/P/r"); !errors.Is(err, errNoAzureSignIn) || !strings.Contains(err.Error(), "azure_devops.organizations") {
		t.Fatalf("northwind job: err = %v", err)
	}
	// A member's own token for the organization comes first.
	if status, reply := of.call(t, http.MethodPost, "/api/v1/me/linked-accounts/azure-devops", map[string]string{"token": "owain-fabrikam", "organization": "fabrikam"}, admin); status != http.StatusOK || reply["organization"] != "Fabrikam" {
		t.Fatalf("link for fabrikam = %d %v", status, reply)
	}
	if token, err := tokens(t.Context(), me.ID, "dev.azure.com/fabrikam/Q/s"); err != nil || token != "owain-fabrikam" {
		t.Fatalf("owner's fabrikam job = %q, %v", token, err)
	}
	_, linked := of.call(t, http.MethodGet, "/api/v1/me/linked-accounts", nil, admin)
	if view := linked["azure_devops"].(map[string]any); fmt.Sprint(view["known_organizations"]) != "[contoso Fabrikam]" {
		t.Fatalf("known organizations = %v", view["known_organizations"])
	}

	// The setup page signs in to each organization, and names the variable
	// to replace when Azure DevOps refuses one.
	if check := azure.signInCheck(t.Context(), true); !check.OK || !strings.Contains(check.Detail, "Signs in to Fabrikam as Machinist Fabrikam.") {
		t.Fatalf("check = %+v", check)
	}
	settings.Organizations["Fabrikam"].PAT = "expired"
	refused := newAzureDevOps(settings, of.store.UserLogin)
	refused.forge.Client.BaseURL = fake.URL
	if check := refused.signInCheck(t.Context(), true); check.OK || !strings.Contains(check.Fix, "Fabrikam") || !strings.Contains(check.Fix, "FABRIKAM_PAT") {
		t.Fatalf("check with a refused token = %+v", check)
	}
}

// fakeMailer keeps what it is asked to send.
type fakeMailer struct {
	mu   sync.Mutex
	sent []string
	err  error
}

func (m *fakeMailer) Send(_ context.Context, to, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, to+"\n"+subject+"\n"+body)
	return nil
}

func TestEmailInvitesAskForAMailServerAndThenGoOutByEmail(t *testing.T) {
	of, _, admin := newLinkingFixture(t)
	invite := map[string]string{"role": "member", "email": "ada@contoso.com"}

	// No mail server: the invite is made, and the page is told to ask for one.
	status, reply := of.call(t, http.MethodPost, "/api/v1/team/invites", invite, admin)
	if status != http.StatusCreated || reply["email_setup_needed"] != true || reply["invite_url"] == "" {
		t.Fatalf("no mail server = %d %v", status, reply)
	}
	server := map[string]any{"smtp_host": "smtp.contoso.com", "from": "Machinist <machinist@contoso.com>", "username": "machinist@contoso.com", "password": "hunter2"}
	if status, reply := of.call(t, http.MethodPut, "/api/v1/settings/email", server, admin); status != http.StatusConflict || !strings.Contains(reply["error"].(string), "MACHINIST_SECRET_KEY") {
		t.Fatalf("password without a key = %d %v", status, reply)
	}
	box, _ := secretbox.New(testSecretKey)
	of.server.secrets = box
	if status, reply := of.call(t, http.MethodPut, "/api/v1/settings/email", map[string]any{"smtp_host": "smtp.contoso.com:587", "from": "machinist@contoso.com"}, admin); status != http.StatusBadRequest || !strings.Contains(reply["error"].(string), "smtp_host") {
		t.Fatalf("host with a port = %d %v", status, reply)
	}
	status, saved := of.call(t, http.MethodPut, "/api/v1/settings/email", server, admin)
	if status != http.StatusOK || saved["source"] != "settings" || saved["smtp_port"] != float64(587) || saved["has_password"] != true || saved["password"] != nil {
		t.Fatalf("save = %d %v", status, saved)
	}
	raw, _ := of.store.Setting(t.Context(), tickets.SettingEmail)
	if strings.Contains(raw, "hunter2") {
		t.Fatalf("the password is kept in the clear: %s", raw)
	}
	// Saving again without the password keeps it.
	delete(server, "password")
	if status, saved := of.call(t, http.MethodPut, "/api/v1/settings/email", server, admin); status != http.StatusOK || saved["has_password"] != true {
		t.Fatalf("save again = %d %v", status, saved)
	}

	mail := &fakeMailer{}
	var made config.Email
	of.server.newMailer = func(email config.Email) mailer { made = email; return mail }
	status, reply = of.call(t, http.MethodPost, "/api/v1/team/invites", invite, admin)
	if status != http.StatusCreated || reply["emailed"] != true || made.Password != "hunter2" || made.SMTPHost != "smtp.contoso.com" {
		t.Fatalf("invite = %d %v, mailer %+v", status, reply, made)
	}
	if len(mail.sent) != 1 || !strings.HasPrefix(mail.sent[0], "ada@contoso.com\n") || !strings.Contains(mail.sent[0], reply["invite_url"].(string)) {
		t.Fatalf("sent = %q", mail.sent)
	}
	// A GitHub login invite has no address to send to.
	if status, reply := of.call(t, http.MethodPost, "/api/v1/team/invites", map[string]string{"role": "member", "github_login": "grace"}, admin); status != http.StatusCreated || reply["emailed"] != nil {
		t.Fatalf("GitHub invite = %d %v", status, reply)
	}
	// A send that fails still leaves a link to copy.
	mail.err = net.ErrClosed
	invite["email"] = "grace@contoso.com"
	if status, reply := of.call(t, http.MethodPost, "/api/v1/team/invites", invite, admin); status != http.StatusCreated || reply["emailed"] != false || !strings.Contains(reply["email_error"].(string), "Copy the link") {
		t.Fatalf("failed send = %d %v", status, reply)
	}
}

func TestTheMailerSendsNothingWithoutTLS(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	got := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		_, _ = conn.Write([]byte("220 mail.test ESMTP\r\n"))
		var said []string
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				break
			}
			said = append(said, strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(line, "EHLO"):
				_, _ = conn.Write([]byte("250-mail.test\r\n250 AUTH PLAIN\r\n"))
			case strings.HasPrefix(line, "QUIT"):
				_, _ = conn.Write([]byte("221 bye\r\n"))
			default:
				_, _ = conn.Write([]byte("250 OK\r\n"))
			}
		}
		got <- strings.Join(said, "|")
	}()
	host, port, _ := net.SplitHostPort(listener.Addr().String())
	sender := newMailer(config.Email{SMTPHost: host, SMTPPort: atoi(t, port), From: "machinist@contoso.com", Username: "u", Password: "p"})
	err = sender.Send(t.Context(), "ada@contoso.com", "Invite", "secret link")
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("Send = %v", err)
	}
	if said := <-got; strings.Contains(said, "AUTH") || strings.Contains(said, "MAIL") || strings.Contains(said, "DATA") {
		t.Fatalf("the client went on without TLS: %s", said)
	}
}

func atoi(t *testing.T, text string) int {
	t.Helper()
	var n int
	for _, c := range text {
		n = n*10 + int(c-'0')
	}
	return n
}

func TestInviteMessagesKeepEachHeaderToOneLine(t *testing.T) {
	raw := string(message("Machinist <machinist@contoso.com>", "ada@contoso.com", "Hi\r\nBcc: mallory@example.com", "line one\n.\nend"))
	if strings.Contains(raw, "\r\nBcc:") || !strings.Contains(raw, "\r\n..\r\n") || !strings.Contains(raw, "@contoso.com>\r\n") {
		t.Fatalf("message = %q", raw)
	}
}
