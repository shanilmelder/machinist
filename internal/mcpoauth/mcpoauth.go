// Package mcpoauth signs Machinist in to MCP servers that use OAuth, as the
// MCP authorization spec describes: it finds the server's authorization
// server from its protected resource metadata (RFC 9728) and that server's
// own metadata (RFC 8414), registers Machinist as a client when the server
// lets clients register themselves (RFC 7591), and gets and refreshes tokens
// with the authorization code grant and PKCE, naming the MCP server as the
// resource each token is for (RFC 8707).
package mcpoauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// maxResponseBytes bounds what Machinist reads of any one response.
const maxResponseBytes = 1 << 20

// Metadata is what signing in to one MCP server takes.
type Metadata struct {
	// Resource is the MCP server, as every token is asked for.
	Resource string `json:"resource"`
	// Issuer is the authorization server.
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	// RegistrationEndpoint is empty when clients cannot register themselves.
	RegistrationEndpoint string `json:"registration_endpoint,omitempty"`
	// Scopes are the scopes to ask for, as the server lists them.
	Scopes []string `json:"scopes,omitempty"`
}

// Client is Machinist as one authorization server knows it.
type Client struct {
	ID     string `json:"client_id"`
	Secret string `json:"client_secret,omitempty"`
	// AuthMethod is how the client signs in at the token endpoint: none,
	// client_secret_post or client_secret_basic.
	AuthMethod string `json:"token_endpoint_auth_method,omitempty"`
}

// Token is what the authorization server gave.
type Token struct {
	AccessToken  string
	RefreshToken string
	Scope        string
	// ExpiresAt is zero when the server did not say.
	ExpiresAt time.Time
}

// Error is an OAuth error response.
type Error struct {
	Status      int
	Code        string
	Description string
}

func (e *Error) Error() string {
	message := e.Code
	if message == "" {
		message = fmt.Sprintf("HTTP %d", e.Status)
	}
	if e.Description != "" {
		message += ": " + e.Description
	}
	return message
}

// NeedsSignIn reports whether err means the account must be connected again:
// the authorization server no longer accepts its refresh token or client.
func NeedsSignIn(err error) bool {
	var oauthErr *Error
	return errors.As(err, &oauthErr) && (oauthErr.Code == "invalid_grant" || oauthErr.Code == "invalid_client" || oauthErr.Code == "unauthorized_client")
}

// Discover finds how to sign in to the MCP server at serverURL. It asks the
// server first, which answers an unsigned request with where its protected
// resource metadata is. A server from before that metadata is its own
// authorization server, at the usual paths when it publishes no metadata.
func Discover(ctx context.Context, client *http.Client, serverURL string) (Metadata, error) {
	resource, err := canonicalResource(serverURL)
	if err != nil {
		return Metadata{}, err
	}
	// Plain http is for a server on this machine, so one elsewhere cannot
	// point Machinist at this machine's own services.
	local := isLoopback(resource)
	challenge := probe(ctx, client, resource)
	var protected struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
		ScopesSupported      []string `json:"scopes_supported"`
	}
	found := false
	for _, candidate := range protectedResourceURLs(resource, challenge.resourceMetadata, local) {
		if err := getJSON(ctx, client, candidate, &protected); err == nil && len(protected.AuthorizationServers) > 0 {
			found = true
			break
		}
	}
	metadata := Metadata{Resource: resource}
	issuer := origin(resource)
	if found {
		issuer = strings.TrimRight(protected.AuthorizationServers[0], "/")
		if protected.Resource != "" {
			metadata.Resource = protected.Resource
		}
		metadata.Scopes = protected.ScopesSupported
	}
	if challenge.scope != "" {
		metadata.Scopes = strings.Fields(challenge.scope)
	}
	if err := checkEndpoint(issuer, local); err != nil {
		return Metadata{}, fmt.Errorf("authorization server: %w", err)
	}
	var server struct {
		Issuer                        string   `json:"issuer"`
		AuthorizationEndpoint         string   `json:"authorization_endpoint"`
		TokenEndpoint                 string   `json:"token_endpoint"`
		RegistrationEndpoint          string   `json:"registration_endpoint"`
		ScopesSupported               []string `json:"scopes_supported"`
		CodeChallengeMethodsSupported []string `json:"code_challenge_methods_supported"`
	}
	known := false
	for _, candidate := range authorizationServerURLs(issuer) {
		if err := getJSON(ctx, client, candidate, &server); err == nil && server.AuthorizationEndpoint != "" && server.TokenEndpoint != "" {
			known = true
			break
		}
	}
	switch {
	case known:
		metadata.Issuer = issuer
		if server.Issuer != "" {
			metadata.Issuer = server.Issuer
		}
		metadata.AuthorizationEndpoint, metadata.TokenEndpoint, metadata.RegistrationEndpoint = server.AuthorizationEndpoint, server.TokenEndpoint, server.RegistrationEndpoint
		if len(metadata.Scopes) == 0 {
			metadata.Scopes = server.ScopesSupported
		}
		if len(server.CodeChallengeMethodsSupported) > 0 && !slices.Contains(server.CodeChallengeMethodsSupported, "S256") {
			return Metadata{}, errors.New("the authorization server does not support PKCE with S256, which MCP requires")
		}
	case !found:
		// An MCP server from before protected resource metadata, with no
		// metadata of its own, serves the usual paths.
		metadata.Issuer = issuer
		metadata.AuthorizationEndpoint, metadata.TokenEndpoint, metadata.RegistrationEndpoint = issuer+"/authorize", issuer+"/token", issuer+"/register"
	default:
		return Metadata{}, fmt.Errorf("the server's authorization server %s publishes no OAuth metadata", issuer)
	}
	for _, endpoint := range []string{metadata.AuthorizationEndpoint, metadata.TokenEndpoint, metadata.RegistrationEndpoint} {
		if endpoint == "" {
			continue
		}
		if err := checkEndpoint(endpoint, local); err != nil {
			return Metadata{}, err
		}
	}
	return metadata, nil
}

// challenge is what a server's 401 said in WWW-Authenticate.
type challenge struct {
	resourceMetadata string
	scope            string
}

// probe makes the request an MCP client starts with, unsigned, and reads the
// Bearer challenge the server answers with. A server that answers otherwise
// gives none.
func probe(ctx context.Context, client *http.Client, resource string) challenge {
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"machinist","version":"1"}}}`
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, resource, strings.NewReader(body))
	if err != nil {
		return challenge{}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	response, err := client.Do(request)
	if err != nil {
		return challenge{}
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseBytes))
	if response.StatusCode != http.StatusUnauthorized {
		return challenge{}
	}
	for _, header := range response.Header.Values("WWW-Authenticate") {
		params := bearerParams(header)
		if params != nil {
			return challenge{resourceMetadata: params["resource_metadata"], scope: params["scope"]}
		}
	}
	return challenge{}
}

// bearerParams reads the parameters of a Bearer challenge, or nil when header
// is not one.
func bearerParams(header string) map[string]string {
	scheme, rest, _ := strings.Cut(strings.TrimSpace(header), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return nil
	}
	params := map[string]string{}
	for rest = strings.TrimSpace(rest); rest != ""; {
		name, after, ok := strings.Cut(rest, "=")
		if !ok {
			break
		}
		name = strings.ToLower(strings.TrimSpace(name))
		after = strings.TrimSpace(after)
		var value string
		if strings.HasPrefix(after, `"`) {
			var builder strings.Builder
			index := 1
			for ; index < len(after) && after[index] != '"'; index++ {
				if after[index] == '\\' && index+1 < len(after) {
					index++
				}
				builder.WriteByte(after[index])
			}
			value = builder.String()
			after = after[min(index+1, len(after)):]
		} else {
			end := strings.IndexByte(after, ',')
			if end < 0 {
				end = len(after)
			}
			value = strings.TrimSpace(after[:end])
			after = after[end:]
		}
		params[name] = value
		rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(after), ","))
	}
	return params
}

// protectedResourceURLs are where a server's protected resource metadata may
// be: where its challenge says, else at the well-known path for its own path,
// then at its root.
func protectedResourceURLs(resource, fromChallenge string, local bool) []string {
	var candidates []string
	if fromChallenge != "" && checkEndpoint(fromChallenge, local) == nil {
		candidates = append(candidates, fromChallenge)
	}
	parsed, _ := url.Parse(resource)
	if path := strings.TrimRight(parsed.Path, "/"); path != "" {
		candidates = append(candidates, origin(resource)+"/.well-known/oauth-protected-resource"+path)
	}
	return append(candidates, origin(resource)+"/.well-known/oauth-protected-resource")
}

// authorizationServerURLs are where an authorization server's metadata may
// be, by RFC 8414 and OpenID Connect Discovery, for an issuer with a path and
// one without.
func authorizationServerURLs(issuer string) []string {
	parsed, err := url.Parse(issuer)
	if err != nil {
		return nil
	}
	root := origin(issuer)
	if path := strings.TrimRight(parsed.Path, "/"); path != "" {
		return []string{
			root + "/.well-known/oauth-authorization-server" + path,
			root + "/.well-known/openid-configuration" + path,
			root + path + "/.well-known/openid-configuration",
		}
	}
	return []string{root + "/.well-known/oauth-authorization-server", root + "/.well-known/openid-configuration"}
}

// canonicalResource is the server's URL as tokens name it: its scheme and host
// in lower case, without a fragment.
func canonicalResource(serverURL string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("%q is not a server's URL", serverURL)
	}
	parsed.Scheme, parsed.Host, parsed.Fragment = strings.ToLower(parsed.Scheme), strings.ToLower(parsed.Host), ""
	if err := checkEndpoint(parsed.String(), true); err != nil {
		return "", err
	}
	return parsed.String(), nil
}

func origin(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}

// checkEndpoint refuses an OAuth address that is not https, so no token or
// code crosses the network in the clear. Plain http is allowed only on this
// machine, and only when local says the MCP server is on it too.
func checkEndpoint(raw string, local bool) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("%q is not a URL", raw)
	}
	switch parsed.Scheme {
	case "https":
		return nil
	case "http":
		if local && isLoopback(raw) {
			return nil
		}
	}
	return fmt.Errorf("%s is not https; OAuth needs https", raw)
}

// isLoopback reports whether an address is on this machine.
func isLoopback(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := parsed.Hostname()
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

// Register registers Machinist with the authorization server as a public
// client that signs people in at redirectURI.
func Register(ctx context.Context, client *http.Client, metadata Metadata, clientName, redirectURI string) (Client, error) {
	if metadata.RegistrationEndpoint == "" {
		return Client{}, errors.New("the authorization server does not let clients register themselves; register Machinist there and set its client_id in the server's oauth")
	}
	body, err := json.Marshal(map[string]any{
		"client_name":                clientName,
		"redirect_uris":              []string{redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
	if err != nil {
		return Client{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, metadata.RegistrationEndpoint, strings.NewReader(string(body)))
	if err != nil {
		return Client{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	var registered Client
	if err := doJSON(client, request, &registered); err != nil {
		return Client{}, fmt.Errorf("register Machinist with the authorization server: %w", err)
	}
	if registered.ID == "" {
		return Client{}, errors.New("register Machinist with the authorization server: it gave no client_id")
	}
	if registered.AuthMethod == "" {
		registered.AuthMethod = "none"
		if registered.Secret != "" {
			registered.AuthMethod = "client_secret_basic"
		}
	}
	return registered, nil
}

// AuthorizeURL is where to send the browser to sign in. verifier is the PKCE
// verifier the code is exchanged with later.
func AuthorizeURL(metadata Metadata, client Client, redirectURI, state, verifier, scope string) (string, error) {
	endpoint, err := url.Parse(metadata.AuthorizationEndpoint)
	if err != nil {
		return "", err
	}
	query := endpoint.Query()
	query.Set("response_type", "code")
	query.Set("client_id", client.ID)
	query.Set("redirect_uri", redirectURI)
	query.Set("state", state)
	query.Set("code_challenge", Challenge(verifier))
	query.Set("code_challenge_method", "S256")
	query.Set("resource", metadata.Resource)
	if scope != "" {
		query.Set("scope", scope)
	}
	endpoint.RawQuery = query.Encode()
	return endpoint.String(), nil
}

// Challenge is the S256 PKCE challenge for verifier.
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Exchange trades the code the browser came back with for a token.
func Exchange(ctx context.Context, client *http.Client, metadata Metadata, oauthClient Client, code, verifier, redirectURI string) (Token, error) {
	return tokenRequest(ctx, client, metadata, oauthClient, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
		"redirect_uri":  {redirectURI},
	})
}

// Refresh gets a new access token with a refresh token. A server that gives
// no new refresh token leaves the old one in use.
func Refresh(ctx context.Context, client *http.Client, metadata Metadata, oauthClient Client, refreshToken string) (Token, error) {
	token, err := tokenRequest(ctx, client, metadata, oauthClient, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
	})
	if err == nil && token.RefreshToken == "" {
		token.RefreshToken = refreshToken
	}
	return token, err
}

func tokenRequest(ctx context.Context, client *http.Client, metadata Metadata, oauthClient Client, form url.Values) (Token, error) {
	form.Set("resource", metadata.Resource)
	if oauthClient.AuthMethod != "client_secret_basic" {
		form.Set("client_id", oauthClient.ID)
	}
	if oauthClient.AuthMethod == "client_secret_post" {
		form.Set("client_secret", oauthClient.Secret)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, metadata.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	if oauthClient.AuthMethod == "client_secret_basic" {
		request.SetBasicAuth(url.QueryEscape(oauthClient.ID), url.QueryEscape(oauthClient.Secret))
	}
	var body struct {
		AccessToken  string          `json:"access_token"`
		TokenType    string          `json:"token_type"`
		RefreshToken string          `json:"refresh_token"`
		Scope        string          `json:"scope"`
		ExpiresIn    json.RawMessage `json:"expires_in"`
	}
	if err := doJSON(client, request, &body); err != nil {
		return Token{}, err
	}
	if body.AccessToken == "" {
		return Token{}, errors.New("the authorization server gave no access token")
	}
	if body.TokenType != "" && !strings.EqualFold(body.TokenType, "bearer") {
		return Token{}, fmt.Errorf("the authorization server gave a %s token, not a bearer token", body.TokenType)
	}
	token := Token{AccessToken: body.AccessToken, RefreshToken: body.RefreshToken, Scope: body.Scope}
	if seconds := expiresIn(body.ExpiresIn); seconds > 0 {
		token.ExpiresAt = time.Now().Add(time.Duration(seconds) * time.Second)
	}
	return token, nil
}

// expiresIn reads expires_in, which some servers send as a string.
func expiresIn(raw json.RawMessage) int64 {
	text := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	seconds, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0
	}
	return seconds
}

func getJSON(ctx context.Context, client *http.Client, address string, into any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	return doJSON(client, request, into)
}

// doJSON sends a request and reads a JSON answer, or the OAuth error the
// server sent instead.
func doJSON(client *http.Client, request *http.Request, into any) error {
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if err != nil {
		return err
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		oauthErr := &Error{Status: response.StatusCode}
		var problem struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		if json.Unmarshal(body, &problem) == nil {
			oauthErr.Code, oauthErr.Description = problem.Error, problem.Description
		}
		return oauthErr
	}
	if err := json.Unmarshal(body, into); err != nil {
		return fmt.Errorf("%s did not answer with JSON: %w", request.URL.Redacted(), err)
	}
	return nil
}
