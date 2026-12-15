package tickets

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Whose account a handshake connects to an MCP server.
const (
	// MCPAccountShared is the account every job uses when its owner has
	// none of their own on the server.
	MCPAccountShared = "shared"
	// MCPAccountOwn is the signed-in member's own account.
	MCPAccountOwn = "own"
)

// ProviderMCP is the sign-in handshake that connects an account to an MCP
// server.
const ProviderMCP = "mcp"

// MCPOAuthClient is Machinist as an MCP server's authorization server knows
// it. Key says what it was made for, the server's address and any client_id
// its file names, so a changed server is registered again.
type MCPOAuthClient struct {
	Server string
	Key    string
	// Metadata is the server's sign-in addresses, as JSON.
	Metadata string
	// Client is the registered client, as sealed JSON: it may hold a secret.
	Client    string
	CreatedAt time.Time
}

// MCPOAuthAccount is an account connected to an MCP server: the shared one,
// whose UserID is empty, or a member's own. Its tokens are sealed.
type MCPOAuthAccount struct {
	Server string
	UserID string
	// ClientKey is the Key of the client that got the tokens, which alone
	// can refresh them.
	ClientKey    string
	AccessToken  string
	RefreshToken string
	// ExpiresAt is nil when the server did not say.
	ExpiresAt *time.Time
	Scope     string
	// ConnectedBy is the member who connected the account.
	ConnectedBy string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// MCPOAuthClient returns the client registered for a server, or ErrNotFound.
func (s *Store) MCPOAuthClient(ctx context.Context, server string) (MCPOAuthClient, error) {
	var client MCPOAuthClient
	var created string
	err := s.q().QueryRowContext(ctx, `SELECT server,client_key,metadata,client,created_at FROM mcp_oauth_clients WHERE server=?`, server).
		Scan(&client.Server, &client.Key, &client.Metadata, &client.Client, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return MCPOAuthClient{}, ErrNotFound
	}
	if err != nil {
		return MCPOAuthClient{}, err
	}
	client.CreatedAt = *parseTime(sql.NullString{String: created, Valid: true})
	return client, nil
}

// SaveMCPOAuthClient keeps the client registered for a server, in place of
// any before it.
func (s *Store) SaveMCPOAuthClient(ctx context.Context, client MCPOAuthClient) error {
	_, err := s.q().ExecContext(ctx, `INSERT INTO mcp_oauth_clients(server,client_key,metadata,client,created_at) VALUES(?,?,?,?,?)
  ON CONFLICT(server) DO UPDATE SET client_key=excluded.client_key,metadata=excluded.metadata,client=excluded.client,created_at=excluded.created_at`,
		client.Server, client.Key, client.Metadata, client.Client, stamp(s.now()))
	return err
}

// MCPOAuthAccount returns an account connected to a server: the shared one
// for an empty userID. It returns ErrNotFound when there is none.
func (s *Store) MCPOAuthAccount(ctx context.Context, server, userID string) (MCPOAuthAccount, error) {
	account, err := scanMCPOAuthAccount(s.q().QueryRowContext(ctx, `SELECT `+mcpOAuthAccountColumns+` FROM mcp_oauth_accounts WHERE server=? AND user_id=?`, server, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return MCPOAuthAccount{}, ErrNotFound
	}
	return account, err
}

// MCPOAuthAccounts returns every account connected to any server.
func (s *Store) MCPOAuthAccounts(ctx context.Context) ([]MCPOAuthAccount, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT `+mcpOAuthAccountColumns+` FROM mcp_oauth_accounts ORDER BY server, user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var accounts []MCPOAuthAccount
	for rows.Next() {
		account, err := scanMCPOAuthAccount(rows)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, account)
	}
	return accounts, rows.Err()
}

// SaveMCPOAuthAccount keeps an account's tokens, in place of any it had.
func (s *Store) SaveMCPOAuthAccount(ctx context.Context, account MCPOAuthAccount) error {
	now := stamp(s.now())
	var expires any
	if account.ExpiresAt != nil {
		expires = stamp(*account.ExpiresAt)
	}
	_, err := s.q().ExecContext(ctx, `INSERT INTO mcp_oauth_accounts(server,user_id,client_key,access_token,refresh_token,expires_at,scope,connected_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)
  ON CONFLICT(server,user_id) DO UPDATE SET client_key=excluded.client_key,access_token=excluded.access_token,refresh_token=excluded.refresh_token,expires_at=excluded.expires_at,scope=excluded.scope,connected_by=excluded.connected_by,created_at=excluded.created_at,updated_at=excluded.updated_at`,
		account.Server, account.UserID, account.ClientKey, account.AccessToken, account.RefreshToken, expires, account.Scope, account.ConnectedBy, now, now)
	return err
}

// RefreshMCPOAuthAccount stores the tokens a refresh gave an account, keeping
// who connected it and when.
func (s *Store) RefreshMCPOAuthAccount(ctx context.Context, account MCPOAuthAccount) error {
	var expires any
	if account.ExpiresAt != nil {
		expires = stamp(*account.ExpiresAt)
	}
	outcome, err := s.q().ExecContext(ctx, `UPDATE mcp_oauth_accounts SET access_token=?,refresh_token=?,expires_at=?,scope=?,updated_at=? WHERE server=? AND user_id=?`,
		account.AccessToken, account.RefreshToken, expires, account.Scope, stamp(s.now()), account.Server, account.UserID)
	if err != nil {
		return err
	}
	if changed, err := outcome.RowsAffected(); err != nil {
		return err
	} else if changed == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteMCPOAuthAccount disconnects an account from a server. It returns
// ErrNotFound when none was connected.
func (s *Store) DeleteMCPOAuthAccount(ctx context.Context, server, userID string) error {
	outcome, err := s.q().ExecContext(ctx, `DELETE FROM mcp_oauth_accounts WHERE server=? AND user_id=?`, server, userID)
	if err != nil {
		return err
	}
	if changed, err := outcome.RowsAffected(); err != nil {
		return err
	} else if changed == 0 {
		return ErrNotFound
	}
	return nil
}

const mcpOAuthAccountColumns = `server,user_id,client_key,access_token,refresh_token,expires_at,scope,connected_by,created_at,updated_at`

func scanMCPOAuthAccount(row rowScanner) (MCPOAuthAccount, error) {
	var account MCPOAuthAccount
	var expires sql.NullString
	var created, updated string
	if err := row.Scan(&account.Server, &account.UserID, &account.ClientKey, &account.AccessToken, &account.RefreshToken, &expires, &account.Scope, &account.ConnectedBy, &created, &updated); err != nil {
		return MCPOAuthAccount{}, err
	}
	account.ExpiresAt = parseTime(expires)
	account.CreatedAt = *parseTime(sql.NullString{String: created, Valid: true})
	account.UpdatedAt = *parseTime(sql.NullString{String: updated, Valid: true})
	return account, nil
}
