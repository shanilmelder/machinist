package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/harness"
	"github.com/owainlewis/machinist/internal/mcpoauth"
	"github.com/owainlewis/machinist/internal/secretbox"
	"github.com/owainlewis/machinist/internal/tickets"
)

// mcpRefreshMargin is how long an access token must still last for a run to
// be given it as it is. One closer to expiring is refreshed first, so a step
// that starts with it has this long before it expires.
const mcpRefreshMargin = 10 * time.Minute

// mcpAccounts keeps the accounts people connect to MCP servers that sign in
// with OAuth, and gives runs fresh access tokens from them.
type mcpAccounts struct {
	store   *tickets.Store
	secrets *secretbox.Box
	client  *http.Client
	// factory is the factory the servers are read from.
	factory func() *factory.Factory
	now     func() time.Time

	mu sync.Mutex
	// refreshing holds one lock for each account, so two runs never spend
	// the same refresh token, which a server may accept only once.
	refreshing map[string]*sync.Mutex
}

// newMCPAccounts is nil without a secret key, which seals every token.
func newMCPAccounts(store *tickets.Store, secrets *secretbox.Box, client *http.Client) *mcpAccounts {
	if store == nil || secrets == nil {
		return nil
	}
	return &mcpAccounts{store: store, secrets: secrets, client: client, now: time.Now, refreshing: map[string]*sync.Mutex{}}
}

// errMCPNotOAuth is a server that is not in the factory, or does not sign in
// with OAuth.
var errMCPNotOAuth = errors.New("no MCP server by that name signs in with OAuth")

// server is the factory's MCP server with a name, if it signs in with OAuth.
func (m *mcpAccounts) server(name string) (harness.MCPServer, error) {
	current := m.factory()
	if current == nil {
		return harness.MCPServer{}, errMCPNotOAuth
	}
	body, ok := current.Files[harness.MCPPath(name)]
	if !ok {
		return harness.MCPServer{}, errMCPNotOAuth
	}
	server, err := harness.ParseMCPServer(body)
	if err != nil || !server.UsesOAuth() {
		return harness.MCPServer{}, errMCPNotOAuth
	}
	return server, nil
}

// oauthServers are the factory's MCP servers that sign in with OAuth, by name.
func (m *mcpAccounts) oauthServers() map[string]harness.MCPServer {
	servers := map[string]harness.MCPServer{}
	current := m.factory()
	if current == nil {
		return servers
	}
	for path, body := range current.Files {
		name, ok := mcpServerName(path)
		if !ok {
			continue
		}
		if server, err := harness.ParseMCPServer(body); err == nil && server.UsesOAuth() {
			servers[name] = server
		}
	}
	return servers
}

// clientKey is what a registered client was made for. A server at another
// address, with another client_id, or a Machinist at another address needs
// another client.
func clientKey(server harness.MCPServer, redirectURI string) string {
	return strings.Join([]string{server.URL, server.OAuth.ClientID, redirectURI}, "\n")
}

// signInClient returns how to sign in to a server and Machinist's client
// there: the one registered before, when the server is as it was, or else one
// found and registered now.
func (m *mcpAccounts) signInClient(ctx context.Context, name string, server harness.MCPServer, redirectURI string) (mcpoauth.Metadata, mcpoauth.Client, string, error) {
	key := clientKey(server, redirectURI)
	if stored, err := m.store.MCPOAuthClient(ctx, name); err == nil && stored.Key == key {
		metadata, client, err := m.openClient(name, stored)
		if err == nil {
			return metadata, client, key, nil
		}
	} else if err != nil && !errors.Is(err, tickets.ErrNotFound) {
		return mcpoauth.Metadata{}, mcpoauth.Client{}, "", err
	}
	metadata, err := mcpoauth.Discover(ctx, m.client, server.URL)
	if err != nil {
		return mcpoauth.Metadata{}, mcpoauth.Client{}, "", fmt.Errorf("find how to sign in to %s: %w", server.URL, err)
	}
	client := mcpoauth.Client{ID: server.OAuth.ClientID, AuthMethod: "none"}
	if client.ID == "" {
		if client, err = mcpoauth.Register(ctx, m.client, metadata, "Machinist", redirectURI); err != nil {
			return mcpoauth.Metadata{}, mcpoauth.Client{}, "", err
		}
	}
	metadataJSON, err := json.Marshal(metadata)
	if err != nil {
		return mcpoauth.Metadata{}, mcpoauth.Client{}, "", err
	}
	clientJSON, err := json.Marshal(client)
	if err != nil {
		return mcpoauth.Metadata{}, mcpoauth.Client{}, "", err
	}
	sealed, err := m.secrets.Seal(string(clientJSON), mcpClientPlace(name))
	if err != nil {
		return mcpoauth.Metadata{}, mcpoauth.Client{}, "", err
	}
	if err := m.store.SaveMCPOAuthClient(ctx, tickets.MCPOAuthClient{Server: name, Key: key, Metadata: string(metadataJSON), Client: sealed}); err != nil {
		return mcpoauth.Metadata{}, mcpoauth.Client{}, "", err
	}
	return metadata, client, key, nil
}

// storedClient is the client registered for a server, if it is the one an
// account's tokens were got with.
func (m *mcpAccounts) storedClient(ctx context.Context, name, key string) (mcpoauth.Metadata, mcpoauth.Client, error) {
	stored, err := m.store.MCPOAuthClient(ctx, name)
	if err != nil {
		return mcpoauth.Metadata{}, mcpoauth.Client{}, err
	}
	if stored.Key != key {
		return mcpoauth.Metadata{}, mcpoauth.Client{}, tickets.ErrNotFound
	}
	return m.openClient(name, stored)
}

func (m *mcpAccounts) openClient(name string, stored tickets.MCPOAuthClient) (mcpoauth.Metadata, mcpoauth.Client, error) {
	var metadata mcpoauth.Metadata
	if err := json.Unmarshal([]byte(stored.Metadata), &metadata); err != nil {
		return mcpoauth.Metadata{}, mcpoauth.Client{}, err
	}
	opened, err := m.secrets.Open(stored.Client, mcpClientPlace(name))
	if err != nil {
		return mcpoauth.Metadata{}, mcpoauth.Client{}, err
	}
	var client mcpoauth.Client
	if err := json.Unmarshal([]byte(opened), &client); err != nil {
		return mcpoauth.Metadata{}, mcpoauth.Client{}, err
	}
	return metadata, client, nil
}

// connect keeps the tokens a sign-in gave: the shared account's when userID
// is empty, else the member's own.
func (m *mcpAccounts) connect(ctx context.Context, name, userID, connectedBy, key string, token mcpoauth.Token) error {
	account := tickets.MCPOAuthAccount{Server: name, UserID: userID, ClientKey: key, Scope: token.Scope, ConnectedBy: connectedBy}
	if err := m.seal(&account, token); err != nil {
		return err
	}
	return m.store.SaveMCPOAuthAccount(ctx, account)
}

func (m *mcpAccounts) seal(account *tickets.MCPOAuthAccount, token mcpoauth.Token) error {
	var err error
	if account.AccessToken, err = m.secrets.Seal(token.AccessToken, mcpTokenPlace(account.Server, account.UserID, "access")); err != nil {
		return err
	}
	account.RefreshToken = ""
	if token.RefreshToken != "" {
		if account.RefreshToken, err = m.secrets.Seal(token.RefreshToken, mcpTokenPlace(account.Server, account.UserID, "refresh")); err != nil {
			return err
		}
	}
	account.ExpiresAt = nil
	if !token.ExpiresAt.IsZero() {
		expires := token.ExpiresAt
		account.ExpiresAt = &expires
	}
	if token.Scope != "" {
		account.Scope = token.Scope
	}
	return nil
}

// tokens gives a job owned by owner an access token for each of servers. See
// engine.MCPTokenSource.
func (m *mcpAccounts) tokens(ctx context.Context, owner string, servers []string) (map[string]string, error) {
	tokens := make(map[string]string, len(servers))
	for _, name := range servers {
		server, err := m.server(name)
		if err != nil {
			return nil, fmt.Errorf("MCP server %s: %w", name, err)
		}
		account, err := m.accountFor(ctx, name, server, owner)
		if err != nil {
			return nil, err
		}
		if tokens[name], err = m.fresh(ctx, name, account); err != nil {
			return nil, err
		}
	}
	return tokens, nil
}

// accountFor is the account a job owned by owner signs in to a server with:
// the owner's own, else the shared one unless the server takes only people's
// own.
func (m *mcpAccounts) accountFor(ctx context.Context, name string, server harness.MCPServer, owner string) (tickets.MCPOAuthAccount, error) {
	if owner != "" {
		account, err := m.store.MCPOAuthAccount(ctx, name, owner)
		if err == nil {
			return account, nil
		}
		if !errors.Is(err, tickets.ErrNotFound) {
			return tickets.MCPOAuthAccount{}, err
		}
	}
	if server.OAuth.OwnOnly {
		if owner == "" {
			return tickets.MCPOAuthAccount{}, fmt.Errorf("MCP server %s takes only people's own accounts, and this job has no owner", name)
		}
		return tickets.MCPOAuthAccount{}, fmt.Errorf("MCP server %s takes only people's own accounts, and the job's owner has not connected one; they connect it on My Account", name)
	}
	account, err := m.store.MCPOAuthAccount(ctx, name, "")
	if errors.Is(err, tickets.ErrNotFound) {
		return tickets.MCPOAuthAccount{}, fmt.Errorf("no account is connected to MCP server %s; an admin connects one in Settings → Pipelines and agents → MCP servers, or the job's owner connects their own on My Account", name)
	}
	return account, err
}

// fresh is an account's access token, refreshed first when it is about to
// expire.
func (m *mcpAccounts) fresh(ctx context.Context, name string, account tickets.MCPOAuthAccount) (string, error) {
	whose := "the shared account"
	if account.UserID != "" {
		whose = "the job owner's account"
	}
	if m.lasts(account) {
		return m.secrets.Open(account.AccessToken, mcpTokenPlace(name, account.UserID, "access"))
	}
	lock := m.lockFor(name, account.UserID)
	lock.Lock()
	defer lock.Unlock()
	// Another run may have refreshed it while this one waited.
	account, err := m.store.MCPOAuthAccount(ctx, name, account.UserID)
	if err != nil {
		return "", err
	}
	if m.lasts(account) {
		return m.secrets.Open(account.AccessToken, mcpTokenPlace(name, account.UserID, "access"))
	}
	expired := account.ExpiresAt != nil && !account.ExpiresAt.After(m.now())
	if account.RefreshToken == "" {
		if expired {
			return "", fmt.Errorf("%s on MCP server %s has expired and cannot be refreshed; connect it again", whose, name)
		}
		return m.secrets.Open(account.AccessToken, mcpTokenPlace(name, account.UserID, "access"))
	}
	metadata, client, err := m.storedClient(ctx, name, account.ClientKey)
	if err != nil {
		return "", fmt.Errorf("%s on MCP server %s was connected before the server changed; connect it again", whose, name)
	}
	refreshToken, err := m.secrets.Open(account.RefreshToken, mcpTokenPlace(name, account.UserID, "refresh"))
	if err != nil {
		return "", err
	}
	token, err := mcpoauth.Refresh(ctx, m.client, metadata, client, refreshToken)
	if err != nil {
		if mcpoauth.NeedsSignIn(err) {
			return "", fmt.Errorf("MCP server %s no longer accepts %s (%v); connect it again", name, whose, err)
		}
		if !expired {
			// The token it has still works for now.
			return m.secrets.Open(account.AccessToken, mcpTokenPlace(name, account.UserID, "access"))
		}
		return "", fmt.Errorf("refresh %s on MCP server %s: %w", whose, name, err)
	}
	if err := m.seal(&account, token); err != nil {
		return "", err
	}
	if err := m.store.RefreshMCPOAuthAccount(ctx, account); err != nil {
		return "", err
	}
	return token.AccessToken, nil
}

// lasts reports whether an account's access token lasts long enough to use
// as it is.
func (m *mcpAccounts) lasts(account tickets.MCPOAuthAccount) bool {
	return account.ExpiresAt == nil || account.ExpiresAt.After(m.now().Add(mcpRefreshMargin))
}

func (m *mcpAccounts) lockFor(name, userID string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := name + "\x00" + userID
	lock, ok := m.refreshing[key]
	if !ok {
		lock = &sync.Mutex{}
		m.refreshing[key] = lock
	}
	return lock
}

// mcpClientPlace and mcpTokenPlace are where a server's client and an
// account's tokens are kept, which each sealed value is bound to.
func mcpClientPlace(name string) string { return "mcp/" + name + "/client" }

func mcpTokenPlace(name, userID, kind string) string {
	if userID == "" {
		userID = tickets.MCPAccountShared
	}
	return "mcp/" + name + "/" + userID + "/" + kind
}
