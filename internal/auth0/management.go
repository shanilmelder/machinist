// Package auth0 talks to an Auth0 tenant's Management API, where Machinist
// keeps the people it invites: their accounts, roles, teams and whether they
// are blocked.
package auth0

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// TeamsMetadata is the app_metadata key that lists, by name, the Machinist
// teams a person is in. A post-login Action copies it into the ID token.
const TeamsMetadata = "machinist_teams"

// invitedMetadata marks an Auth0 user Machinist made for an invite, so
// revoking the invite before they ever sign in can take the user away again.
const invitedMetadata = "machinist_invited"

// Management is a client for one tenant's Management API. It gets its own
// access token with the client credentials grant and keeps it until shortly
// before it expires. It is safe for concurrent use.
type Management struct {
	// Base is the tenant's address, https:// and its canonical domain, not a
	// custom domain: the Management API answers only there.
	Base         string
	ClientID     string
	ClientSecret string
	HTTP         *http.Client
	Now          func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
	roleIDs map[string]string
}

// Error is a refusal from the Management API.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("auth0 management API status %d", e.Status)
	}
	return fmt.Sprintf("auth0 management API status %d: %s", e.Status, e.Message)
}

// IsNotFound reports whether err is the Management API saying no such thing.
func IsNotFound(err error) bool {
	var apiErr *Error
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound
}

// User is an Auth0 user, as much of one as Machinist reads.
type User struct {
	ID            string         `json:"user_id"`
	Email         string         `json:"email"`
	EmailVerified bool           `json:"email_verified"`
	Name          string         `json:"name"`
	Blocked       bool           `json:"blocked"`
	LoginsCount   int            `json:"logins_count"`
	AppMetadata   map[string]any `json:"app_metadata"`
	Identities    []struct {
		Connection string `json:"connection"`
	} `json:"identities"`
}

// In reports whether the user signs in through the named connection.
func (u User) In(connection string) bool {
	for _, identity := range u.Identities {
		if strings.EqualFold(identity.Connection, connection) {
			return true
		}
	}
	return false
}

// MadeForInvite reports whether Machinist made the user for an invite and
// they have never signed in.
func (u User) MadeForInvite() bool {
	invited, _ := u.AppMetadata[invitedMetadata].(bool)
	return invited && u.LoginsCount == 0
}

func (m *Management) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Management) client() *http.Client {
	if m.HTTP != nil {
		return m.HTTP
	}
	return http.DefaultClient
}

// accessToken is a Management API token, from the cache while it has more
// than a minute left.
func (m *Management) accessToken(ctx context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.token != "" && m.now().Before(m.expires.Add(-time.Minute)) {
		return m.token, nil
	}
	body, _ := json.Marshal(map[string]string{
		"grant_type":    "client_credentials",
		"client_id":     m.ClientID,
		"client_secret": m.ClientSecret,
		"audience":      m.Base + "/api/v2/",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.Base+"/oauth/token", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var reply struct {
		AccessToken      string `json:"access_token"`
		ExpiresIn        int    `json:"expires_in"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&reply)
	if resp.StatusCode != http.StatusOK || reply.AccessToken == "" {
		return "", &Error{Status: resp.StatusCode, Message: strings.TrimSpace("no Management API token: " + reply.Error + " " + reply.ErrorDescription)}
	}
	m.token = reply.AccessToken
	m.expires = m.now().Add(time.Duration(reply.ExpiresIn) * time.Second)
	return m.token, nil
}

// call sends one Management API request and decodes its answer into out,
// when out is not nil.
func (m *Management) call(ctx context.Context, method, path string, in, out any) error {
	token, err := m.accessToken(ctx)
	if err != nil {
		return err
	}
	var body io.Reader
	if in != nil {
		encoded, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, m.Base+"/api/v2/"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var refusal struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &refusal)
		return &Error{Status: resp.StatusCode, Message: refusal.Message}
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// UsersByEmail lists the Auth0 users with this email, in any connection.
func (m *Management) UsersByEmail(ctx context.Context, email string) ([]User, error) {
	var users []User
	err := m.call(ctx, http.MethodGet, "users-by-email?email="+url.QueryEscape(strings.ToLower(strings.TrimSpace(email))), nil, &users)
	return users, err
}

// User reads one Auth0 user.
func (m *Management) User(ctx context.Context, id string) (User, error) {
	var user User
	err := m.call(ctx, http.MethodGet, "users/"+url.PathEscape(id), nil, &user)
	return user, err
}

// CreateUser makes a user in a database connection, with a random password
// nobody knows: they choose their own through a password-change ticket.
// forInvite marks it as made for an invite.
func (m *Management) CreateUser(ctx context.Context, connection, email, name string, forInvite bool) (User, error) {
	password, err := randomPassword()
	if err != nil {
		return User{}, err
	}
	request := map[string]any{
		"connection":     connection,
		"email":          strings.ToLower(strings.TrimSpace(email)),
		"password":       password,
		"email_verified": false,
		"verify_email":   false,
		"app_metadata":   map[string]any{invitedMetadata: forInvite},
	}
	if name = strings.TrimSpace(name); name != "" {
		request["name"] = name
	}
	var user User
	err = m.call(ctx, http.MethodPost, "users", request, &user)
	return user, err
}

// DeleteUser removes an Auth0 user.
func (m *Management) DeleteUser(ctx context.Context, id string) error {
	return m.call(ctx, http.MethodDelete, "users/"+url.PathEscape(id), nil, nil)
}

// SetBlocked blocks or unblocks an Auth0 user. A blocked user cannot sign in.
func (m *Management) SetBlocked(ctx context.Context, id string, blocked bool) error {
	return m.call(ctx, http.MethodPatch, "users/"+url.PathEscape(id), map[string]any{"blocked": blocked}, nil)
}

// SetTeams writes the names of the person's Machinist teams to their
// app_metadata, where the post-login Action reads them.
func (m *Management) SetTeams(ctx context.Context, id string, teams []string) error {
	if teams == nil {
		teams = []string{}
	}
	return m.call(ctx, http.MethodPatch, "users/"+url.PathEscape(id), map[string]any{"app_metadata": map[string]any{TeamsMetadata: teams}}, nil)
}

// SetRole gives the user the Auth0 role named want, and takes away the
// other roles in managed: the ones that stand for Machinist roles. Roles
// outside managed are left alone. An empty want takes them all away.
func (m *Management) SetRole(ctx context.Context, id, want string, managed []string) error {
	var current []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := m.call(ctx, http.MethodGet, "users/"+url.PathEscape(id)+"/roles?per_page=100", nil, &current); err != nil {
		return err
	}
	has := false
	var drop []string
	for _, role := range current {
		switch {
		case want != "" && strings.EqualFold(role.Name, want):
			has = true
		case slices.ContainsFunc(managed, func(name string) bool { return strings.EqualFold(name, role.Name) }):
			drop = append(drop, role.ID)
		}
	}
	if len(drop) > 0 {
		if err := m.call(ctx, http.MethodDelete, "users/"+url.PathEscape(id)+"/roles", map[string]any{"roles": drop}, nil); err != nil {
			return err
		}
	}
	if has || want == "" {
		return nil
	}
	roleID, err := m.roleID(ctx, want)
	if err != nil {
		return err
	}
	return m.call(ctx, http.MethodPost, "users/"+url.PathEscape(id)+"/roles", map[string]any{"roles": []string{roleID}}, nil)
}

// roleID finds an Auth0 role by its name, once.
func (m *Management) roleID(ctx context.Context, name string) (string, error) {
	key := strings.ToLower(name)
	m.mu.Lock()
	id, ok := m.roleIDs[key]
	m.mu.Unlock()
	if ok {
		return id, nil
	}
	var roles []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := m.call(ctx, http.MethodGet, "roles?per_page=100&name_filter="+url.QueryEscape(name), nil, &roles); err != nil {
		return "", err
	}
	for _, role := range roles {
		if strings.EqualFold(role.Name, name) {
			m.mu.Lock()
			if m.roleIDs == nil {
				m.roleIDs = map[string]string{}
			}
			m.roleIDs[key] = role.ID
			m.mu.Unlock()
			return role.ID, nil
		}
	}
	return "", fmt.Errorf("auth0 has no role named %q; make it under User Management → Roles", name)
}

// PasswordTicket is a link where the user chooses their password. Opening
// it marks their email verified; afterwards Auth0 sends them to resultURL.
func (m *Management) PasswordTicket(ctx context.Context, id, resultURL string, ttl time.Duration) (string, error) {
	var reply struct {
		Ticket string `json:"ticket"`
	}
	err := m.call(ctx, http.MethodPost, "tickets/password-change", map[string]any{
		"user_id":                id,
		"result_url":             resultURL,
		"ttl_sec":                int(ttl.Seconds()),
		"mark_email_as_verified": true,
	}, &reply)
	if err == nil && reply.Ticket == "" {
		err = errors.New("auth0 made no password ticket")
	}
	return reply.Ticket, err
}

// randomPassword is long and mixed enough for any Auth0 password policy.
func randomPassword() (string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return "Mx1!" + base64.RawURLEncoding.EncodeToString(raw), nil
}
