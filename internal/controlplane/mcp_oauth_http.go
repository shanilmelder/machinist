package controlplane

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/harness"
	"github.com/owainlewis/machinist/internal/mcpoauth"
	"github.com/owainlewis/machinist/internal/mcptools"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/tickets"
)

const (
	// mcpSignInTimeout bounds finding a server's authorization server,
	// registering with it, and trading a code for a token.
	mcpSignInTimeout = 30 * time.Second
	// controlPlaneLister is who lists the tools of a server that signs in
	// with OAuth: the control plane, which alone holds its tokens.
	controlPlaneLister = "Machinist"
)

func (s *Server) mcpCallbackURL(cfg config.Config) string {
	return strings.TrimRight(cfg.Server.PublicURL, "/") + "/auth/mcp/callback"
}

// mcpReturnPage is where the browser goes back to once it has connected an
// account: My Account for one's own, the MCP servers for the shared one.
func mcpReturnPage(account string) string {
	if account == tickets.MCPAccountShared {
		return "/#/settings/pipelines"
	}
	return "/#/settings/account"
}

// isAdmin reports whether a signed-in member may change what everyone uses.
func isAdmin(p Principal) bool {
	return tickets.AllowsScope(tickets.RoleOperator, tickets.RoleToScope(p.Role), tickets.ScopeAll)
}

// mcpOAuthStart sends the browser to an MCP server's authorization server to
// connect an account: ?account=own for the signed-in member's own, or
// ?account=shared, for an admin, for the one every job uses by default.
func (s *Server) mcpOAuthStart(w http.ResponseWriter, r *http.Request) {
	cfg := s.state().config
	if !s.authLimiter.Allow(clientIP(r, cfg.Server.TrustedProxyHops)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, errors.New("too many attempts; try again shortly"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	name := r.PathValue("name")
	account := r.URL.Query().Get("account")
	if account != tickets.MCPAccountShared && account != tickets.MCPAccountOwn {
		writeError(w, http.StatusBadRequest, errors.New("account must be shared or own"))
		return
	}
	back := mcpReturnPage(account)
	p, _, err := s.authenticateRequest(r)
	if err != nil || p.UserID == "" {
		http.Redirect(w, r, "/#/sign-in", http.StatusFound)
		return
	}
	if needed, err := s.twoFactorSetupNeeded(r.Context(), p); err != nil || needed {
		http.Redirect(w, r, "/#/settings/account", http.StatusFound)
		return
	}
	fail := func(message string) {
		s.audit(r, "mcp_server.connect_denied", p.UserID, "", name, "denied", slog.String("account", account), slog.String("reason", message))
		http.Redirect(w, r, mcpOutcome(back, name, message), http.StatusFound)
	}
	if account == tickets.MCPAccountShared && !isAdmin(p) {
		fail("Only an admin connects the account every job shares.")
		return
	}
	if s.mcp == nil {
		fail("Connecting accounts is off: an admin sets " + config.SecretKeyEnv + " on the control plane.")
		return
	}
	server, err := s.mcp.server(name)
	if err != nil {
		fail(fmt.Sprintf("There is no MCP server %s that signs in with OAuth.", name))
		return
	}
	if account == tickets.MCPAccountShared && server.OAuth.OwnOnly {
		fail(fmt.Sprintf("%s takes only people's own accounts; each person connects theirs on My Account.", name))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), mcpSignInTimeout)
	defer cancel()
	metadata, client, _, err := s.mcp.signInClient(ctx, name, server, s.mcpCallbackURL(cfg))
	if err != nil {
		fail(asSentence(err.Error()))
		return
	}
	state, verifier, _, err := oauthSecrets()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	cookieSecret, err := s.store.BeginOAuth(r.Context(), tickets.OAuthTransaction{
		Provider:     tickets.ProviderMCP,
		State:        state,
		PKCEVerifier: verifier,
		ReturnTo:     back,
		LinkUserID:   p.UserID,
		MCPServer:    name,
		MCPAccount:   account,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	scope := server.OAuth.Scope
	if scope == "" {
		scope = strings.Join(metadata.Scopes, " ")
	}
	authorize, err := mcpoauth.AuthorizeURL(metadata, client, s.mcpCallbackURL(cfg), state, verifier, scope)
	if err != nil {
		fail(asSentence(err.Error()))
		return
	}
	s.setOAuthCookie(w, r, cookieSecret, tickets.OAuthTransactionTTL)
	http.Redirect(w, r, authorize, http.StatusFound)
}

// mcpOAuthCallback finishes connecting an account: it trades the code the
// authorization server sent the browser back with for tokens, and keeps them
// sealed.
func (s *Server) mcpOAuthCallback(w http.ResponseWriter, r *http.Request) {
	cfg := s.state().config
	if !s.authLimiter.Allow(clientIP(r, cfg.Server.TrustedProxyHops)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, errors.New("too many attempts; try again shortly"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	cookieSecret, hasCookie := readOAuthCookie(cfg, r)
	s.setOAuthCookie(w, r, "", -time.Second)
	var tx tickets.OAuthTransaction
	var err error
	if hasCookie {
		tx, err = s.store.ConsumeOAuthTransaction(r.Context(), cookieSecret)
	}
	if !hasCookie || err != nil || tx.Provider != tickets.ProviderMCP || tx.State == "" || tx.PKCEVerifier == "" || tx.MCPServer == "" {
		http.Redirect(w, r, mcpOutcome(mcpReturnPage(tickets.MCPAccountOwn), "", "That sign-in expired or was already used; connect again."), http.StatusFound)
		return
	}
	name, back := tx.MCPServer, mcpReturnPage(tx.MCPAccount)
	fail := func(message string) {
		s.audit(r, "mcp_server.connect_denied", tx.LinkUserID, "", name, "denied", slog.String("account", tx.MCPAccount), slog.String("reason", message))
		http.Redirect(w, r, mcpOutcome(back, name, message), http.StatusFound)
	}
	if !s.linkedBy(r, tx.LinkUserID) {
		fail("Sign in as the member who started connecting, then connect again.")
		return
	}
	query := r.URL.Query()
	if problem := query.Get("error"); problem != "" {
		message := fmt.Sprintf("%s did not connect: %s", name, problem)
		if description := query.Get("error_description"); description != "" {
			message += " (" + description + ")"
		}
		fail(asSentence(message))
		return
	}
	if subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(tx.State)) != 1 || query.Get("code") == "" {
		fail("That sign-in did not come back as it was sent; connect again.")
		return
	}
	if s.mcp == nil {
		fail("Connecting accounts is off: an admin sets " + config.SecretKeyEnv + " on the control plane.")
		return
	}
	server, err := s.mcp.server(name)
	if err != nil {
		fail(fmt.Sprintf("There is no MCP server %s that signs in with OAuth.", name))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), mcpSignInTimeout)
	defer cancel()
	redirect := s.mcpCallbackURL(cfg)
	metadata, client, key, err := s.mcp.signInClient(ctx, name, server, redirect)
	if err != nil {
		fail(asSentence(err.Error()))
		return
	}
	token, err := mcpoauth.Exchange(ctx, s.oauthHTTPClient, metadata, client, query.Get("code"), tx.PKCEVerifier, redirect)
	if err != nil {
		fail(asSentence(fmt.Sprintf("%s did not give Machinist a token: %v", name, err)))
		return
	}
	userID := ""
	if tx.MCPAccount == tickets.MCPAccountOwn {
		userID = tx.LinkUserID
	}
	if err := s.mcp.connect(ctx, name, userID, tx.LinkUserID, key, token); err != nil {
		fail(asSentence(err.Error()))
		return
	}
	s.audit(r, "mcp_server.connected", tx.LinkUserID, "", name, "succeeded", slog.String("account", tx.MCPAccount))
	// With an account connected, the server's tools can be listed.
	if body, ok := s.mcpServerBody(name); ok {
		if err := s.store.RequestMCPDiscovery(r.Context(), name, body); err == nil {
			go s.listOAuthServerTools(name, body, userID)
		}
	}
	http.Redirect(w, r, back+"?"+url.Values{"mcp_connected": {name}}.Encode(), http.StatusFound)
}

// asSentence makes an error's text a sentence to show a person: a capital
// first and a full stop last.
func asSentence(text string) string {
	text = strings.TrimSpace(text)
	if first, size := utf8.DecodeRuneInString(text); size > 0 {
		text = string(unicode.ToUpper(first)) + text[size:]
	}
	if !strings.HasSuffix(text, ".") && !strings.HasSuffix(text, ")") {
		text += "."
	}
	return text
}

// mcpOutcome is a page to go back to that says why connecting failed.
func mcpOutcome(back, name, message string) string {
	values := url.Values{"mcp_error": {message}}
	if name != "" {
		values.Set("server", name)
	}
	return back + "?" + values.Encode()
}

func (s *Server) mcpServerBody(name string) (string, bool) {
	current := s.state().factory
	if current == nil {
		return "", false
	}
	body, ok := current.Files[harness.MCPPath(name)]
	return body, ok
}

// mcpAccountView is one account connected to an MCP server.
type mcpAccountView struct {
	ConnectedBy string     `json:"connected_by,omitempty"`
	ConnectedAt time.Time  `json:"connected_at"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	// Refreshable says Machinist can renew its access token. One that cannot
	// must be connected again once it expires.
	Refreshable bool `json:"refreshable"`
	// Stale says the server changed since, so it must be connected again.
	Stale bool `json:"stale,omitempty"`
}

// mcpServerAccountsView is what the web app shows of the accounts connected
// to one MCP server that signs in with OAuth.
type mcpServerAccountsView struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	OwnOnly bool   `json:"own_only"`
	// Shared is the account every job uses by default, and Own the
	// signed-in member's own; each is null when none is connected.
	Shared *mcpAccountView `json:"shared"`
	Own    *mcpAccountView `json:"own"`
	// People is how many members connected their own.
	People int `json:"people"`
}

// listMCPAccounts says, for each MCP server that signs in with OAuth, which
// accounts are connected.
func (s *Server) listMCPAccounts(w http.ResponseWriter, r *http.Request, _ string) {
	p, _ := principalFromRequest(r)
	response := struct {
		Available bool                    `json:"available"`
		Reason    string                  `json:"reason,omitempty"`
		Admin     bool                    `json:"admin"`
		Servers   []mcpServerAccountsView `json:"servers"`
	}{Available: s.mcp != nil, Admin: p.Kind == "token" || isAdmin(p), Servers: []mcpServerAccountsView{}}
	w.Header().Set("Cache-Control", "no-store")
	if s.mcp == nil {
		response.Reason = "An admin turns this on by setting " + config.SecretKeyEnv + " on the control plane."
		writeJSON(w, http.StatusOK, response)
		return
	}
	accounts, err := s.store.MCPOAuthAccounts(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	redirect := s.mcpCallbackURL(s.state().config)
	names := map[string]string{}
	servers := s.mcp.oauthServers()
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		server := servers[name]
		key := clientKey(server, redirect)
		view := mcpServerAccountsView{Name: name, URL: server.URL, OwnOnly: server.OAuth.OwnOnly}
		for _, account := range accounts {
			if account.Server != name {
				continue
			}
			connected := &mcpAccountView{ConnectedAt: account.CreatedAt, ExpiresAt: account.ExpiresAt, Refreshable: account.RefreshToken != "", Stale: account.ClientKey != key}
			switch {
			case account.UserID == "":
				connected.ConnectedBy = s.memberName(r.Context(), account.ConnectedBy, names)
				view.Shared = connected
			default:
				view.People++
				if account.UserID == p.UserID {
					view.Own = connected
				}
			}
		}
		response.Servers = append(response.Servers, view)
	}
	writeJSON(w, http.StatusOK, response)
}

// memberName is how the web app names a member, looked up once per request.
func (s *Server) memberName(ctx context.Context, userID string, names map[string]string) string {
	if userID == "" {
		return ""
	}
	if name, ok := names[userID]; ok {
		return name
	}
	name := ""
	if user, err := s.store.FindUserByIDOrLogin(ctx, userID); err == nil {
		name = user.Name
		if name == "" && user.GitHubLogin != "" {
			name = "@" + user.GitHubLogin
		}
		if name == "" {
			name = user.Email
		}
	}
	names[userID] = name
	return name
}

// disconnectMCPAccount disconnects the shared account from a server, for an
// admin, or the member's own.
func (s *Server) disconnectMCPAccount(w http.ResponseWriter, r *http.Request, tokenName string) {
	p, _ := principalFromRequest(r)
	name, account := r.PathValue("name"), r.PathValue("account")
	userID := ""
	switch account {
	case tickets.MCPAccountShared:
		if p.Kind != "token" && !isAdmin(p) {
			writeError(w, http.StatusForbidden, errors.New("only an admin disconnects the account every job shares"))
			return
		}
	case tickets.MCPAccountOwn:
		if p.UserID == "" {
			writeError(w, http.StatusForbidden, errors.New("own accounts belong to members who sign in"))
			return
		}
		userID = p.UserID
	default:
		writeError(w, http.StatusNotFound, errors.New("account must be shared or own"))
		return
	}
	err := s.store.DeleteMCPOAuthAccount(r.Context(), name, userID)
	if errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusNotFound, fmt.Errorf("no %s account is connected to %s", account, name))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "mcp_server.disconnected", actorID, actorName, name, "succeeded", slog.String("account", account))
	w.WriteHeader(http.StatusNoContent)
}

// runMCPTokens gives a runner new MCP access tokens for one of its own active
// runs.
func (s *Server) runMCPTokens(w http.ResponseWriter, r *http.Request, tokenName string) {
	if !s.ownsRun(w, r, tokenName) {
		return
	}
	var request protocol.MCPTokens
	if !decodeJSON(w, r, maxRequestBytes, &request) {
		return
	}
	tokens, err := s.engine.RunMCPTokens(r.Context(), r.PathValue("id"), request.Servers)
	if err != nil {
		writeRunError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, protocol.MCPTokens{Tokens: tokens})
}

// listOAuthServerTools lists the tools of a server that signs in with OAuth,
// here on the control plane, which alone holds its tokens: with userID's own
// account when they connected one, else the shared one.
func (s *Server) listOAuthServerTools(name, body, userID string) {
	ctx, cancel := context.WithTimeout(context.Background(), discoveryTimeout)
	defer cancel()
	claimed, err := s.store.ClaimMCPDiscovery(ctx, controlPlaneLister, s.now().Add(-discoveryTimeout), func(server, requested string) bool {
		return server == name && requested == body
	})
	if err != nil || claimed == nil {
		return
	}
	result := protocol.MCPDiscoveryResult{Server: name, Body: body}
	tools, err := s.listToolsSignedIn(ctx, name, body, userID)
	if err != nil {
		result.Error = err.Error()
	} else {
		result.Tools = tools
	}
	if err := s.store.FinishMCPDiscovery(context.WithoutCancel(ctx), controlPlaneLister, result); err != nil && s.log != nil {
		fmt.Fprintf(s.log, "machinist: record the tools of MCP server %s: %v\n", name, err)
	}
}

func (s *Server) listToolsSignedIn(ctx context.Context, name, body, userID string) ([]protocol.MCPTool, error) {
	if s.mcp == nil {
		return nil, errors.New("connecting accounts is off: set " + config.SecretKeyEnv + " on the control plane")
	}
	server, err := harness.ParseMCPServer(body)
	if err != nil {
		return nil, err
	}
	account, err := s.store.MCPOAuthAccount(ctx, name, userID)
	if userID != "" && errors.Is(err, tickets.ErrNotFound) {
		account, err = s.store.MCPOAuthAccount(ctx, name, "")
	}
	if errors.Is(err, tickets.ErrNotFound) {
		return nil, errors.New("connect an account to the server to list its tools")
	}
	if err != nil {
		return nil, err
	}
	token, err := s.mcp.fresh(ctx, name, account)
	if err != nil {
		return nil, err
	}
	// Headers that name a runner's variable cannot be filled in here.
	if variables := server.Variables(); len(variables) > 0 {
		return nil, fmt.Errorf("the server names %s, which only runners have, so Machinist cannot list its tools", strings.Join(variables, ", "))
	}
	transport, err := mcptools.RemoteTransport(server.SignedIn(token))
	if err != nil {
		return nil, err
	}
	return mcptools.List(ctx, transport)
}
