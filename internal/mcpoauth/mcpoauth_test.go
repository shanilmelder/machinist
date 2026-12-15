package mcpoauth

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// authServer is an MCP server and its authorization server, as the MCP
// authorization spec has them, for one sign-in.
type authServer struct {
	*httptest.Server
	mu         sync.Mutex
	challenges map[string]string
	refreshed  int
}

func newAuthServer(t *testing.T) *authServer {
	t.Helper()
	server := &authServer{challenges: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="mcp", resource_metadata="%s/.well-known/oauth-protected-resource/mcp", scope="files:read profile"`, server.URL))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, map[string]any{"resource": server.URL + "/mcp", "authorization_servers": []string{server.URL + "/tenant"}})
	})
	mux.HandleFunc("GET /.well-known/oauth-authorization-server/tenant", func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, map[string]any{
			"issuer":                           server.URL + "/tenant",
			"authorization_endpoint":           server.URL + "/tenant/authorize?prompt=consent",
			"token_endpoint":                   server.URL + "/tenant/token",
			"registration_endpoint":            server.URL + "/tenant/register",
			"code_challenge_methods_supported": []string{"S256"},
		})
	})
	mux.HandleFunc("POST /tenant/register", func(w http.ResponseWriter, r *http.Request) {
		var registration struct {
			RedirectURIs []string `json:"redirect_uris"`
			AuthMethod   string   `json:"token_endpoint_auth_method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&registration); err != nil || len(registration.RedirectURIs) != 1 || registration.AuthMethod != "none" {
			http.Error(w, "bad registration", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		writeTestJSON(w, map[string]any{"client_id": "client-1"})
	})
	mux.HandleFunc("POST /tenant/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		if r.PostForm.Get("resource") != server.URL+"/mcp" || r.PostForm.Get("client_id") != "client-1" {
			w.WriteHeader(http.StatusBadRequest)
			writeTestJSON(w, map[string]string{"error": "invalid_request", "error_description": "wrong resource or client"})
			return
		}
		server.mu.Lock()
		defer server.mu.Unlock()
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			if Challenge(r.PostForm.Get("code_verifier")) != server.challenges[r.PostForm.Get("code")] {
				w.WriteHeader(http.StatusBadRequest)
				writeTestJSON(w, map[string]string{"error": "invalid_grant"})
				return
			}
			writeTestJSON(w, map[string]any{"access_token": "access-1", "token_type": "Bearer", "refresh_token": "refresh-1", "expires_in": "3600", "scope": "files:read"})
		case "refresh_token":
			if r.PostForm.Get("refresh_token") != "refresh-1" {
				w.WriteHeader(http.StatusBadRequest)
				writeTestJSON(w, map[string]string{"error": "invalid_grant", "error_description": "revoked"})
				return
			}
			server.refreshed++
			writeTestJSON(w, map[string]any{"access_token": fmt.Sprintf("access-%d", server.refreshed+1), "token_type": "bearer", "expires_in": 60})
		}
	})
	server.Server = httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

// authorize is the authorization server's side of the browser's visit: it
// hands out a code bound to the request's PKCE challenge.
func (s *authServer) authorize(t *testing.T, authorizeURL string) string {
	t.Helper()
	parsed, err := url.Parse(authorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	if query.Get("code_challenge_method") != "S256" || query.Get("resource") != s.URL+"/mcp" || query.Get("prompt") != "consent" {
		t.Fatalf("authorize URL = %s", authorizeURL)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	code := fmt.Sprintf("code-%d", len(s.challenges)+1)
	s.challenges[code] = query.Get("code_challenge")
	return code
}

func writeTestJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func TestMachinistSignsInToAnMCPServerAsTheSpecDescribes(t *testing.T) {
	server := newAuthServer(t)
	client := server.Client()
	metadata, err := Discover(t.Context(), client, server.URL+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if metadata.Issuer != server.URL+"/tenant" || metadata.TokenEndpoint != server.URL+"/tenant/token" || strings.Join(metadata.Scopes, " ") != "files:read profile" {
		t.Fatalf("metadata = %+v", metadata)
	}
	registered, err := Register(t.Context(), client, metadata, "Machinist", "https://machinist.example/auth/mcp/callback")
	if err != nil {
		t.Fatal(err)
	}
	if registered.ID != "client-1" || registered.AuthMethod != "none" {
		t.Fatalf("client = %+v", registered)
	}
	authorize, err := AuthorizeURL(metadata, registered, "https://machinist.example/auth/mcp/callback", "state-1", "verifier-1", "files:read")
	if err != nil {
		t.Fatal(err)
	}
	code := server.authorize(t, authorize)
	if _, err := Exchange(t.Context(), client, metadata, registered, code, "another-verifier", "https://machinist.example/auth/mcp/callback"); !NeedsSignIn(err) {
		t.Fatalf("exchange with the wrong verifier: %v", err)
	}
	token, err := Exchange(t.Context(), client, metadata, registered, code, "verifier-1", "https://machinist.example/auth/mcp/callback")
	if err != nil {
		t.Fatal(err)
	}
	if token.AccessToken != "access-1" || token.RefreshToken != "refresh-1" || time.Until(token.ExpiresAt) < 59*time.Minute {
		t.Fatalf("token = %+v", token)
	}
	refreshed, err := Refresh(t.Context(), client, metadata, registered, token.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.AccessToken != "access-2" || refreshed.RefreshToken != "refresh-1" {
		t.Fatalf("refreshed = %+v", refreshed)
	}
	if _, err := Refresh(t.Context(), client, metadata, registered, "stolen"); !NeedsSignIn(err) || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("refresh with a revoked token: %v", err)
	}
}

func TestAServerFromBeforeResourceMetadataIsItsOwnAuthorizationServer(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	metadata, err := Discover(t.Context(), server.Client(), server.URL+"/v1/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if metadata.AuthorizationEndpoint != server.URL+"/authorize" || metadata.TokenEndpoint != server.URL+"/token" || metadata.RegistrationEndpoint != server.URL+"/register" || metadata.Resource != server.URL+"/v1/mcp" {
		t.Fatalf("metadata = %+v", metadata)
	}
}

func TestAnAuthorizationServerWithoutS256IsRefused(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/oauth-authorization-server" {
			writeTestJSON(w, map[string]any{"authorization_endpoint": server.URL + "/a", "token_endpoint": server.URL + "/t", "code_challenge_methods_supported": []string{"plain"}})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	if _, err := Discover(t.Context(), server.Client(), server.URL+"/mcp"); err == nil || !strings.Contains(err.Error(), "S256") {
		t.Fatalf("err = %v", err)
	}
}

func TestOAuthAddressesMustBeHTTPSOffThisMachine(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://mcp.figma.com/mcp": true,
		"http://127.0.0.1:8080/mcp": true,
		"http://localhost/mcp":      true,
		"http://mcp.example.com":    false,
		"ftp://mcp.example.com":     false,
	} {
		if err := checkEndpoint(address, true); (err == nil) != ok {
			t.Errorf("checkEndpoint(%s) = %v", address, err)
		}
	}
	// A server elsewhere cannot send Machinist to plain http on this machine.
	if err := checkEndpoint("http://127.0.0.1:9000/token", false); err == nil {
		t.Fatal("a remote server's metadata reached this machine over plain http")
	}
	if _, err := Discover(t.Context(), http.DefaultClient, "http://mcp.example.com/mcp"); err == nil {
		t.Fatal("Discover took a plain http server off this machine")
	}
}

func TestBearerChallengeParameters(t *testing.T) {
	params := bearerParams(`Bearer realm="a, b", error="invalid_token", resource_metadata="https://x/.well-known/oauth-protected-resource", scope=read`)
	if params["realm"] != "a, b" || params["resource_metadata"] != "https://x/.well-known/oauth-protected-resource" || params["scope"] != "read" || params["error"] != "invalid_token" {
		t.Fatalf("params = %v", params)
	}
	if bearerParams(`Basic realm="x"`) != nil {
		t.Fatal("a Basic challenge read as Bearer")
	}
}
