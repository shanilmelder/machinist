package controlplane

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/secretbox"
	"github.com/owainlewis/machinist/internal/tickets"
	"github.com/owainlewis/machinist/internal/totp"
)

// twoFactorClock is a clock a test moves on by hand, a code period at a time.
type twoFactorClock struct{ now time.Time }

func (c *twoFactorClock) next() { c.now = c.now.Add(totp.Period) }

// newTwoFactorFixture is a Machinist with password sign-in and a secret key,
// on a clock the test moves, with the owainlewis admin signed in with GitHub.
func newTwoFactorFixture(t *testing.T) (*oauthFixture, *twoFactorClock, *http.Cookie) {
	t.Helper()
	of, _, admin := newPasswordFixture(t)
	box, err := secretbox.New(testSecretKey)
	if err != nil {
		t.Fatal(err)
	}
	of.server.secrets = box
	clock := &twoFactorClock{now: time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)}
	of.server.now = func() time.Time { return clock.now }
	// These tests sign in more often than one address may in a minute.
	of.server.authLimiter = newIPRateLimiter(authRateLimitMaxEntries, 100, 100, time.Now)
	of.server.passwordAttempts = newIPRateLimiter(authRateLimitMaxEntries, 100, 100, time.Now)
	return of, clock, admin
}

func challengeCookie(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == secureTwoFactorCookie {
			return cookie
		}
	}
	return nil
}

// turnOnTwoFactor sets up an authenticator app for the member signed in as
// session, and returns its secret and their recovery codes.
func (of *oauthFixture) turnOnTwoFactor(t *testing.T, clock *twoFactorClock, session *http.Cookie) (string, []string) {
	t.Helper()
	status, setup := of.call(t, http.MethodPost, "/api/v1/me/two-factor/setup", nil, session)
	secret, _ := setup["secret"].(string)
	if status != http.StatusOK || secret == "" || !strings.HasPrefix(setup["uri"].(string), "otpauth://totp/") || !strings.HasPrefix(setup["qr_svg"].(string), "<svg ") {
		t.Fatalf("setup = %d %v", status, setup)
	}
	secret = strings.ReplaceAll(secret, " ", "")
	if status, reply := of.call(t, http.MethodPost, "/api/v1/me/two-factor/enable", map[string]string{"code": "000000"}, session); status != http.StatusBadRequest {
		t.Fatalf("enable with a wrong code = %d %v", status, reply)
	}
	status, enabled := of.call(t, http.MethodPost, "/api/v1/me/two-factor/enable", map[string]string{"code": codeAt(t, secret, clock)}, session)
	raw, _ := enabled["recovery_codes"].([]any)
	if status != http.StatusOK || len(raw) != tickets.RecoveryCodeCount {
		t.Fatalf("enable = %d %v", status, enabled)
	}
	codes := make([]string, len(raw))
	for i, code := range raw {
		codes[i] = code.(string)
	}
	return secret, codes
}

func codeAt(t *testing.T, secret string, clock *twoFactorClock) string {
	t.Helper()
	code, err := totp.Code(secret, totp.Step(clock.now))
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func TestAMemberTurnsOnTwoFactorAndSignsInWithACode(t *testing.T) {
	of, clock, _ := newTwoFactorFixture(t)
	const password = "a long enough password"
	member := of.acceptWithPassword(t, "ada@contoso.com", password)
	if status, view := of.call(t, http.MethodGet, "/api/v1/me/two-factor", nil, member); status != http.StatusOK || view["available"] != true || view["enabled"] != false {
		t.Fatalf("view = %d %v", status, view)
	}

	// A second browser that signed in before is signed out once it is on.
	other := of.post(t, "/api/v1/auth/password", map[string]string{"email": "ada@contoso.com", "password": password})
	otherSession := findCookie(other.Result())
	secret, recovery := of.turnOnTwoFactor(t, clock, member)
	if status, _ := of.call(t, http.MethodGet, "/api/v1/me", nil, otherSession); status != http.StatusUnauthorized {
		t.Fatalf("the other browser is still signed in: %d", status)
	}
	if status, view := of.call(t, http.MethodGet, "/api/v1/me/two-factor", nil, member); status != http.StatusOK || view["enabled"] != true || view["recovery_codes_left"] != float64(10) {
		t.Fatalf("view = %d %v", status, view)
	}

	// The password alone no longer signs her in.
	signIn := of.post(t, "/api/v1/auth/password", map[string]string{"email": "ada@contoso.com", "password": password})
	challenge := challengeCookie(signIn)
	if signIn.Code != http.StatusOK || findCookie(signIn.Result()) != nil || challenge == nil || !strings.Contains(signIn.Body.String(), `"two_factor_required":true`) {
		t.Fatalf("sign in = %d %s %v", signIn.Code, signIn.Body, signIn.Result().Cookies())
	}
	// The code that turned it on was spent.
	if rec := of.post(t, "/api/v1/auth/two-factor", map[string]string{"code": codeAt(t, secret, clock)}, challenge); rec.Code != http.StatusBadRequest {
		t.Fatalf("a spent code = %d %s", rec.Code, rec.Body)
	}
	if rec := of.post(t, "/api/v1/auth/two-factor", map[string]string{"code": "123456"}); rec.Code != http.StatusGone {
		t.Fatalf("no sign-in = %d %s", rec.Code, rec.Body)
	}
	clock.next()
	verified := of.post(t, "/api/v1/auth/two-factor", map[string]string{"code": codeAt(t, secret, clock)}, challenge)
	session := findCookie(verified.Result())
	if verified.Code != http.StatusOK || session == nil {
		t.Fatalf("verify = %d %s", verified.Code, verified.Body)
	}
	if status, me := of.call(t, http.MethodGet, "/api/v1/me", nil, session); status != http.StatusOK {
		t.Fatalf("me = %d %v", status, me)
	}
	if rec := of.post(t, "/api/v1/auth/two-factor", map[string]string{"code": codeAt(t, secret, clock)}, challenge); rec.Code != http.StatusGone {
		t.Fatalf("a finished sign-in = %d %s", rec.Code, rec.Body)
	}

	// A recovery code works once, written any way.
	signIn = of.post(t, "/api/v1/auth/password", map[string]string{"email": "ada@contoso.com", "password": password})
	challenge = challengeCookie(signIn)
	verified = of.post(t, "/api/v1/auth/two-factor", map[string]string{"code": " " + strings.ToUpper(recovery[0]) + " "}, challenge)
	if verified.Code != http.StatusOK || findCookie(verified.Result()) == nil || !strings.Contains(verified.Body.String(), `"recovery_codes_left":9`) {
		t.Fatalf("recovery code = %d %s", verified.Code, verified.Body)
	}
	signIn = of.post(t, "/api/v1/auth/password", map[string]string{"email": "ada@contoso.com", "password": password})
	if rec := of.post(t, "/api/v1/auth/two-factor", map[string]string{"code": recovery[0]}, challengeCookie(signIn)); rec.Code != http.StatusBadRequest {
		t.Fatalf("a used recovery code = %d %s", rec.Code, rec.Body)
	}

	// New recovery codes take the place of the old.
	clock.next()
	status, renewed := of.call(t, http.MethodPost, "/api/v1/me/two-factor/recovery-codes", map[string]string{"code": codeAt(t, secret, clock)}, session)
	if codes, _ := renewed["recovery_codes"].([]any); status != http.StatusOK || len(codes) != tickets.RecoveryCodeCount {
		t.Fatalf("renew = %d %v", status, renewed)
	}
	signIn = of.post(t, "/api/v1/auth/password", map[string]string{"email": "ada@contoso.com", "password": password})
	if rec := of.post(t, "/api/v1/auth/two-factor", map[string]string{"code": recovery[1]}, challengeCookie(signIn)); rec.Code != http.StatusBadRequest {
		t.Fatalf("an old recovery code = %d %s", rec.Code, rec.Body)
	}

	// Turning it off takes a code.
	if status, _ := of.call(t, http.MethodPost, "/api/v1/me/two-factor/disable", map[string]string{"code": "000000"}, session); status != http.StatusBadRequest {
		t.Fatalf("disable with a wrong code = %d", status)
	}
	clock.next()
	if status, view := of.call(t, http.MethodPost, "/api/v1/me/two-factor/disable", map[string]string{"code": codeAt(t, secret, clock)}, session); status != http.StatusOK || view["enabled"] != false {
		t.Fatalf("disable = %d %v", status, view)
	}
	signIn = of.post(t, "/api/v1/auth/password", map[string]string{"email": "ada@contoso.com", "password": password})
	if signIn.Code != http.StatusOK || findCookie(signIn.Result()) == nil {
		t.Fatalf("sign in after turning it off = %d %s", signIn.Code, signIn.Body)
	}
}

func TestWrongCodesEndTheSignIn(t *testing.T) {
	of, clock, _ := newTwoFactorFixture(t)
	const password = "a long enough password"
	member := of.acceptWithPassword(t, "ada@contoso.com", password)
	secret, _ := of.turnOnTwoFactor(t, clock, member)
	signIn := of.post(t, "/api/v1/auth/password", map[string]string{"email": "ada@contoso.com", "password": password})
	challenge := challengeCookie(signIn)
	for attempt := 1; attempt < tickets.TwoFactorChallengeAttempts; attempt++ {
		if rec := of.post(t, "/api/v1/auth/two-factor", map[string]string{"code": "000000"}, challenge); rec.Code != http.StatusBadRequest {
			t.Fatalf("wrong code %d = %d %s", attempt, rec.Code, rec.Body)
		}
	}
	if rec := of.post(t, "/api/v1/auth/two-factor", map[string]string{"code": "000000"}, challenge); rec.Code != http.StatusGone {
		t.Fatalf("the last wrong code = %d %s", rec.Code, rec.Body)
	}
	clock.next()
	if rec := of.post(t, "/api/v1/auth/two-factor", map[string]string{"code": codeAt(t, secret, clock)}, challenge); rec.Code != http.StatusGone {
		t.Fatalf("a right code after the sign-in ended = %d %s", rec.Code, rec.Body)
	}
}

func TestAPasswordResetStillAsksForTheCode(t *testing.T) {
	of, clock, _ := newTwoFactorFixture(t)
	member := of.acceptWithPassword(t, "ada@contoso.com", "a long enough password")
	of.turnOnTwoFactor(t, clock, member)
	user, err := of.store.FindUserByIDOrLogin(t.Context(), mustMemberID(t, of, member))
	if err != nil {
		t.Fatal(err)
	}
	secret, _, err := of.store.CreatePasswordReset(t.Context(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec := of.post(t, "/api/v1/auth/password/reset", map[string]string{"token": secret, "password": "another long password"})
	if rec.Code != http.StatusOK || findCookie(rec.Result()) != nil || challengeCookie(rec) == nil {
		t.Fatalf("reset = %d %s", rec.Code, rec.Body)
	}
}

func mustMemberID(t *testing.T, of *oauthFixture, session *http.Cookie) string {
	t.Helper()
	status, me := of.call(t, http.MethodGet, "/api/v1/me", nil, session)
	user, _ := me["user"].(map[string]any)
	id, _ := user["id"].(string)
	if status != http.StatusOK || id == "" {
		t.Fatalf("me = %d %v", status, me)
	}
	return id
}

func TestGitHubSignInAsksForTheCodeThenGoesWhereItWasHeaded(t *testing.T) {
	of, clock, admin := newTwoFactorFixture(t)
	secret, _ := of.turnOnTwoFactor(t, clock, admin)
	callback, session := of.doOAuthLogin(t, "/#/jobs", nil)
	if callback.StatusCode != http.StatusFound || callback.Header.Get("Location") != "/#/sign-in?two_factor=1" || session != nil {
		t.Fatalf("callback = %d %s %v", callback.StatusCode, callback.Header.Get("Location"), session)
	}
	var challenge *http.Cookie
	for _, cookie := range callback.Cookies() {
		if cookie.Name == secureTwoFactorCookie {
			challenge = cookie
		}
	}
	clock.next()
	verified := of.post(t, "/api/v1/auth/two-factor", map[string]string{"code": codeAt(t, secret, clock)}, challenge)
	if verified.Code != http.StatusOK || findCookie(verified.Result()) == nil || !strings.Contains(verified.Body.String(), `"return_to":"/#/jobs"`) {
		t.Fatalf("verify = %d %s", verified.Code, verified.Body)
	}
}

func TestAnAdminTurnsOffTwoFactorForAMemberWhoLostTheirApp(t *testing.T) {
	of, clock, admin := newTwoFactorFixture(t)
	const password = "a long enough password"
	member := of.acceptWithPassword(t, "ada@contoso.com", password)
	of.turnOnTwoFactor(t, clock, member)
	id := mustMemberID(t, of, member)

	rec := of.doReq(http.MethodGet, "/api/v1/team/members", admin, "", nil)
	if !strings.Contains(rec.Body.String(), `"two_factor":true`) {
		t.Fatalf("members = %s", rec.Body)
	}
	if rec := of.doReq(http.MethodDelete, "/api/v1/team/members/"+id+"/two-factor", member, "", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("a member resetting = %d %s", rec.Code, rec.Body)
	}
	if rec := of.doReq(http.MethodDelete, "/api/v1/team/members/"+id+"/two-factor", admin, "", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("reset = %d %s", rec.Code, rec.Body)
	}
	if rec := of.doReq(http.MethodDelete, "/api/v1/team/members/"+id+"/two-factor", admin, "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("reset again = %d %s", rec.Code, rec.Body)
	}
	signIn := of.post(t, "/api/v1/auth/password", map[string]string{"email": "ada@contoso.com", "password": password})
	if signIn.Code != http.StatusOK || findCookie(signIn.Result()) == nil {
		t.Fatalf("sign in = %d %s", signIn.Code, signIn.Body)
	}
}

func TestTwoFactorNeedsTheSecretKey(t *testing.T) {
	of, _, admin := newTwoFactorFixture(t)
	of.server.secrets = nil
	if status, view := of.call(t, http.MethodGet, "/api/v1/me/two-factor", nil, admin); status != http.StatusOK || view["available"] != false || !strings.Contains(view["reason"].(string), "MACHINIST_SECRET_KEY") {
		t.Fatalf("view = %d %v", status, view)
	}
	if status, reply := of.call(t, http.MethodPost, "/api/v1/me/two-factor/setup", nil, admin); status != http.StatusConflict {
		t.Fatalf("setup = %d %v", status, reply)
	}
}

func TestAdminsRequireTwoFactorAndMembersSetItUpFirst(t *testing.T) {
	of, clock, admin := newTwoFactorFixture(t)
	const password = "a long enough password"
	member := of.acceptWithPassword(t, "ada@contoso.com", password)

	// An admin turns it on for everyone only once they use it themselves.
	if status, reply := of.call(t, http.MethodPut, "/api/v1/team/two-factor", map[string]bool{"required": true}, admin); status != http.StatusConflict {
		t.Fatalf("require without an app of one's own = %d %v", status, reply)
	}
	if status, _ := of.call(t, http.MethodPut, "/api/v1/team/two-factor", map[string]bool{"required": true}, member); status != http.StatusForbidden {
		t.Fatalf("a member requiring it = %d", status)
	}
	of.turnOnTwoFactor(t, clock, admin)
	status, rule := of.call(t, http.MethodPut, "/api/v1/team/two-factor", map[string]bool{"required": true}, admin)
	if status != http.StatusOK || rule["required"] != true || rule["members_without"] != float64(1) {
		t.Fatalf("require = %d %v", status, rule)
	}

	// The member may only see who they are, set up an app, and sign out.
	if status, me := of.call(t, http.MethodGet, "/api/v1/me", nil, member); status != http.StatusOK || me["two_factor_setup_required"] != true {
		t.Fatalf("me = %d %v", status, me)
	}
	if status, reply := of.call(t, http.MethodGet, "/api/v1/tickets", nil, member); status != http.StatusForbidden || reply["two_factor_setup_required"] != true {
		t.Fatalf("jobs before setting up = %d %v", status, reply)
	}
	if status, _ := of.call(t, http.MethodGet, "/api/v1/tickets", nil, admin); status != http.StatusOK {
		t.Fatalf("the admin, who uses an app, was held back: %d", status)
	}
	secret, _ := of.turnOnTwoFactor(t, clock, member)
	if status, me := of.call(t, http.MethodGet, "/api/v1/me", nil, member); status != http.StatusOK || me["two_factor_setup_required"] != false {
		t.Fatalf("me after setting up = %d %v", status, me)
	}
	if status, _ := of.call(t, http.MethodGet, "/api/v1/tickets", nil, member); status != http.StatusOK {
		t.Fatalf("jobs after setting up = %d", status)
	}

	// While it is required, nobody turns their own off.
	clock.next()
	if status, reply := of.call(t, http.MethodPost, "/api/v1/me/two-factor/disable", map[string]string{"code": codeAt(t, secret, clock)}, member); status != http.StatusConflict {
		t.Fatalf("turning it off while required = %d %v", status, reply)
	}

	// Tokens are never held back.
	token, err := of.store.CreateToken(t.Context(), "ops", tickets.RoleOperator)
	if err != nil {
		t.Fatal(err)
	}
	rec := of.doReq(http.MethodGet, "/api/v1/tickets", nil, token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("a token was held back: %d %s", rec.Code, rec.Body)
	}

	if status, rule := of.call(t, http.MethodPut, "/api/v1/team/two-factor", map[string]bool{"required": false}, admin); status != http.StatusOK || rule["required"] != false {
		t.Fatalf("stop requiring = %d %v", status, rule)
	}
}
