package controlplane

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/passwords"
	"github.com/owainlewis/machinist/internal/tickets"
)

const (
	// Each email address gets passwordAttemptBurst sign-in attempts, and one
	// more every passwordAttemptEvery, whatever addresses they come from: the
	// per-address limit that stops guessing spread across many addresses.
	passwordAttemptBurst = 5.0
	passwordAttemptEvery = 3 * time.Minute
	// Each email address is sent at most passwordResetBurst reset links, and
	// one more every passwordResetEvery.
	passwordResetBurst = 3.0
	passwordResetEvery = 20 * time.Minute
	// resetMailTimeout bounds sending a reset link, which happens after the
	// reply so the reply says nothing about whether the account exists.
	resetMailTimeout = 30 * time.Second
)

func newPasswordLimiters(now func() time.Time) (attempts, resets *ipRateLimiter) {
	attempts = newIPRateLimiter(authRateLimitMaxEntries, 1/passwordAttemptEvery.Seconds(), passwordAttemptBurst, now)
	resets = newIPRateLimiter(authRateLimitMaxEntries, 1/passwordResetEvery.Seconds(), passwordResetBurst, now)
	return attempts, resets
}

// errBadPassword is the one answer to a wrong email or password, whichever
// was wrong.
var errBadPassword = errors.New("that email and password do not match an account here")

// allowAuthAttempt applies the per-address limit on sign-in attempts, and
// writes the refusal.
func (s *Server) allowAuthAttempt(w http.ResponseWriter, r *http.Request) bool {
	if s.authLimiter.Allow(clientIP(r, s.state().config.Server.TrustedProxyHops)) {
		return true
	}
	w.Header().Set("Retry-After", "60")
	writeError(w, http.StatusTooManyRequests, errors.New("too many attempts; try again shortly"))
	return false
}

// passwordsOn writes a refusal unless people may sign in with a password.
func (s *Server) passwordsOn(w http.ResponseWriter) bool {
	if s.state().config.Auth.Password.Enabled {
		return true
	}
	writeError(w, http.StatusNotFound, errors.New("signing in with a password is not enabled on this instance"))
	return false
}

// passwordSignIn signs a member in with their email address and password.
func (s *Server) passwordSignIn(w http.ResponseWriter, r *http.Request) {
	if !s.allowAuthAttempt(w, r) || !s.passwordsOn(w) {
		return
	}
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	email := tickets.NormalizeEmail(req.Email)
	if email == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, errors.New("enter your email address and password"))
		return
	}
	if len(req.Password) > 4*passwords.MaxLength {
		writeError(w, http.StatusUnauthorized, errBadPassword)
		return
	}
	if !s.passwordAttempts.Allow(email) {
		s.audit(r, "auth.login.denied", "", email, "password:"+email, "denied", slog.String("reason", "rate_limited"))
		w.Header().Set("Retry-After", fmt.Sprint(int(passwordAttemptEvery.Seconds())))
		writeError(w, http.StatusTooManyRequests, errors.New("too many sign-in attempts for this account; wait a few minutes, or reset your password"))
		return
	}
	password, user, err := s.store.PasswordByEmail(r.Context(), email)
	if errors.Is(err, tickets.ErrNotFound) {
		passwords.Waste(req.Password)
		s.audit(r, "auth.login.denied", "", email, "password:"+email, "denied", slog.String("reason", "no_account"))
		writeError(w, http.StatusUnauthorized, errBadPassword)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := passwords.Verify(password.Hash, req.Password); err != nil {
		s.audit(r, "auth.login.denied", user.ID, email, "password:"+email, "denied", slog.String("reason", "wrong_password"))
		writeError(w, http.StatusUnauthorized, errBadPassword)
		return
	}
	if user.DisabledAt != nil {
		s.audit(r, "auth.login.denied", user.ID, email, "password:"+email, "denied", slog.String("reason", "disabled"))
		writeError(w, http.StatusForbidden, errors.New("your account has been disabled; contact an administrator to regain access"))
		return
	}
	if passwords.NeedsRehash(password.Hash) {
		if stronger, err := passwords.Hash(req.Password); err == nil {
			_ = s.store.RehashPassword(r.Context(), user.ID, password.Hash, stronger)
		}
	}
	s.startSession(w, r, user, "password")
	writeJSON(w, http.StatusOK, map[string]string{"name": memberName(user)})
}

// startSession signs user in on this browser.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, user tickets.User, method string) bool {
	secret, _, err := s.store.CreateUserSession(r.Context(), user.ID, r.UserAgent(), clientIP(r, s.state().config.Server.TrustedProxyHops))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return false
	}
	s.setSessionCookie(w, r, secret, sessionMaxAge)
	s.audit(r, "auth.login.succeeded", user.ID, memberName(user), user.ID, "succeeded", slog.String("method", method))
	return true
}

// acceptInviteWithPassword makes the member the invite prepared on this
// browser asks for, who signs in with its email address and a password they
// choose now.
func (s *Server) acceptInviteWithPassword(w http.ResponseWriter, r *http.Request) {
	if !s.allowAuthAttempt(w, r) || !s.passwordsOn(w) {
		return
	}
	var req struct {
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	// A weak password is refused before the invite is used up, so the
	// person can try another.
	if err := passwords.Check(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	cfg := s.state().config
	cookieSecret, ok := readOAuthCookie(cfg, r)
	if !ok {
		writeError(w, http.StatusBadRequest, errors.New("open your invite link again, then choose a password"))
		return
	}
	hash, err := passwords.Hash(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	prepared, err := s.store.ConsumeOAuthTransaction(r.Context(), cookieSecret)
	s.setOAuthCookie(w, r, "", -time.Second)
	if err != nil || prepared.InviteID == "" {
		writeError(w, http.StatusBadRequest, errors.New("open your invite link again, then choose a password"))
		return
	}
	resolved, err := s.store.AcceptInviteWithPassword(r.Context(), prepared.InviteID, req.Name, hash)
	switch {
	case errors.Is(err, tickets.ErrNotInvited):
		s.audit(r, "auth.login.denied", "", "", "password", "denied", slog.String("reason", "not_invited"))
		writeError(w, http.StatusBadRequest, errors.New("this invite link is invalid or has expired; ask an admin for a new one"))
		return
	case errors.Is(err, tickets.ErrEmailTaken):
		s.audit(r, "auth.login.denied", "", "", "password", "denied", slog.String("reason", "email_taken"))
		writeError(w, http.StatusConflict, errors.New("someone here already signs in with this invite's email address; sign in, or reset your password"))
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r, "invite.accepted", resolved.User.ID, memberName(resolved.User), resolved.InviteID, "succeeded", slog.String("role", resolved.User.Role), slog.String("method", "password"))
	if !s.startSession(w, r, resolved.User, "password") {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": memberName(resolved.User)})
}

func (s *Server) buildPasswordResetURL(secret string) string {
	path := "/#/reset-password#" + secret
	if pub := strings.TrimRight(s.state().config.Server.PublicURL, "/"); pub != "" {
		return pub + path
	}
	return path
}

// forgotPassword emails a reset link to the member who signs in with the
// address given, if there is one. The reply is the same either way.
func (s *Server) forgotPassword(w http.ResponseWriter, r *http.Request) {
	if !s.allowAuthAttempt(w, r) || !s.passwordsOn(w) {
		return
	}
	var req struct {
		Email string `json:"email"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	email := tickets.NormalizeEmail(req.Email)
	if email == "" {
		writeError(w, http.StatusBadRequest, errors.New("enter the email address you sign in with"))
		return
	}
	sender, err := s.currentMailer(r.Context())
	if err != nil || sender == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("this Machinist cannot send email yet; ask an admin for a reset link"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusAccepted, map[string]bool{"accepted": true})
	if !s.passwordResets.Allow(email) {
		s.audit(r, "password.reset_denied", "", email, "password:"+email, "denied", slog.String("reason", "rate_limited"))
		return
	}
	password, user, err := s.store.PasswordByEmail(r.Context(), email)
	if err != nil || user.DisabledAt != nil {
		return
	}
	secret, expires, err := s.store.CreatePasswordReset(r.Context(), user.ID)
	if err != nil {
		s.audit(r, "password.reset_failed", user.ID, email, user.ID, "failed", slog.String("error", err.Error()))
		return
	}
	instance := ""
	if parsed, err := url.Parse(s.state().config.Server.PublicURL); err == nil {
		instance = parsed.Host
	}
	subject, body := passwordResetEmail(instance, s.buildPasswordResetURL(secret), expires)
	// Sending takes seconds only when the account exists; do it after the
	// reply so its timing gives nothing away.
	// The request is copied, since the server reuses it once this returns.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), resetMailTimeout)
	later := r.Clone(ctx)
	go func() {
		defer cancel()
		if err := sender.Send(ctx, password.Email, subject, body); err != nil {
			s.audit(later, "password.reset_email_failed", user.ID, email, user.ID, "failed", slog.String("error", err.Error()))
			return
		}
		s.audit(later, "password.reset_emailed", user.ID, email, user.ID, "succeeded")
	}()
}

// passwordResetEmail is the message that carries a reset link.
func passwordResetEmail(instance, link string, expires time.Time) (subject, body string) {
	subject = "Reset your Machinist password"
	if instance != "" {
		subject += " at " + instance
	}
	body = fmt.Sprintf(`Someone asked to reset the password you sign in to Machinist with.

Open this link to choose a new one:

%s

The link works once, until %s. If you did not ask for this, you can ignore it: your password stays as it is.
`, link, expires.UTC().Format("2 January 2006 15:04 MST"))
	return subject, body
}

// checkPasswordReset says which account a reset link is for, while it works.
func (s *Server) checkPasswordReset(w http.ResponseWriter, r *http.Request) {
	if !s.allowAuthAttempt(w, r) || !s.passwordsOn(w) {
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	_, password, err := s.store.PasswordResetFor(r.Context(), strings.TrimSpace(req.Token))
	if errors.Is(err, tickets.ErrNotFound) || errors.Is(err, tickets.ErrUserDisabled) {
		writeError(w, http.StatusNotFound, errors.New("this reset link is invalid or has expired; ask for a new one"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"email": password.Email})
}

// resetPassword sets a new password with a reset link, signs the member out
// everywhere else, and in here.
func (s *Server) resetPassword(w http.ResponseWriter, r *http.Request) {
	if !s.allowAuthAttempt(w, r) || !s.passwordsOn(w) {
		return
	}
	var req struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	if err := passwords.Check(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	hash, err := passwords.Hash(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	user, err := s.store.ResetPassword(r.Context(), strings.TrimSpace(req.Token), hash)
	if errors.Is(err, tickets.ErrNotFound) || errors.Is(err, tickets.ErrUserDisabled) {
		writeError(w, http.StatusNotFound, errors.New("this reset link is invalid or has expired; ask for a new one"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r, "password.reset", user.ID, memberName(user), user.ID, "succeeded")
	if !s.startSession(w, r, user, "password") {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": memberName(user)})
}

// setMyPassword sets or changes the signed-in member's password, and the email
// address they sign in with. Changing one needs the current password, and
// signs the member out of their other browsers.
func (s *Server) setMyPassword(w http.ResponseWriter, r *http.Request, tokenName string) {
	p, ok := signedInMember(w, r)
	if !ok || !s.passwordsOn(w) {
		return
	}
	var req struct {
		Email           string `json:"email"`
		CurrentPassword string `json:"current_password"`
		Password        string `json:"password"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	current, err := s.store.PasswordOf(r.Context(), p.UserID)
	had := err == nil
	if err != nil && !errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if had {
		if !s.passwordAttempts.Allow("user:" + p.UserID) {
			writeError(w, http.StatusTooManyRequests, errors.New("too many attempts; wait a few minutes"))
			return
		}
		if req.CurrentPassword == "" || len(req.CurrentPassword) > 4*passwords.MaxLength || passwords.Verify(current.Hash, req.CurrentPassword) != nil {
			writeError(w, http.StatusBadRequest, errors.New("your current password is not right"))
			return
		}
	}
	email := strings.TrimSpace(req.Email)
	if email == "" && had {
		email = current.Email
	}
	if email = tickets.NormalizeEmail(email); email == "" {
		writeError(w, http.StatusBadRequest, errors.New("enter the email address to sign in with"))
		return
	}
	newPassword := req.Password
	if newPassword == "" && had {
		// Changing only the email address keeps the password.
		newPassword = req.CurrentPassword
	}
	if err := passwords.Check(newPassword); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	hash, err := passwords.Hash(newPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	err = s.store.SetPassword(r.Context(), p.UserID, email, hash)
	if errors.Is(err, tickets.ErrEmailTaken) {
		writeError(w, http.StatusConflict, errors.New("another member signs in with that email address"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	action := "password.set"
	if had {
		action = "password.changed"
		if err := s.store.RevokeUserSessions(r.Context(), p.UserID, p.SessionID); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, action, actorID, actorName, p.UserID, "succeeded", slog.String("email", email))
	saved, err := s.store.PasswordOf(r.Context(), p.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, passwordView(saved, true))
}

// passwordView is the password row on My Account.
func passwordView(password tickets.Password, available bool) *linkedAccountView {
	view := &linkedAccountView{Available: available, SignIn: true}
	if password.UserID != "" {
		updated := password.UpdatedAt
		view.Linked, view.Email, view.LinkedAt = true, password.Email, &updated
	}
	if !available {
		view.Reason = "Signing in with a password is off on this Machinist."
	}
	return view
}
