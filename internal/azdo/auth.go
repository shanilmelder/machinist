// Package azdo reaches Azure Repos on dev.azure.com through its REST API: the
// pull requests, policy checks, reviews and comments Machinist needs, and the
// credentials a run uses to clone and push.
package azdo

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Scope is the Entra ID resource that stands for Azure DevOps.
const Scope = "499b84ac-1321-427f-aa17-267ca6975798/.default"

// DefaultLoginURL is where Entra ID issues tokens.
const DefaultLoginURL = "https://login.microsoftonline.com"

// refreshMargin is how long before it expires a cached access token is
// replaced.
const refreshMargin = 5 * time.Minute

type organizationKey struct{}

// ForOrganization marks ctx as work in an Azure DevOps organization, for
// Credentials that sign in to each organization with its own token. The
// Client marks each call itself.
func ForOrganization(ctx context.Context, organization string) context.Context {
	return context.WithValue(ctx, organizationKey{}, organization)
}

// OrganizationOf is the organization ForOrganization marked ctx with, or "".
func OrganizationOf(ctx context.Context) string {
	organization, _ := ctx.Value(organizationKey{}).(string)
	return organization
}

// Credentials sign Machinist's calls to Azure DevOps. The organization a call
// is for is in its context; see OrganizationOf.
type Credentials interface {
	// Authorization is the Authorization header for the control plane's own
	// calls.
	Authorization(ctx context.Context) (string, error)
	// RunToken is a token for one run: a personal access token, or a new
	// Entra ID access token that lasts at least an hour.
	RunToken(ctx context.Context) (string, error)
}

// PAT is a personal access token.
type PAT string

func (p PAT) Authorization(context.Context) (string, error) { return Authorization(string(p)), nil }
func (p PAT) RunToken(context.Context) (string, error)      { return string(p), nil }

// Token signs calls with a token a run was given, whichever kind it is.
type Token string

func (t Token) Authorization(context.Context) (string, error) { return Authorization(string(t)), nil }
func (t Token) RunToken(context.Context) (string, error)      { return string(t), nil }

// Authorization is the Authorization header for token. An Entra ID access
// token is a JWT, three dot-separated parts that start "eyJ", and is a bearer
// token. Anything else is a personal access token, sent as Basic with an
// empty user name, as Azure DevOps expects.
func Authorization(token string) string {
	if IsAccessToken(token) {
		return "Bearer " + token
	}
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(":"+token))
}

// IsAccessToken reports whether token is an Entra ID access token rather
// than a personal access token.
func IsAccessToken(token string) bool {
	return strings.HasPrefix(token, "eyJ") && strings.Count(token, ".") == 2
}

// ServicePrincipal is an Entra ID app registration that signs in with a
// client secret. It must be added to the Azure DevOps organization as a user
// with access to the repositories Machinist works on.
type ServicePrincipal struct {
	TenantID     string
	ClientID     string
	ClientSecret string
	// LoginURL is DefaultLoginURL unless a test sets it.
	LoginURL string
	HTTP     *http.Client

	mu      sync.Mutex
	cached  string
	expires time.Time
	now     func() time.Time
}

func (s *ServicePrincipal) Authorization(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached == "" || !s.clock().Add(refreshMargin).Before(s.expires) {
		token, expires, err := s.fetch(ctx)
		if err != nil {
			return "", err
		}
		s.cached, s.expires = token, expires
	}
	return "Bearer " + s.cached, nil
}

// RunToken asks for a new access token, so a run gets the token's whole life
// and not what is left of the control plane's.
func (s *ServicePrincipal) RunToken(ctx context.Context) (string, error) {
	token, _, err := s.fetch(ctx)
	return token, err
}

func (s *ServicePrincipal) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// AuthError is a failure to get an access token from Entra ID.
type AuthError struct {
	Status int
	Detail string
	Err    error
}

func (e *AuthError) Error() string {
	message := "sign in to Entra ID as the service principal"
	if e.Status != 0 {
		message += fmt.Sprintf(" (HTTP %d)", e.Status)
	}
	if e.Detail != "" {
		message += ": " + e.Detail
	} else if e.Err != nil {
		message += ": " + e.Err.Error()
	}
	return message
}

func (e *AuthError) Unwrap() error { return e.Err }

func (s *ServicePrincipal) fetch(ctx context.Context) (string, time.Time, error) {
	login := strings.TrimRight(s.LoginURL, "/")
	if login == "" {
		login = DefaultLoginURL
	}
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {s.ClientID},
		"client_secret": {s.ClientSecret},
		"scope":         {Scope},
	}
	endpoint := login + "/" + url.PathEscape(s.TenantID) + "/oauth2/v2.0/token"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", time.Time{}, &AuthError{Err: err}
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	client := s.HTTP
	if client == nil {
		client = &http.Client{Timeout: requestTimeout}
	}
	started := s.clock()
	response, err := client.Do(request)
	if err != nil {
		return "", time.Time{}, &AuthError{Err: err}
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBodyBytes))
	if err != nil {
		return "", time.Time{}, &AuthError{Status: response.StatusCode, Err: err}
	}
	var reply struct {
		AccessToken      string `json:"access_token"`
		ExpiresIn        int64  `json:"expires_in"`
		ErrorDescription string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &reply)
	if response.StatusCode != http.StatusOK {
		detail, _, _ := strings.Cut(reply.ErrorDescription, "\r\n")
		return "", time.Time{}, &AuthError{Status: response.StatusCode, Detail: strings.TrimSpace(detail)}
	}
	if reply.AccessToken == "" || reply.ExpiresIn <= 0 {
		return "", time.Time{}, &AuthError{Status: response.StatusCode, Err: errors.New("entra id: answered with no access token")}
	}
	return reply.AccessToken, started.Add(time.Duration(reply.ExpiresIn) * time.Second), nil
}
