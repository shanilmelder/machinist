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

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/tickets"
	"github.com/owainlewis/machinist/internal/totp"
)

const (
	twoFactorCookie       = "machinist_2fa"
	secureTwoFactorCookie = "__Host-machinist_2fa"
	// Each member gets twoFactorAttemptBurst codes, and one more every
	// twoFactorAttemptEvery, across all their sign-ins: a million codes are
	// out of reach of guessing at that pace.
	twoFactorAttemptBurst = 10.0
	twoFactorAttemptEvery = time.Minute
)

var (
	errWrongCode = errors.New("that code is not right; enter the newest code from your authenticator app, or one of your recovery codes")
	// errSignInAgain is the answer once a sign-in waiting for a code has
	// expired or taken too many wrong codes.
	errSignInAgain = errors.New("this sign-in has expired; sign in again")
)

func newTwoFactorLimiter(now func() time.Time) *ipRateLimiter {
	return newIPRateLimiter(authRateLimitMaxEntries, 1/twoFactorAttemptEvery.Seconds(), twoFactorAttemptBurst, now)
}

// twoFactorPlace is where a member's authenticator secret is kept, which the
// sealed secret is bound to.
func twoFactorPlace(userID string) string { return userID + "/two_factor" }

func twoFactorCookieName(cfg config.Config, r *http.Request) string {
	if isHTTPS(cfg, r) {
		return secureTwoFactorCookie
	}
	return twoFactorCookie
}

func (s *Server) setTwoFactorCookie(w http.ResponseWriter, r *http.Request, value string, maxAge time.Duration) {
	cfg := s.state().config
	http.SetCookie(w, &http.Cookie{
		Name:     twoFactorCookieName(cfg, r),
		Value:    value,
		Path:     "/",
		MaxAge:   int(maxAge.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(cfg, r),
	})
}

func readTwoFactorCookie(cfg config.Config, r *http.Request) (string, bool) {
	cookie, err := r.Cookie(twoFactorCookieName(cfg, r))
	if err != nil || cookie.Value == "" {
		return "", false
	}
	return cookie.Value, true
}

// startSession signs user in on this browser once method let them in. When
// they use two-factor authentication it starts a sign-in that waits for their
// code instead, which goes on to returnTo, and reports pending. ok is false
// once it has written a failure.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, user tickets.User, method, returnTo string) (pending, ok bool) {
	on, err := s.store.HasTwoFactor(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return false, false
	}
	if on {
		secret, _, err := s.store.CreateTwoFactorChallenge(r.Context(), user.ID, method, returnTo)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return false, false
		}
		s.setTwoFactorCookie(w, r, secret, tickets.TwoFactorChallengeTTL)
		s.audit(r, "auth.login.code_requested", user.ID, memberName(user), user.ID, "pending", slog.String("method", method))
		return true, true
	}
	return false, s.openSession(w, r, user, method, "")
}

// openSession signs user in on this browser, after every factor they use.
func (s *Server) openSession(w http.ResponseWriter, r *http.Request, user tickets.User, method, secondFactor string) bool {
	secret, _, err := s.store.CreateUserSession(r.Context(), user.ID, r.UserAgent(), clientIP(r, s.state().config.Server.TrustedProxyHops))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return false
	}
	s.setSessionCookie(w, r, secret, sessionMaxAge)
	attrs := []slog.Attr{slog.String("method", method)}
	if secondFactor != "" {
		attrs = append(attrs, slog.String("second_factor", secondFactor))
	}
	s.audit(r, "auth.login.succeeded", user.ID, memberName(user), user.ID, "succeeded", attrs...)
	return true
}

// finishSignIn ends an OAuth sign-in: on to returnTo, or to the sign-in
// page for the member's code.
func (s *Server) finishSignIn(w http.ResponseWriter, r *http.Request, user tickets.User, method, returnTo string) {
	pending, ok := s.startSession(w, r, user, method, returnTo)
	switch {
	case !ok:
	case pending:
		http.Redirect(w, r, "/#/sign-in?two_factor=1", http.StatusFound)
	default:
		http.Redirect(w, r, sanitizeReturnTo(returnTo), http.StatusFound)
	}
}

// signInPending is the reply to a sign-in whose password was right, which
// waits for the member's code.
func signInPending(w http.ResponseWriter) {
	writeJSON(w, http.StatusOK, map[string]any{"two_factor_required": true})
}

// verifySignInCode finishes a sign-in that waits for a code from the member's
// authenticator app, or one of their recovery codes.
func (s *Server) verifySignInCode(w http.ResponseWriter, r *http.Request) {
	if !s.allowAuthAttempt(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var req struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	secret, ok := readTwoFactorCookie(s.state().config, r)
	if !ok {
		writeError(w, http.StatusGone, errSignInAgain)
		return
	}
	challenge, err := s.store.TwoFactorChallengeFor(r.Context(), secret)
	if errors.Is(err, tickets.ErrNotFound) || errors.Is(err, tickets.ErrTwoFactorChallengeSpent) {
		s.setTwoFactorCookie(w, r, "", -time.Second)
		writeError(w, http.StatusGone, errSignInAgain)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if strings.TrimSpace(req.Code) == "" {
		writeError(w, http.StatusBadRequest, errors.New("enter the code from your authenticator app"))
		return
	}
	user, err := s.store.FindUserByIDOrLogin(r.Context(), challenge.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if user.DisabledAt != nil {
		_ = s.store.EndTwoFactorChallenge(r.Context(), secret)
		s.setTwoFactorCookie(w, r, "", -time.Second)
		writeError(w, http.StatusForbidden, errors.New("your account has been disabled; contact an administrator to regain access"))
		return
	}
	if !s.twoFactorAttempts.Allow(user.ID) {
		s.audit(r, "auth.login.denied", user.ID, memberName(user), user.ID, "denied", slog.String("reason", "code_rate_limited"))
		w.Header().Set("Retry-After", fmt.Sprint(int(twoFactorAttemptEvery.Seconds())))
		writeError(w, http.StatusTooManyRequests, errors.New("too many codes for this account; wait a minute and try again"))
		return
	}
	factor, err := s.checkSecondFactor(r.Context(), user.ID, req.Code)
	if errors.Is(err, errWrongCode) {
		s.audit(r, "auth.login.denied", user.ID, memberName(user), user.ID, "denied", slog.String("reason", "wrong_code"), slog.String("method", challenge.Method))
		if err := s.store.FailTwoFactorChallenge(r.Context(), secret); errors.Is(err, tickets.ErrTwoFactorChallengeSpent) {
			s.setTwoFactorCookie(w, r, "", -time.Second)
			writeError(w, http.StatusGone, errors.New("too many wrong codes; sign in again"))
			return
		}
		writeError(w, http.StatusBadRequest, errWrongCode)
		return
	}
	if errors.Is(err, errTwoFactorOff) {
		// An admin turned it off meanwhile: the first factor stands alone.
		factor = ""
	} else if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.store.EndTwoFactorChallenge(r.Context(), secret); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.setTwoFactorCookie(w, r, "", -time.Second)
	if !s.openSession(w, r, user, challenge.Method, factor) {
		return
	}
	reply := map[string]any{"name": memberName(user), "return_to": sanitizeReturnTo(challenge.ReturnTo)}
	if factor == "recovery_code" {
		if current, err := s.store.TwoFactorOf(r.Context(), user.ID); err == nil {
			reply["recovery_codes_left"] = current.RecoveryCodes
		}
	}
	writeJSON(w, http.StatusOK, reply)
}

var errTwoFactorOff = errors.New("two-factor authentication is off")

// checkSecondFactor spends code, from the member's authenticator app or one
// of their recovery codes, and says which it was: "app" or "recovery_code".
func (s *Server) checkSecondFactor(ctx context.Context, userID, code string) (string, error) {
	factor, err := s.store.TwoFactorOf(ctx, userID)
	if errors.Is(err, tickets.ErrNotFound) || (err == nil && !factor.On()) {
		return "", errTwoFactorOff
	}
	if err != nil {
		return "", err
	}
	if totp.LooksLikeCode(code) {
		secret, err := s.openTwoFactorSecret(userID, factor)
		if err != nil {
			return "", err
		}
		step, err := totp.Verify(secret, code, s.now(), factor.LastStep)
		if err != nil {
			return "", errWrongCode
		}
		used, err := s.store.UseTwoFactorStep(ctx, userID, step)
		if err != nil {
			return "", err
		}
		if !used {
			return "", errWrongCode
		}
		return "app", nil
	}
	used, err := s.store.UseRecoveryCode(ctx, userID, code)
	if err != nil {
		return "", err
	}
	if !used {
		return "", errWrongCode
	}
	return "recovery_code", nil
}

// openTwoFactorSecret is a member's authenticator secret, unsealed.
func (s *Server) openTwoFactorSecret(userID string, factor tickets.TwoFactor) (string, error) {
	if s.secrets == nil {
		return "", fmt.Errorf("Machinist cannot check authenticator codes until an admin sets %s again; enter one of your recovery codes", config.SecretKeyEnv)
	}
	secret, err := s.secrets.Open(factor.Secret, twoFactorPlace(userID))
	if err != nil {
		return "", fmt.Errorf("Machinist cannot check authenticator codes: was %s changed? Enter one of your recovery codes, or ask an admin to turn two-factor authentication off for you", config.SecretKeyEnv)
	}
	return secret, nil
}

// twoFactorView is what My Account shows of a member's two-factor
// authentication.
type twoFactorView struct {
	// Available is false when Machinist cannot keep authenticator secrets,
	// and Reason says why.
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	Enabled   bool   `json:"enabled"`
	// Required says an admin requires it, so it cannot be turned off.
	Required          bool       `json:"required"`
	EnabledAt         *time.Time `json:"enabled_at,omitempty"`
	RecoveryCodesLeft int        `json:"recovery_codes_left"`
}

func (s *Server) twoFactorView(ctx context.Context, userID string) (twoFactorView, error) {
	required, err := s.twoFactorRequired(ctx)
	if err != nil {
		return twoFactorView{}, err
	}
	view := twoFactorView{Available: s.secrets != nil, Required: required}
	if !view.Available {
		view.Reason = "An admin turns this on by setting " + config.SecretKeyEnv + " on the control plane."
	}
	factor, err := s.store.TwoFactorOf(ctx, userID)
	if errors.Is(err, tickets.ErrNotFound) {
		return view, nil
	}
	if err != nil {
		return twoFactorView{}, err
	}
	if factor.On() {
		view.Enabled = true
		view.EnabledAt = factor.ConfirmedAt
		view.RecoveryCodesLeft = factor.RecoveryCodes
	}
	return view, nil
}

// twoFactorMember is the signed-in member, for the pages that set up their
// own two-factor authentication.
func twoFactorMember(w http.ResponseWriter, r *http.Request) (Principal, bool) {
	p, ok := principalFromRequest(r)
	if !ok || p.UserID == "" {
		writeError(w, http.StatusForbidden, errors.New("two-factor authentication is for members who sign in with an account of their own, not a token"))
		return Principal{}, false
	}
	return p, true
}

func (s *Server) getMyTwoFactor(w http.ResponseWriter, r *http.Request, _ string) {
	p, ok := twoFactorMember(w, r)
	if !ok {
		return
	}
	view, err := s.twoFactorView(r.Context(), p.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, view)
}

// setUpMyTwoFactor makes a new authenticator secret for the signed-in member
// to scan, which turns on once they enter a code from it.
func (s *Server) setUpMyTwoFactor(w http.ResponseWriter, r *http.Request, _ string) {
	p, ok := twoFactorMember(w, r)
	if !ok {
		return
	}
	if s.secrets == nil {
		writeError(w, http.StatusConflict, fmt.Errorf("two-factor authentication is off: an admin sets %s on the control plane", config.SecretKeyEnv))
		return
	}
	user, err := s.store.FindUserByIDOrLogin(r.Context(), p.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	secret, err := totp.NewSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	sealed, err := s.secrets.Seal(secret, twoFactorPlace(user.ID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.store.StartTwoFactor(r.Context(), user.ID, sealed); errors.Is(err, tickets.ErrTwoFactorOn) {
		writeError(w, http.StatusConflict, errors.New("two-factor authentication is already on; turn it off first to move it to another app"))
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	uri := totp.URI(s.twoFactorIssuer(), twoFactorAccount(user), secret)
	qr, err := totp.QRSVG(uri)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"secret": groupSecret(secret), "uri": uri, "qr_svg": qr})
}

// twoFactorIssuer names this Machinist in authenticator apps, with its host
// when it has one, so codes for two instances are told apart.
func (s *Server) twoFactorIssuer() string {
	if parsed, err := url.Parse(s.state().config.Server.PublicURL); err == nil && parsed.Hostname() != "" {
		return "Machinist (" + parsed.Hostname() + ")"
	}
	return "Machinist"
}

// twoFactorAccount names the member in authenticator apps.
func twoFactorAccount(user tickets.User) string {
	switch {
	case user.Email != "":
		return user.Email
	case user.GitHubLogin != "":
		return user.GitHubLogin
	}
	return memberName(user)
}

// groupSecret writes a secret in groups of four, as people type it.
func groupSecret(secret string) string {
	var grouped strings.Builder
	for i, r := range secret {
		if i > 0 && i%4 == 0 {
			grouped.WriteByte(' ')
		}
		grouped.WriteRune(r)
	}
	return grouped.String()
}

// enableMyTwoFactor turns two-factor authentication on once the member enters
// a code from the app they set up, gives them their recovery codes, and signs
// them out of their other browsers, which got in without a code.
func (s *Server) enableMyTwoFactor(w http.ResponseWriter, r *http.Request, _ string) {
	p, ok := twoFactorMember(w, r)
	if !ok {
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	factor, err := s.store.TwoFactorOf(r.Context(), p.UserID)
	if errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusConflict, errors.New("set up your authenticator app first"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if factor.On() {
		writeError(w, http.StatusConflict, errors.New("two-factor authentication is already on"))
		return
	}
	secret, err := s.openTwoFactorSecret(p.UserID, factor)
	if err != nil {
		writeError(w, http.StatusConflict, errors.New("set up your authenticator app again"))
		return
	}
	step, err := totp.Verify(secret, req.Code, s.now(), 0)
	if err != nil {
		writeError(w, http.StatusBadRequest, errors.New("that code is not right; enter the six-digit code your authenticator app shows for Machinist now"))
		return
	}
	codes, hashes, err := tickets.NewRecoveryCodes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.store.ConfirmTwoFactor(r.Context(), p.UserID, step, hashes); errors.Is(err, tickets.ErrTwoFactorOn) {
		writeError(w, http.StatusConflict, errors.New("two-factor authentication is already on"))
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.store.RevokeUserSessions(r.Context(), p.UserID, p.SessionID); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r, "two_factor.enabled", p.UserID, p.Name, p.UserID, "succeeded")
	s.writeRecoveryCodes(w, r, p.UserID, codes)
}

func (s *Server) writeRecoveryCodes(w http.ResponseWriter, r *http.Request, userID string, codes []string) {
	view, err := s.twoFactorView(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"two_factor": view, "recovery_codes": codes})
}

// renewMyRecoveryCodes gives the member new recovery codes in place of all
// they had, once they enter a code.
func (s *Server) renewMyRecoveryCodes(w http.ResponseWriter, r *http.Request, _ string) {
	p, ok := s.memberWithCode(w, r)
	if !ok {
		return
	}
	codes, hashes, err := tickets.NewRecoveryCodes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.store.ReplaceRecoveryCodes(r.Context(), p.UserID, hashes); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r, "two_factor.recovery_codes_renewed", p.UserID, p.Name, p.UserID, "succeeded")
	s.writeRecoveryCodes(w, r, p.UserID, codes)
}

// disableMyTwoFactor turns the member's two-factor authentication off once
// they enter a code, or drops an app they had not finished setting up.
func (s *Server) disableMyTwoFactor(w http.ResponseWriter, r *http.Request, _ string) {
	p, ok := twoFactorMember(w, r)
	if !ok {
		return
	}
	factor, err := s.store.TwoFactorOf(r.Context(), p.UserID)
	if errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusNotFound, errors.New("two-factor authentication is already off"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if factor.On() {
		required, err := s.twoFactorRequired(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if required {
			writeError(w, http.StatusConflict, errors.New("an admin requires two-factor authentication, so it stays on; to move it to a new phone, ask an admin to reset it"))
			return
		}
		if _, ok := s.memberWithCode(w, r); !ok {
			return
		}
	}
	if err := s.store.RemoveTwoFactor(r.Context(), p.UserID); err != nil && !errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if factor.On() {
		s.audit(r, "two_factor.disabled", p.UserID, p.Name, p.UserID, "succeeded")
	}
	view, err := s.twoFactorView(r.Context(), p.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// memberWithCode is the signed-in member once the code in the request's body
// checks out, from their authenticator app or a recovery code.
func (s *Server) memberWithCode(w http.ResponseWriter, r *http.Request) (Principal, bool) {
	p, ok := twoFactorMember(w, r)
	if !ok {
		return Principal{}, false
	}
	var req struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return Principal{}, false
	}
	if !s.twoFactorAttempts.Allow(p.UserID) {
		w.Header().Set("Retry-After", fmt.Sprint(int(twoFactorAttemptEvery.Seconds())))
		writeError(w, http.StatusTooManyRequests, errors.New("too many codes for this account; wait a minute and try again"))
		return Principal{}, false
	}
	_, err := s.checkSecondFactor(r.Context(), p.UserID, req.Code)
	switch {
	case errors.Is(err, errTwoFactorOff):
		writeError(w, http.StatusConflict, errors.New("two-factor authentication is off"))
	case errors.Is(err, errWrongCode):
		writeError(w, http.StatusBadRequest, errWrongCode)
	case err != nil:
		writeError(w, http.StatusBadRequest, err)
	default:
		return p, true
	}
	return Principal{}, false
}

// resetMemberTwoFactor turns a member's two-factor authentication off, for an
// admin helping someone who lost their authenticator app and recovery codes.
func (s *Server) resetMemberTwoFactor(w http.ResponseWriter, r *http.Request, tokenName string) {
	id := r.PathValue("id")
	user, err := s.store.FindUserByIDOrLogin(r.Context(), id)
	if errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusNotFound, errors.New("member not found"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.store.RemoveTwoFactor(r.Context(), user.ID); errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusNotFound, errors.New("this member does not use two-factor authentication"))
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "member.two_factor_reset", actorID, actorName, user.ID, "succeeded")
	w.WriteHeader(http.StatusNoContent)
}
