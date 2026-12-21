package controlplane

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/tickets"
)

// auth0ClockSkew is how far apart Auth0's clock and ours may be.
const auth0ClockSkew = 5 * time.Minute

// auth0Base is the tenant's address: https:// and its domain.
func (s *Server) auth0Base(cfg config.Config) string {
	if s.auth0BaseOverride != "" {
		return strings.TrimRight(s.auth0BaseOverride, "/")
	}
	return "https://" + cfg.Auth.Auth0.Domain
}

func (s *Server) auth0CallbackURL(cfg config.Config) string {
	return strings.TrimRight(cfg.Server.PublicURL, "/") + "/auth/auth0/callback"
}

// auth0LogoutURL ends the person's Auth0 session too, so signing out of
// Machinist does not leave Auth0 ready to sign them straight back in. Auth0
// then sends them to Machinist's address, which its application must list
// under Allowed Logout URLs.
func (s *Server) auth0LogoutURL(cfg config.Config) string {
	params := url.Values{
		"client_id": {cfg.Auth.Auth0.ClientID},
		"returnTo":  {strings.TrimRight(cfg.Server.PublicURL, "/") + "/"},
	}
	return s.auth0Base(cfg) + "/v2/logout?" + params.Encode()
}

// auth0Start sends the browser to Auth0's Universal Login, or, with ?link=1,
// links an Auth0 account to the signed-in member.
func (s *Server) auth0Start(w http.ResponseWriter, r *http.Request) {
	cfg := s.state().config
	if !s.allowAuthAttempt(w, r) || !s.auth0On(w, cfg) {
		return
	}
	linkUser, ok := s.linkTarget(w, r)
	if !ok {
		return
	}
	var inviteID string
	if existing, ok := readOAuthCookie(cfg, r); ok && linkUser == "" {
		if prepared, err := s.store.ConsumeOAuthTransaction(r.Context(), existing); err == nil {
			inviteID = prepared.InviteID
		}
	}
	state, verifier, nonce, err := oauthSecrets()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	cookieSecret, err := s.store.BeginOAuth(r.Context(), tickets.OAuthTransaction{
		Provider:     tickets.ProviderAuth0,
		State:        state,
		PKCEVerifier: verifier,
		ReturnTo:     sanitizeReturnTo(r.URL.Query().Get("return_to")),
		InviteID:     inviteID,
		LinkUserID:   linkUser,
		Nonce:        nonce,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.setOAuthCookie(w, r, cookieSecret, tickets.OAuthTransactionTTL)
	params := url.Values{
		"client_id":             {cfg.Auth.Auth0.ClientID},
		"response_type":         {"code"},
		"redirect_uri":          {s.auth0CallbackURL(cfg)},
		"scope":                 {"openid profile email"},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {pkceS256Challenge(verifier)},
		"code_challenge_method": {"S256"},
	}
	if linkUser != "" {
		// Linking proves an account other than the one Auth0 may have
		// remembered, so let the person choose.
		params.Set("prompt", "login")
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, s.auth0Base(cfg)+"/authorize?"+params.Encode(), http.StatusFound)
}

func (s *Server) auth0On(w http.ResponseWriter, cfg config.Config) bool {
	if !cfg.Auth.Auth0.Enabled {
		writeError(w, http.StatusNotFound, errors.New("signing in with Auth0 is not enabled on this instance"))
		return false
	}
	return true
}

func (s *Server) auth0Callback(w http.ResponseWriter, r *http.Request) {
	cfg := s.state().config
	if !s.allowAuthAttempt(w, r) || !s.auth0On(w, cfg) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	cookieSecret, hasCookie := readOAuthCookie(cfg, r)
	s.setOAuthCookie(w, r, "", -time.Second)
	deny := func(reason, code string) {
		s.audit(r, "auth.login.denied", "", "", tickets.ProviderAuth0, "denied", slog.String("reason", reason))
		http.Redirect(w, r, "/#/sign-in?error="+code, http.StatusFound)
	}
	if !hasCookie {
		deny("missing_transaction", "oauth_failed")
		return
	}
	tx, err := s.store.ConsumeOAuthTransaction(r.Context(), cookieSecret)
	if err != nil || tx.Provider != tickets.ProviderAuth0 || tx.State == "" || tx.PKCEVerifier == "" || tx.Nonce == "" {
		deny("invalid_transaction", "oauth_failed")
		return
	}
	if tx.LinkUserID != "" {
		deny = func(reason, _ string) {
			s.finishLink(w, r, tickets.ProviderAuth0, tx.LinkUserID, errors.New(reason))
		}
	}
	if errParam := strings.TrimSpace(r.URL.Query().Get("error")); errParam != "" {
		// An Auth0 Action that turns someone away says why in
		// error_description; it goes to the log, not the page.
		s.audit(r, "auth.oauth_error", "", "", tickets.ProviderAuth0, "denied", slog.String("error", errParam), slog.String("description", truncateForLog(r.URL.Query().Get("error_description"))))
		deny("oauth_"+errParam, "auth0_refused")
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("state")), []byte(tx.State)) != 1 {
		deny("state_mismatch", "oauth_failed")
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		deny("missing_code", "oauth_failed")
		return
	}
	profile, err := s.fetchAuth0Profile(r.Context(), cfg, code, tx.PKCEVerifier, tx.Nonce)
	if err != nil {
		s.audit(r, "auth.oauth_error", "", "", tickets.ProviderAuth0, "denied", slog.String("error", truncateForLog(err.Error())))
		deny("oauth_exchange_failed", "oauth_failed")
		return
	}
	actor := "auth0:" + profile.Subject

	if tx.LinkUserID != "" {
		if !s.linkedBy(r, tx.LinkUserID) {
			http.Redirect(w, r, "/#/sign-in", http.StatusFound)
			return
		}
		err := s.store.LinkAccount(r.Context(), tickets.LinkedAccount{UserID: tx.LinkUserID, Provider: tickets.ProviderAuth0, Subject: profile.Subject, Name: profile.Name, Email: profile.Email})
		s.finishLink(w, r, tickets.ProviderAuth0, tx.LinkUserID, err)
		return
	}
	if profile.Role == "" {
		s.audit(r, "auth.login.denied", "", profile.Email, actor, "denied", slog.String("reason", "no_role"))
		http.Redirect(w, r, "/#/sign-in?error=no_role", http.StatusFound)
		return
	}

	resolved, err := s.store.ResolveAuth0Login(r.Context(), profile, cfg.Auth.BootstrapAdmin, tx.InviteID)
	if errors.Is(err, tickets.ErrUserDisabled) {
		s.audit(r, "auth.login.denied", resolved.User.ID, profile.Email, actor, "denied", slog.String("reason", "disabled"))
		http.Redirect(w, r, "/#/sign-in?error=disabled", http.StatusFound)
		return
	}
	if errors.Is(err, tickets.ErrNotInvited) {
		s.audit(r, "auth.login.denied", "", profile.Email, actor, "denied", slog.String("reason", "not_invited"))
		http.Redirect(w, r, "/#/sign-in?error=not_invited", http.StatusFound)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	user := resolved.User
	switch resolved.Outcome {
	case "invited":
		s.audit(r, "invite.accepted", user.ID, memberName(user), resolved.InviteID, "succeeded", slog.String("role", user.Role))
	case "bootstrapped":
		s.audit(r, "member.bootstrapped", user.ID, memberName(user), user.ID, "succeeded", slog.String("role", user.Role))
	case "linked":
		s.audit(r, "account.linked", user.ID, memberName(user), user.ID, "succeeded", slog.String("provider", tickets.ProviderAuth0), slog.String("by", "verified_email"))
	}
	// Auth0 is who changed them; the audit log says so.
	if resolved.RoleWas != "" {
		s.audit(r, "member.role_changed", "", tickets.ProviderAuth0, user.ID, "succeeded", slog.String("role", user.Role), slog.String("was", resolved.RoleWas))
	}
	for _, team := range resolved.Joined {
		s.audit(r, "team.member_added", "", tickets.ProviderAuth0, team, "succeeded", slog.String("user_id", user.ID))
	}
	for _, team := range resolved.Left {
		s.audit(r, "team.member_removed", "", tickets.ProviderAuth0, team, "succeeded", slog.String("user_id", user.ID))
	}
	sessionSecret, _, err := s.store.CreateUserSession(r.Context(), user.ID, r.UserAgent(), clientIP(r, cfg.Server.TrustedProxyHops))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.setSessionCookie(w, r, sessionSecret, sessionMaxAge)
	s.audit(r, "auth.login.succeeded", user.ID, memberName(user), user.ID, "succeeded", slog.String("method", tickets.ProviderAuth0))
	http.Redirect(w, r, sanitizeReturnTo(tx.ReturnTo), http.StatusFound)
}

// auth0Claims are the ID token claims Machinist reads, besides the roles and
// teams claims config.yaml names.
type auth0Claims struct {
	Issuer        string          `json:"iss"`
	Audience      json.RawMessage `json:"aud"`
	AuthorizedBy  string          `json:"azp"`
	Subject       string          `json:"sub"`
	Nonce         string          `json:"nonce"`
	Expires       int64           `json:"exp"`
	NotBefore     int64           `json:"nbf"`
	Name          string          `json:"name"`
	Email         string          `json:"email"`
	EmailVerified bool            `json:"email_verified"`
}

// fetchAuth0Profile trades a sign-in code for an ID token and reads who it
// names and what Auth0 lets them do. The token comes straight from Auth0's
// token endpoint over TLS, which vouches for it as OpenID Connect allows
// (Core 1.0, section 3.1.3.7), so its signature is not checked; its
// audience, issuer, times and nonce are.
func (s *Server) fetchAuth0Profile(ctx context.Context, cfg config.Config, code, verifier, nonce string) (tickets.Auth0Profile, error) {
	settings := cfg.Auth.Auth0
	form := url.Values{
		"client_id":     {settings.ClientID},
		"client_secret": {settings.ClientSecret},
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {s.auth0CallbackURL(cfg)},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.auth0Base(cfg)+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return tickets.Auth0Profile{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := s.oauthHTTPClient.Do(req)
	if err != nil {
		return tickets.Auth0Profile{}, err
	}
	defer resp.Body.Close()
	var reply struct {
		IDToken          string `json:"id_token"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&reply); err != nil {
		return tickets.Auth0Profile{}, fmt.Errorf("auth0 token exchange status %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK || reply.IDToken == "" {
		return tickets.Auth0Profile{}, fmt.Errorf("auth0 token exchange status %d: %s %s", resp.StatusCode, reply.Error, reply.ErrorDescription)
	}
	payload, err := jwtPayload(reply.IDToken)
	if err != nil {
		return tickets.Auth0Profile{}, fmt.Errorf("auth0 ID token: %w", err)
	}
	var claims auth0Claims
	var all map[string]json.RawMessage
	if err := json.Unmarshal(payload, &claims); err != nil {
		return tickets.Auth0Profile{}, fmt.Errorf("auth0 ID token: %w", err)
	}
	if err := json.Unmarshal(payload, &all); err != nil {
		return tickets.Auth0Profile{}, fmt.Errorf("auth0 ID token: %w", err)
	}
	audiences := stringsClaim(claims.Audience)
	now := s.now()
	switch {
	case !slices.Contains(audiences, settings.ClientID):
		return tickets.Auth0Profile{}, errors.New("auth0 ID token is for another app")
	case len(audiences) > 1 && claims.AuthorizedBy != settings.ClientID:
		return tickets.Auth0Profile{}, errors.New("auth0 ID token was issued to another app")
	case claims.Issuer != s.auth0Base(cfg)+"/":
		return tickets.Auth0Profile{}, fmt.Errorf("auth0 ID token has issuer %q", claims.Issuer)
	case strings.TrimSpace(claims.Subject) == "":
		return tickets.Auth0Profile{}, errors.New("auth0 ID token names no user")
	case subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(nonce)) != 1:
		return tickets.Auth0Profile{}, errors.New("auth0 ID token carries another sign-in's nonce")
	case now.After(time.Unix(claims.Expires, 0).Add(auth0ClockSkew)):
		return tickets.Auth0Profile{}, errors.New("auth0 ID token has expired")
	case claims.NotBefore != 0 && now.Add(auth0ClockSkew).Before(time.Unix(claims.NotBefore, 0)):
		return tickets.Auth0Profile{}, errors.New("auth0 ID token is not valid yet")
	}
	profile := tickets.Auth0Profile{
		Subject:       claims.Subject,
		Name:          claims.Name,
		Email:         claims.Email,
		EmailVerified: claims.EmailVerified,
		Role:          settings.Role(stringsClaim(all[settings.RolesClaim])),
	}
	if settings.ManagesTeams() {
		// No claim means no teams: Auth0 decides.
		profile.Teams = append([]string{}, stringsClaim(all[settings.TeamsClaim])...)
	}
	return profile, nil
}

// stringsClaim reads a claim that holds a string or a list of them, as
// Auth0's audience and custom claims may.
func stringsClaim(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		if one == "" {
			return nil
		}
		return []string{one}
	}
	var many []any
	if json.Unmarshal(raw, &many) != nil {
		return nil
	}
	values := make([]string, 0, len(many))
	for _, value := range many {
		if text, ok := value.(string); ok && text != "" {
			values = append(values, text)
		}
	}
	return values
}

// jwtPayload is the decoded middle part of a JSON Web Token.
func jwtPayload(token string) ([]byte, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("not a JSON Web Token")
	}
	return base64.RawURLEncoding.DecodeString(parts[1])
}
