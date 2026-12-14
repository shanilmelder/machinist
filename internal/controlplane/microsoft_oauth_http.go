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
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/tickets"
)

const (
	defaultMicrosoftLoginBase = "https://login.microsoftonline.com"
	// microsoftIssuerBase starts the issuer of every Microsoft ID token,
	// followed by its tenant: https://login.microsoftonline.com/<tid>/v2.0.
	microsoftIssuerBase = "https://login.microsoftonline.com/"
	// microsoftClockSkew is how far apart Microsoft's clock and ours may be.
	microsoftClockSkew = 5 * time.Minute
)

// microsoftAuthority is the part of Microsoft's sign-in addresses that says
// whose accounts may sign in: one tenant's, when auth.microsoft.tenants names
// one work tenant alone, and else any, for Machinist to check against tenants.
func microsoftAuthority(cfg config.Config) string {
	tenants := cfg.Auth.Microsoft.Tenants
	if len(tenants) == 1 && tenants[0] != config.MicrosoftPersonalAccounts {
		return tenants[0]
	}
	return "common"
}

func (s *Server) microsoftCallbackURL(cfg config.Config) string {
	return strings.TrimRight(cfg.Server.PublicURL, "/") + "/auth/microsoft/callback"
}

// microsoftOAuthStart sends the browser to Microsoft to sign in, or, with
// ?link=1, to link a Microsoft account to the signed-in member.
func (s *Server) microsoftOAuthStart(w http.ResponseWriter, r *http.Request) {
	cfg := s.state().config
	if !s.authLimiter.Allow(clientIP(r, cfg.Server.TrustedProxyHops)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, errors.New("too many attempts; try again shortly"))
		return
	}
	if !cfg.Auth.Microsoft.Enabled {
		writeError(w, http.StatusNotFound, errors.New("signing in with Microsoft is not enabled on this instance"))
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
		Provider:     "microsoft",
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
		"client_id":             {cfg.Auth.Microsoft.ClientID},
		"response_type":         {"code"},
		"response_mode":         {"query"},
		"redirect_uri":          {s.microsoftCallbackURL(cfg)},
		"scope":                 {"openid profile email"},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {pkceS256Challenge(verifier)},
		"code_challenge_method": {"S256"},
		"prompt":                {"select_account"},
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, strings.TrimRight(s.microsoftLoginBase, "/")+"/"+microsoftAuthority(cfg)+"/oauth2/v2.0/authorize?"+params.Encode(), http.StatusFound)
}

// oauthSecrets are a handshake's state, PKCE verifier and nonce.
func oauthSecrets() (state, verifier, nonce string, err error) {
	if state, err = randomBase64URL(32); err != nil {
		return
	}
	if verifier, err = randomBase64URL(32); err != nil {
		return
	}
	nonce, err = randomBase64URL(32)
	return
}

func (s *Server) microsoftOAuthCallback(w http.ResponseWriter, r *http.Request) {
	cfg := s.state().config
	if !s.authLimiter.Allow(clientIP(r, cfg.Server.TrustedProxyHops)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, errors.New("too many attempts; try again shortly"))
		return
	}
	if !cfg.Auth.Microsoft.Enabled {
		writeError(w, http.StatusNotFound, errors.New("signing in with Microsoft is not enabled on this instance"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	cookieSecret, hasCookie := readOAuthCookie(cfg, r)
	s.setOAuthCookie(w, r, "", -time.Second)
	deny := func(reason, code string) {
		s.audit(r, "auth.login.denied", "", "", "microsoft", "denied", slog.String("reason", reason))
		http.Redirect(w, r, "/#/sign-in?error="+code, http.StatusFound)
	}
	if !hasCookie {
		deny("missing_transaction", "oauth_failed")
		return
	}
	tx, err := s.store.ConsumeOAuthTransaction(r.Context(), cookieSecret)
	if err != nil || tx.Provider != "microsoft" || tx.State == "" || tx.PKCEVerifier == "" || tx.Nonce == "" {
		deny("invalid_transaction", "oauth_failed")
		return
	}
	if tx.LinkUserID != "" {
		deny = func(reason, _ string) {
			s.finishLink(w, r, tickets.ProviderMicrosoft, tx.LinkUserID, errors.New(reason))
		}
	}
	if errParam := strings.TrimSpace(r.URL.Query().Get("error")); errParam != "" {
		// Microsoft says why in error_description, such as an admin's approval
		// being needed; it goes to the log, not the page.
		s.audit(r, "auth.oauth_error", "", "", "microsoft", "denied", slog.String("error", errParam), slog.String("description", truncateForLog(r.URL.Query().Get("error_description"))))
		code := "oauth_denied"
		if errParam != "access_denied" {
			code = "microsoft_refused"
		}
		deny("oauth_"+errParam, code)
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
	profile, err := s.fetchMicrosoftProfile(r.Context(), cfg, code, tx.PKCEVerifier, tx.Nonce)
	if err != nil {
		s.audit(r, "auth.oauth_error", "", "", "microsoft", "denied", slog.String("error", truncateForLog(err.Error())))
		deny("oauth_exchange_failed", "oauth_failed")
		return
	}
	if !cfg.Auth.Microsoft.AllowsTenant(profile.TenantID) {
		s.audit(r, "auth.login.denied", "", profile.Email, "microsoft:"+profile.Email, "denied", slog.String("reason", "tenant"), slog.String("tenant", profile.TenantID))
		if tx.LinkUserID != "" {
			http.Redirect(w, r, "/#/settings/account?error=tenant", http.StatusFound)
			return
		}
		http.Redirect(w, r, "/#/sign-in?error=tenant", http.StatusFound)
		return
	}

	if tx.LinkUserID != "" {
		if !s.linkedBy(r, tx.LinkUserID) {
			http.Redirect(w, r, "/#/sign-in", http.StatusFound)
			return
		}
		err := s.store.LinkAccount(r.Context(), tickets.LinkedAccount{UserID: tx.LinkUserID, Provider: tickets.ProviderMicrosoft, Subject: profile.Subject(), Name: profile.Name, Email: profile.Email})
		s.finishLink(w, r, tickets.ProviderMicrosoft, tx.LinkUserID, err)
		return
	}

	resolved, err := s.store.ResolveMicrosoftLogin(r.Context(), profile, tx.InviteID)
	if errors.Is(err, tickets.ErrUserDisabled) {
		s.audit(r, "auth.login.denied", resolved.User.ID, profile.Email, "microsoft:"+profile.Email, "denied", slog.String("reason", "disabled"))
		http.Redirect(w, r, "/#/sign-in?error=disabled", http.StatusFound)
		return
	}
	if errors.Is(err, tickets.ErrNotInvited) {
		s.audit(r, "auth.login.denied", "", profile.Email, "microsoft:"+profile.Email, "denied", slog.String("reason", "not_invited"))
		http.Redirect(w, r, "/#/sign-in?error=not_invited", http.StatusFound)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	sessionSecret, _, err := s.store.CreateUserSession(r.Context(), resolved.User.ID, r.UserAgent(), clientIP(r, cfg.Server.TrustedProxyHops))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.setSessionCookie(w, r, sessionSecret, sessionMaxAge)
	name := memberName(resolved.User)
	if resolved.Outcome == "invited" {
		s.audit(r, "invite.accepted", resolved.User.ID, name, resolved.InviteID, "succeeded", slog.String("role", resolved.User.Role))
	}
	s.audit(r, "auth.login.succeeded", resolved.User.ID, name, resolved.User.ID, "succeeded", slog.String("method", "microsoft"))
	http.Redirect(w, r, sanitizeReturnTo(tx.ReturnTo), http.StatusFound)
}

// memberName is how a member is named in the audit log.
func memberName(user tickets.User) string {
	if user.GitHubLogin != "" {
		return user.GitHubLogin
	}
	if user.Email != "" {
		return user.Email
	}
	return user.Name
}

func truncateForLog(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 300 {
		return text[:300] + "…"
	}
	return text
}

// microsoftClaims are the ID token claims Machinist reads.
type microsoftClaims struct {
	Audience          string `json:"aud"`
	Issuer            string `json:"iss"`
	TenantID          string `json:"tid"`
	ObjectID          string `json:"oid"`
	Nonce             string `json:"nonce"`
	Expires           int64  `json:"exp"`
	NotBefore         int64  `json:"nbf"`
	Name              string `json:"name"`
	Email             string `json:"email"`
	PreferredUsername string `json:"preferred_username"`
}

// fetchMicrosoftProfile trades a sign-in code for an ID token and reads who it
// names. The token comes straight from Microsoft's token endpoint over TLS,
// which vouches for it as OpenID Connect allows (Core 1.0, section 3.1.3.7),
// so its signature is not checked; its audience, issuer, times and nonce are.
func (s *Server) fetchMicrosoftProfile(ctx context.Context, cfg config.Config, code, verifier, nonce string) (tickets.MicrosoftProfile, error) {
	form := url.Values{
		"client_id":     {cfg.Auth.Microsoft.ClientID},
		"client_secret": {cfg.Auth.Microsoft.ClientSecret},
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {s.microsoftCallbackURL(cfg)},
		"code_verifier": {verifier},
		"scope":         {"openid profile email"},
	}
	endpoint := strings.TrimRight(s.microsoftLoginBase, "/") + "/" + microsoftAuthority(cfg) + "/oauth2/v2.0/token"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return tickets.MicrosoftProfile{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := s.oauthHTTPClient.Do(req)
	if err != nil {
		return tickets.MicrosoftProfile{}, err
	}
	defer resp.Body.Close()
	var reply struct {
		IDToken          string `json:"id_token"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&reply); err != nil {
		return tickets.MicrosoftProfile{}, fmt.Errorf("microsoft token exchange status %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK || reply.IDToken == "" {
		return tickets.MicrosoftProfile{}, fmt.Errorf("microsoft token exchange status %d: %s %s", resp.StatusCode, reply.Error, reply.ErrorDescription)
	}
	claims, err := idTokenClaims(reply.IDToken)
	if err != nil {
		return tickets.MicrosoftProfile{}, err
	}
	now := s.now()
	switch {
	case claims.Audience != cfg.Auth.Microsoft.ClientID:
		return tickets.MicrosoftProfile{}, errors.New("microsoft ID token is for another app")
	case claims.TenantID == "" || claims.ObjectID == "":
		return tickets.MicrosoftProfile{}, errors.New("microsoft ID token names no tenant or account")
	case claims.Issuer != microsoftIssuerBase+claims.TenantID+"/v2.0":
		return tickets.MicrosoftProfile{}, fmt.Errorf("microsoft ID token has issuer %q", claims.Issuer)
	case subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(nonce)) != 1:
		return tickets.MicrosoftProfile{}, errors.New("microsoft ID token carries another sign-in's nonce")
	case now.After(time.Unix(claims.Expires, 0).Add(microsoftClockSkew)):
		return tickets.MicrosoftProfile{}, errors.New("microsoft ID token has expired")
	case claims.NotBefore != 0 && now.Add(microsoftClockSkew).Before(time.Unix(claims.NotBefore, 0)):
		return tickets.MicrosoftProfile{}, errors.New("microsoft ID token is not valid yet")
	}
	email := claims.Email
	if email == "" && strings.Contains(claims.PreferredUsername, "@") {
		email = claims.PreferredUsername
	}
	return tickets.MicrosoftProfile{TenantID: claims.TenantID, ObjectID: claims.ObjectID, Name: claims.Name, Email: email}, nil
}

// idTokenClaims reads the claims of a JSON Web Token.
func idTokenClaims(token string) (microsoftClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return microsoftClaims{}, errors.New("microsoft ID token is not a JSON Web Token")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return microsoftClaims{}, fmt.Errorf("microsoft ID token: %w", err)
	}
	var claims microsoftClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return microsoftClaims{}, fmt.Errorf("microsoft ID token: %w", err)
	}
	return claims, nil
}
