package controlplane

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/tickets"
)

// fakeAuth0 is an Auth0 tenant's token endpoint, answering with an ID token
// for whoever the test says signs in.
type fakeAuth0 struct {
	server *httptest.Server
	mu     sync.Mutex
	claims map[string]any
	// asked is the nonce, and challenge the PKCE challenge, of the last
	// authorize request.
	asked, challenge string
	// mgmt, when set, answers the Management API.
	mgmt http.Handler
}

func newFakeAuth0(t *testing.T) *fakeAuth0 {
	t.Helper()
	fa := &fakeAuth0{}
	fa.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fa.mgmt != nil && (strings.HasPrefix(r.URL.Path, "/api/v2/") || (r.URL.Path == "/oauth/token" && strings.HasPrefix(r.Header.Get("Content-Type"), "application/json"))) {
			fa.mgmt.ServeHTTP(w, r)
			return
		}
		fa.mu.Lock()
		defer fa.mu.Unlock()
		if r.URL.Path != "/oauth/token" || r.FormValue("client_secret") != "a0-secret" || r.FormValue("grant_type") != "authorization_code" ||
			pkceS256Challenge(r.FormValue("code_verifier")) != fa.challenge || r.FormValue("redirect_uri") != "https://machinist.example.com/auth/auth0/callback" {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		claims := map[string]any{"iss": fa.server.URL + "/", "aud": "a0-client", "exp": time.Now().Add(time.Hour).Unix(), "nonce": fa.asked}
		for name, value := range fa.claims {
			claims[name] = value
		}
		payload, _ := json.Marshal(claims)
		token := "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(payload) + ".c2lnbmF0dXJl"
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": token, "token_type": "Bearer"})
	}))
	t.Cleanup(fa.server.Close)
	return fa
}

// signIn sets who signs in next, with these Auth0 roles and teams. A nil
// list leaves its claim out.
func (fa *fakeAuth0) signIn(subject, email string, verified bool, roles, teams []string, extra map[string]any) {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	fa.claims = map[string]any{"sub": subject, "name": strings.Split(email, "@")[0], "email": email, "email_verified": verified}
	if roles != nil {
		fa.claims[config.DefaultAuth0RolesClaim] = roles
	}
	if teams != nil {
		fa.claims["https://machinist/teams"] = teams
	}
	for name, value := range extra {
		fa.claims[name] = value
	}
}

type auth0Fixture struct {
	*oauthFixture
	auth0 *fakeAuth0
}

// newAuth0Fixture is a Machinist where people sign in through Auth0 alone,
// and ada@example.com is the admin to bootstrap.
func newAuth0Fixture(t *testing.T, tweaks ...func(*config.Config)) *auth0Fixture {
	t.Helper()
	store := openTestStore(t)
	fa := newFakeAuth0(t)
	cfg := testConfig()
	cfg.Server.PublicURL = "https://machinist.example.com"
	cfg.Auth.BootstrapAdmin = "email:ada@example.com"
	cfg.Auth.Auth0 = config.AuthAuth0{
		Enabled:      true,
		Domain:       "tenant.example",
		RolesClaim:   config.DefaultAuth0RolesClaim,
		Roles:        map[string]string{"machinist-admin": "admin", "engineer": "member"},
		TeamsClaim:   "https://machinist/teams",
		ClientID:     "a0-client",
		ClientSecret: "a0-secret",
	}
	for _, tweak := range tweaks {
		tweak(&cfg)
	}
	logs := &bytes.Buffer{}
	srv, err := New(cfg, store, testFactory(), "v1.2.3", logs)
	if err != nil {
		t.Fatal(err)
	}
	srv.auth0BaseOverride = fa.server.URL
	srv.oauthHTTPClient = fa.server.Client()
	srv.authLimiter = newIPRateLimiter(1000, 1000, 1000, nil)
	return &auth0Fixture{oauthFixture: &oauthFixture{server: srv, store: store, h: srv.Handler(), logs: logs}, auth0: fa}
}

// start begins a sign-in and returns where it sent the browser and the
// handshake cookie.
func (af *auth0Fixture) start(t *testing.T, path string, cookies ...*http.Cookie) (*url.URL, *http.Cookie) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "machinist.example.com"
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	af.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("start %s = %d: %s", path, rec.Code, rec.Body.String())
	}
	location, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == secureOAuthCookie {
			return location, cookie
		}
	}
	t.Fatalf("start %s set no handshake cookie; went to %s", path, location)
	return nil, nil
}

// callback finishes a sign-in with the query Auth0 sends back.
func (af *auth0Fixture) callback(t *testing.T, query string, cookies ...*http.Cookie) (string, *http.Cookie) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/auth/auth0/callback?"+query, nil)
	req.Host = "machinist.example.com"
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	af.h.ServeHTTP(rec, req)
	return rec.Header().Get("Location"), findCookie(rec.Result())
}

// signIn runs a sign-in from start to callback and returns where it ended
// and the session cookie it set, if any.
func (af *auth0Fixture) signIn(t *testing.T, path string, cookies ...*http.Cookie) (string, *http.Cookie) {
	t.Helper()
	location, handshake := af.start(t, path, cookies...)
	if !strings.HasPrefix(location.String(), af.auth0.server.URL+"/authorize?") || location.Query().Get("client_id") != "a0-client" || location.Query().Get("code_challenge_method") != "S256" || location.Query().Get("scope") != "openid profile email" {
		t.Fatalf("authorize URL = %s", location)
	}
	af.auth0.mu.Lock()
	af.auth0.asked, af.auth0.challenge = location.Query().Get("nonce"), location.Query().Get("code_challenge")
	af.auth0.mu.Unlock()
	return af.callback(t, "code=c&state="+url.QueryEscape(location.Query().Get("state")), append([]*http.Cookie{handshake}, cookies...)...)
}

func (af *auth0Fixture) me(t *testing.T, session *http.Cookie) map[string]any {
	t.Helper()
	status, me := af.call(t, http.MethodGet, "/api/v1/me", nil, session)
	if status != http.StatusOK {
		t.Fatalf("me = %d %v", status, me)
	}
	return me
}

func TestAuth0IsTheOnlySignInAndItsRolesAndTeamsDecide(t *testing.T) {
	af := newAuth0Fixture(t)
	if status, reply := af.call(t, http.MethodGet, "/api/v1/auth/status", nil, nil); status != http.StatusOK || len(reply["methods"].([]any)) != 1 || reply["methods"].([]any)[0] != "auth0" {
		t.Fatalf("auth status = %d %v", status, reply)
	}

	// Ada, the admin to bootstrap, comes in as the admin Auth0 says she is.
	af.auth0.signIn("auth0|ada", "ada@example.com", true, []string{"Machinist-Admin"}, nil, nil)
	where, ada := af.signIn(t, "/auth/auth0/start")
	if where != "/" || ada == nil {
		t.Fatalf("bootstrap = %q", where)
	}
	if me := af.me(t, ada); me["role"] != "admin" {
		t.Fatalf("Ada = %v", me)
	}

	// Bob is not invited, and with no role Auth0 gives he gets nowhere either.
	af.auth0.signIn("auth0|bob", "bob@example.com", true, []string{"engineer"}, []string{"team-pf"}, nil)
	if where, cookie := af.signIn(t, "/auth/auth0/start"); where != "/#/sign-in?error=not_invited" || cookie != nil {
		t.Fatalf("uninvited = %q", where)
	}
	af.auth0.signIn("auth0|bob", "bob@example.com", true, []string{"contractor"}, nil, nil)
	if where, _ := af.signIn(t, "/auth/auth0/start"); where != "/#/sign-in?error=no_role" {
		t.Fatalf("no role = %q", where)
	}

	// Invites are by email, and their role is Auth0's to give.
	if status, _ := af.call(t, http.MethodPost, "/api/v1/team/invites", map[string]string{"role": "member", "github_login": "bob"}, ada); status != http.StatusBadRequest {
		t.Fatalf("GitHub invite = %d", status)
	}
	status, made := af.call(t, http.MethodPost, "/api/v1/team/invites", map[string]string{"role": "admin", "email": "bob@example.com"}, ada)
	invite, _ := made["invite"].(map[string]any)
	if status != http.StatusCreated || invite["role"] != "viewer" {
		t.Fatalf("invite = %d %v", status, made)
	}
	secret := made["invite_url"].(string)[strings.Index(made["invite_url"].(string), "#/invite#")+len("#/invite#"):]
	prepared, _ := af.call(t, http.MethodPost, "/api/v1/invites/prepare", map[string]string{"token": secret}, nil)
	if prepared != http.StatusOK {
		t.Fatalf("prepare = %d", prepared)
	}
	_, reply := af.call(t, http.MethodPost, "/api/v1/invites/prepare", map[string]string{"token": secret}, nil)
	if starts, _ := reply["start_urls"].(map[string]any); starts["auth0"] != "/auth/auth0/start" || reply["roles_managed"] != true {
		t.Fatalf("prepare reply = %v", reply)
	}

	platform, err := af.store.CreateTeam(t.Context(), tickets.NewTeam{Name: "Platform", Label: "team-pf"})
	if err != nil {
		t.Fatal(err)
	}
	// With his email verified, Bob's invite takes him without its link.
	af.auth0.signIn("auth0|bob", "bob@example.com", true, []string{"engineer"}, []string{"team-pf"}, nil)
	where, bob := af.signIn(t, "/auth/auth0/start")
	if where != "/" || bob == nil {
		t.Fatalf("Bob = %q", where)
	}
	bobID := af.me(t, bob)["user"].(map[string]any)["id"].(string)
	if me := af.me(t, bob); me["role"] != "member" {
		t.Fatalf("Bob = %v", me)
	}
	if team, err := af.store.Team(t.Context(), platform.ID); err != nil || !team.HasMember(bobID) {
		t.Fatalf("Platform = %+v, %v", team, err)
	}

	// Machinist's admins cannot change what Auth0 decides.
	if status, reply := af.call(t, http.MethodGet, "/api/v1/team/members", nil, ada); status != http.StatusOK || reply["roles_managed"] != true {
		t.Fatalf("members = %d %v", status, reply)
	}
	if status, _ := af.call(t, http.MethodPatch, "/api/v1/team/members/"+bobID, map[string]string{"role": "admin"}, ada); status != http.StatusConflict {
		t.Fatalf("change role = %d", status)
	}
	if status, reply := af.call(t, http.MethodGet, "/api/v1/teams", nil, ada); status != http.StatusOK || reply["members_managed"] != true {
		t.Fatalf("teams = %d %v", status, reply)
	}
	if status, _ := af.call(t, http.MethodDelete, "/api/v1/teams/"+platform.ID+"/members/"+bobID, nil, ada); status != http.StatusConflict {
		t.Fatalf("remove from team = %d", status)
	}
	// They may still disable someone.
	if status, _ := af.call(t, http.MethodPatch, "/api/v1/team/members/"+bobID, map[string]bool{"disabled": true}, ada); status != http.StatusOK {
		t.Fatalf("disable = %d", status)
	}
	if where, _ := af.signIn(t, "/auth/auth0/start"); where != "/#/sign-in?error=disabled" {
		t.Fatalf("disabled = %q", where)
	}
	if status, _ := af.call(t, http.MethodPatch, "/api/v1/team/members/"+bobID, map[string]bool{"disabled": false}, ada); status != http.StatusOK {
		t.Fatalf("enable = %d", status)
	}

	// Auth0 makes Bob an admin and takes him off every team; his next
	// sign-in says so.
	af.auth0.signIn("auth0|bob", "bob@example.com", true, []string{"engineer", "machinist-admin"}, []string{}, nil)
	if where, bob = af.signIn(t, "/auth/auth0/start"); where != "/" {
		t.Fatalf("Bob again = %q", where)
	}
	if me := af.me(t, bob); me["role"] != "admin" {
		t.Fatalf("Bob promoted = %v", me)
	}
	if team, err := af.store.Team(t.Context(), platform.ID); err != nil || team.HasMember(bobID) {
		t.Fatalf("Platform after = %+v, %v", team, err)
	}
	if !strings.Contains(af.logs.String(), "member.role_changed") {
		t.Fatalf("audit log has no role change:\n%s", af.logs.String())
	}

	// Signing out of Machinist goes on to sign out of Auth0.
	status, out := af.call(t, http.MethodDelete, "/api/v1/session", nil, bob)
	logout, _ := url.Parse(out["logout_url"].(string))
	if status != http.StatusOK || !strings.HasPrefix(out["logout_url"].(string), af.auth0.server.URL+"/v2/logout?") || logout.Query().Get("client_id") != "a0-client" || logout.Query().Get("returnTo") != "https://machinist.example.com/" {
		t.Fatalf("sign out = %d %v", status, out)
	}
}

func TestAuth0SignInRefusesATokenItShouldNotTrust(t *testing.T) {
	af := newAuth0Fixture(t)
	for name, extra := range map[string]map[string]any{
		"another sign-in's nonce": {"nonce": "replayed"},
		"another app":             {"aud": "other-client"},
		"another tenant":          {"iss": "https://evil.example/"},
		"expired":                 {"exp": time.Now().Add(-time.Hour).Unix()},
		"no user":                 {"sub": ""},
		"shared audience":         {"aud": []string{"other-client", "a0-client"}, "azp": "other-client"},
	} {
		af.auth0.signIn("auth0|ada", "ada@example.com", true, []string{"machinist-admin"}, nil, extra)
		if where, cookie := af.signIn(t, "/auth/auth0/start"); where != "/#/sign-in?error=oauth_failed" || cookie != nil {
			t.Errorf("%s = %q", name, where)
		}
	}
	// A list of audiences with Machinist's, issued to Machinist, is fine.
	af.auth0.signIn("auth0|ada", "ada@example.com", true, []string{"machinist-admin"}, nil, map[string]any{"aud": []string{"a0-client", "https://api.example"}, "azp": "a0-client"})
	if where, cookie := af.signIn(t, "/auth/auth0/start"); where != "/" || cookie == nil {
		t.Fatalf("several audiences = %q", where)
	}

	// Auth0 turning someone away, such as an Action denying them, says so.
	location, handshake := af.start(t, "/auth/auth0/start")
	if where, _ := af.callback(t, "error=access_denied&error_description=blocked&state="+url.QueryEscape(location.Query().Get("state")), handshake); where != "/#/sign-in?error=auth0_refused" {
		t.Fatalf("refused = %q", where)
	}
	// A callback without its handshake is refused.
	if where, _ := af.callback(t, "code=c&state=x"); where != "/#/sign-in?error=oauth_failed" {
		t.Fatalf("no handshake = %q", where)
	}
}

func TestAuth0IsOffUnlessTurnedOn(t *testing.T) {
	of := newOAuthFixture(t, "")
	req := httptest.NewRequest(http.MethodGet, "/auth/auth0/start", nil)
	req.Host = "machinist.example.com"
	rec := httptest.NewRecorder()
	of.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("start = %d", rec.Code)
	}
}
