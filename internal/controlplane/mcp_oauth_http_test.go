package controlplane

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/secretbox"
	"github.com/owainlewis/machinist/internal/tickets"
)

// fakeOAuthMCP is an MCP server that signs people in with OAuth, and its
// authorization server, which lets clients register themselves.
type fakeOAuthMCP struct {
	*httptest.Server
	mu         sync.Mutex
	challenges map[string]string
	valid      map[string]bool
	issued     int
	registered int
}

func newFakeOAuthMCP(t *testing.T) *fakeOAuthMCP {
	t.Helper()
	fake := &fakeOAuthMCP{challenges: map[string]string{}, valid: map[string]bool{}}
	tools := mcp.NewServer(&mcp.Implementation{Name: "designs"}, nil)
	tools.AddTool(&mcp.Tool{Name: "get_file", InputSchema: map[string]any{"type": "object"}, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{}, nil
	})
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return tools }, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		ok := fake.valid[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		fake.mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+fake.URL+`/.well-known/oauth-protected-resource/mcp"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mcpHandler.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"resource": fake.URL + "/mcp", "authorization_servers": []string{fake.URL}, "scopes_supported": []string{"files:read"}})
	})
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": fake.URL, "authorization_endpoint": fake.URL + "/authorize", "token_endpoint": fake.URL + "/token", "registration_endpoint": fake.URL + "/register"})
	})
	mux.HandleFunc("POST /register", func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		fake.registered++
		fake.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "machinist-client"})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		refuse := func() {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
		}
		if r.FormValue("client_id") != "machinist-client" || r.FormValue("resource") != fake.URL+"/mcp" {
			refuse()
			return
		}
		switch r.FormValue("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != fake.challenges[r.FormValue("code")] {
				refuse()
				return
			}
		case "refresh_token":
			if !strings.HasPrefix(r.FormValue("refresh_token"), "refresh-") {
				refuse()
				return
			}
		}
		fake.issued++
		access := fmt.Sprintf("access-%d", fake.issued)
		fake.valid[access] = true
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "token_type": "Bearer", "refresh_token": fmt.Sprintf("refresh-%d", fake.issued), "expires_in": 3600})
	})
	fake.Server = httptest.NewServer(mux)
	t.Cleanup(fake.Close)
	return fake
}

// authorize plays the person signing in at the authorization server: it
// gives a code for the request's PKCE challenge.
func (fake *fakeOAuthMCP) authorize(t *testing.T, location string) (code, state string) {
	t.Helper()
	parsed, err := url.Parse(location)
	if err != nil || !strings.HasPrefix(location, fake.URL+"/authorize?") {
		t.Fatalf("went to %s, not the authorization server", location)
	}
	query := parsed.Query()
	if query.Get("client_id") != "machinist-client" || query.Get("resource") != fake.URL+"/mcp" || query.Get("scope") != "files:read" || query.Get("redirect_uri") != "https://machinist.example.com/auth/mcp/callback" {
		t.Fatalf("authorize = %s", location)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	code = fmt.Sprintf("code-%d", len(fake.challenges)+1)
	fake.challenges[code] = query.Get("code_challenge")
	return code, query.Get("state")
}

// connect runs connecting an account from start to callback and returns where
// the browser ends up.
func (of *oauthFixture) connect(t *testing.T, fake *fakeOAuthMCP, startPath string, member *http.Cookie) string {
	t.Helper()
	start := httptest.NewRequest(http.MethodGet, startPath, nil)
	start.Host = "machinist.example.com"
	start.AddCookie(member)
	startRec := httptest.NewRecorder()
	of.h.ServeHTTP(startRec, start)
	if startRec.Code != http.StatusFound {
		t.Fatalf("start = %d: %s", startRec.Code, startRec.Body.String())
	}
	location := startRec.Header().Get("Location")
	if !strings.HasPrefix(location, fake.URL) {
		return location
	}
	var handshake *http.Cookie
	for _, cookie := range startRec.Result().Cookies() {
		if cookie.Name == secureOAuthCookie {
			handshake = cookie
		}
	}
	code, state := fake.authorize(t, location)
	callback := httptest.NewRequest(http.MethodGet, "/auth/mcp/callback?code="+code+"&state="+url.QueryEscape(state), nil)
	callback.Host = "machinist.example.com"
	callback.AddCookie(handshake)
	callback.AddCookie(member)
	rec := httptest.NewRecorder()
	of.h.ServeHTTP(rec, callback)
	if rec.Code != http.StatusFound {
		t.Fatalf("callback = %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Header().Get("Location")
}

// withMCPServer puts an MCP server in the fixture's factory.
func (of *oauthFixture) withMCPServer(name, body string) {
	of.server.mu.Lock()
	defer of.server.mu.Unlock()
	updated := *of.server.factory
	updated.Files = map[string]string{}
	for path, file := range of.server.factory.Files {
		updated.Files[path] = file
	}
	updated.Files["mcp/"+name+".json"] = body
	of.server.factory = &updated
}

func TestAnAdminConnectsTheSharedAccountAndAMemberTheirOwn(t *testing.T) {
	of, _, admin := newLinkingFixture(t)
	fake := newFakeOAuthMCP(t)
	of.withMCPServer("designs", `{"type": "http", "url": "`+fake.URL+`/mcp", "oauth": {}}`)

	// Without MACHINIST_SECRET_KEY, Machinist keeps no account.
	if got := of.connect(t, fake, "/auth/mcp/designs/start?account=own", admin); !strings.HasPrefix(got, "/#/settings/account?") || !strings.Contains(got, "MACHINIST_SECRET_KEY") {
		t.Fatalf("connect without a key went to %s", got)
	}
	box, err := secretbox.New(testSecretKey)
	if err != nil {
		t.Fatal(err)
	}
	accounts := newMCPAccounts(of.store, box, fake.Client())
	accounts.factory = func() *factory.Factory { return of.server.state().factory }
	of.server.mcp = accounts

	// A server that does not sign in with OAuth has nothing to connect.
	if got := of.connect(t, fake, "/auth/mcp/missing/start?account=shared", admin); !strings.Contains(got, "mcp_error=") {
		t.Fatalf("connect to no server went to %s", got)
	}
	if got := of.connect(t, fake, "/auth/mcp/designs/start?account=shared", admin); got != "/#/settings/pipelines?mcp_connected=designs" {
		t.Fatalf("connect shared went to %s", got)
	}
	// The connected account lists the server's tools.
	deadline := time.Now().Add(10 * time.Second)
	for {
		discoveries, err := of.store.MCPDiscoveries(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if found := discoveries["designs"]; found.State == tickets.DiscoveryIdle && (len(found.Tools) > 0 || found.Error != "") {
			if len(found.Tools) != 1 || found.Tools[0].Name != "get_file" || !found.Tools[0].ReadOnly || found.ToolsRunner != controlPlaneLister {
				t.Fatalf("discovery = %+v", found)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the tools were never listed: %+v", discoveries["designs"])
		}
		time.Sleep(20 * time.Millisecond)
	}

	me, err := of.store.FindUserByIDOrLogin(t.Context(), "owainlewis")
	if err != nil {
		t.Fatal(err)
	}
	// A job nobody owns, and one whose owner has no account, use the shared one.
	tokens, err := accounts.tokens(t.Context(), "", []string{"designs"})
	if err != nil || tokens["designs"] != "access-1" {
		t.Fatalf("tokens = %v, %v", tokens, err)
	}
	if tokens, err := accounts.tokens(t.Context(), me.ID, []string{"designs"}); err != nil || tokens["designs"] != "access-1" {
		t.Fatalf("owner without their own = %v, %v", tokens, err)
	}
	// Tokens are kept sealed.
	stored, err := of.store.MCPOAuthAccount(t.Context(), "designs", "")
	if err != nil || strings.Contains(stored.AccessToken, "access-1") || strings.Contains(stored.RefreshToken, "refresh-1") || stored.ConnectedBy != me.ID {
		t.Fatalf("stored = %+v, %v", stored, err)
	}

	// Their own account wins for their jobs.
	if got := of.connect(t, fake, "/auth/mcp/designs/start?account=own", admin); got != "/#/settings/account?mcp_connected=designs" {
		t.Fatalf("connect own went to %s", got)
	}
	own, err := accounts.tokens(t.Context(), me.ID, []string{"designs"})
	if err != nil || own["designs"] == "access-1" || !strings.HasPrefix(own["designs"], "access-") {
		t.Fatalf("own tokens = %v, %v", own, err)
	}
	status, listed := of.call(t, http.MethodGet, "/api/v1/mcp-accounts", nil, admin)
	servers, _ := listed["servers"].([]any)
	if status != http.StatusOK || len(servers) != 1 {
		t.Fatalf("accounts = %d %v", status, listed)
	}
	view := servers[0].(map[string]any)
	shared, _ := view["shared"].(map[string]any)
	if view["name"] != "designs" || view["people"] != float64(1) || view["own"] == nil || shared["connected_by"] != "Owain Lewis" || shared["refreshable"] != true {
		t.Fatalf("view = %v", view)
	}

	// A token about to expire is refreshed before a run gets it, once.
	soon := time.Now().Add(time.Minute)
	stored, err = of.store.MCPOAuthAccount(t.Context(), "designs", me.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored.ExpiresAt = &soon
	if err := of.store.RefreshMCPOAuthAccount(t.Context(), stored); err != nil {
		t.Fatal(err)
	}
	refreshed, err := accounts.tokens(t.Context(), me.ID, []string{"designs"})
	if err != nil || refreshed["designs"] == own["designs"] {
		t.Fatalf("refreshed = %v (was %v), %v", refreshed, own, err)
	}
	if again, err := accounts.tokens(t.Context(), me.ID, []string{"designs"}); err != nil || again["designs"] != refreshed["designs"] {
		t.Fatalf("second ask = %v, %v", again, err)
	}
	if fake.registered != 1 {
		t.Fatalf("Machinist registered %d times, want once", fake.registered)
	}

	// A server that takes only people's own accounts never gives a job the
	// shared one.
	of.withMCPServer("designs", `{"type": "http", "url": "`+fake.URL+`/mcp", "oauth": {"own_only": true}}`)
	if _, err := accounts.tokens(t.Context(), "", []string{"designs"}); err == nil || !strings.Contains(err.Error(), "has no owner") {
		t.Fatalf("own only, no owner: %v", err)
	}
	if got := of.connect(t, fake, "/auth/mcp/designs/start?account=shared", admin); !strings.Contains(got, "mcp_error=") {
		t.Fatalf("connect shared to an own-only server went to %s", got)
	}

	// Disconnecting their own leaves the shared one.
	if status, _ := of.call(t, http.MethodDelete, "/api/v1/mcp-accounts/designs/own", nil, admin); status != http.StatusNoContent {
		t.Fatalf("disconnect own = %d", status)
	}
	if _, err := accounts.tokens(t.Context(), me.ID, []string{"designs"}); err == nil || !strings.Contains(err.Error(), "connect it on My Account") {
		t.Fatalf("own only after disconnecting: %v", err)
	}
	if status, _ := of.call(t, http.MethodDelete, "/api/v1/mcp-accounts/designs/own", nil, admin); status != http.StatusNotFound {
		t.Fatalf("disconnect twice = %d", status)
	}
}

func TestConnectingAnAccountNeedsTheMemberWhoStartedIt(t *testing.T) {
	of, _, admin := newLinkingFixture(t)
	fake := newFakeOAuthMCP(t)
	of.withMCPServer("designs", `{"type": "http", "url": "`+fake.URL+`/mcp", "oauth": {}}`)
	box, err := secretbox.New(testSecretKey)
	if err != nil {
		t.Fatal(err)
	}
	accounts := newMCPAccounts(of.store, box, fake.Client())
	accounts.factory = func() *factory.Factory { return of.server.state().factory }
	of.server.mcp = accounts

	start := httptest.NewRequest(http.MethodGet, "/auth/mcp/designs/start?account=own", nil)
	start.Host = "machinist.example.com"
	start.AddCookie(admin)
	startRec := httptest.NewRecorder()
	of.h.ServeHTTP(startRec, start)
	var handshake *http.Cookie
	for _, cookie := range startRec.Result().Cookies() {
		if cookie.Name == secureOAuthCookie {
			handshake = cookie
		}
	}
	code, state := fake.authorize(t, startRec.Header().Get("Location"))
	// The callback from a browser signed in as nobody connects nothing.
	callback := httptest.NewRequest(http.MethodGet, "/auth/mcp/callback?code="+code+"&state="+url.QueryEscape(state), nil)
	callback.Host = "machinist.example.com"
	callback.AddCookie(handshake)
	rec := httptest.NewRecorder()
	of.h.ServeHTTP(rec, callback)
	if got := rec.Header().Get("Location"); !strings.Contains(got, "mcp_error=") {
		t.Fatalf("callback without the member went to %s", got)
	}
	if _, err := of.store.MCPOAuthAccount(t.Context(), "designs", ""); err == nil {
		t.Fatal("an account was connected")
	}
	// Signed out, starting goes to sign in.
	signedOut := httptest.NewRequest(http.MethodGet, "/auth/mcp/designs/start?account=own", nil)
	signedOut.Host = "machinist.example.com"
	rec = httptest.NewRecorder()
	of.h.ServeHTTP(rec, signedOut)
	if rec.Header().Get("Location") != "/#/sign-in" {
		t.Fatalf("signed out went to %s", rec.Header().Get("Location"))
	}
}
