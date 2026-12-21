package controlplane

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/owainlewis/machinist/internal/config"
	"github.com/owainlewis/machinist/internal/tickets"
)

// twoFactorRuleTTL is how long a control plane trusts what it last read of
// the rule: another control plane may change it meanwhile.
const twoFactorRuleTTL = 10 * time.Second

// errSetUpTwoFactor is the answer to a member who must set up two-factor
// authentication before anything else.
var errSetUpTwoFactor = errors.New("an admin requires two-factor authentication: set up an authenticator app on My Account first")

// twoFactorRule caches whether admins require two-factor authentication.
type twoFactorRule struct {
	mu      sync.Mutex
	on      bool
	readAt  time.Time
	present bool
}

// twoFactorRequired reports whether admins require every member to sign in
// with a code.
func (s *Server) twoFactorRequired(ctx context.Context) (bool, error) {
	rule := &s.twoFactorRule
	rule.mu.Lock()
	defer rule.mu.Unlock()
	if rule.present && time.Since(rule.readAt) < twoFactorRuleTTL {
		return rule.on, nil
	}
	value, err := s.store.Setting(ctx, tickets.SettingRequireTwoFactor)
	if err != nil && !errors.Is(err, tickets.ErrNotFound) {
		return false, err
	}
	rule.on, rule.readAt, rule.present = value == "true", time.Now(), true
	return rule.on, nil
}

func (s *Server) forgetTwoFactorRule() {
	s.twoFactorRule.mu.Lock()
	s.twoFactorRule.present = false
	s.twoFactorRule.mu.Unlock()
}

// twoFactorSetupNeeded reports whether p is a member who must set up
// two-factor authentication before doing anything else. Tokens never are.
func (s *Server) twoFactorSetupNeeded(ctx context.Context, p Principal) (bool, error) {
	if p.Kind != "user" || p.UserID == "" || s.secrets == nil {
		// Without the secret key nobody can set an app up, so the rule
		// cannot hold anyone back.
		return false, nil
	}
	required, err := s.twoFactorRequired(ctx)
	if err != nil || !required {
		return false, err
	}
	on, err := s.store.HasTwoFactor(ctx, p.UserID)
	return !on, err
}

// allowWithoutSetup writes the refusal for a member who must set up
// two-factor authentication first, and reports whether p may go on.
func (s *Server) allowWithoutSetup(w http.ResponseWriter, r *http.Request, p Principal) bool {
	needed, err := s.twoFactorSetupNeeded(r.Context(), p)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return false
	}
	if needed {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": errSetUpTwoFactor.Error(), "two_factor_setup_required": true})
		return false
	}
	return true
}

// twoFactorRuleView is what Settings → Members shows of the rule.
type twoFactorRuleView struct {
	Required bool `json:"required"`
	// Available is false without MACHINIST_SECRET_KEY, and Reason says so.
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	// MembersWithout counts the active members who have no authenticator
	// app yet: they set one up at their next visit while it is required.
	MembersWithout int `json:"members_without"`
}

func (s *Server) twoFactorRuleView(ctx context.Context) (twoFactorRuleView, error) {
	required, err := s.twoFactorRequired(ctx)
	if err != nil {
		return twoFactorRuleView{}, err
	}
	without, err := s.store.MembersWithoutTwoFactor(ctx)
	if err != nil {
		return twoFactorRuleView{}, err
	}
	view := twoFactorRuleView{Required: required, Available: s.secrets != nil, MembersWithout: without}
	if !view.Available {
		view.Reason = "An admin turns two-factor authentication on by setting " + config.SecretKeyEnv + " on the control plane."
	}
	return view, nil
}

func (s *Server) getTwoFactorRule(w http.ResponseWriter, r *http.Request, _ string) {
	view, err := s.twoFactorRuleView(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, view)
}

// setTwoFactorRule makes every member sign in with a code from an
// authenticator app, or stops requiring it. An admin who signs in as a member
// turns it on only once they use an app themselves.
func (s *Server) setTwoFactorRule(w http.ResponseWriter, r *http.Request, tokenName string) {
	var req struct {
		Required *bool `json:"required"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	if req.Required == nil {
		writeError(w, http.StatusBadRequest, errors.New("specify required"))
		return
	}
	if *req.Required {
		if s.secrets == nil {
			writeError(w, http.StatusConflict, fmt.Errorf("two-factor authentication is off: set %s on the control plane first", config.SecretKeyEnv))
			return
		}
		if p, ok := principalFromRequest(r); ok && p.Kind == "user" {
			on, err := s.store.HasTwoFactor(r.Context(), p.UserID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			if !on {
				writeError(w, http.StatusConflict, errors.New("set up two-factor authentication for yourself on My Account first"))
				return
			}
		}
	}
	var err error
	if *req.Required {
		err = s.store.SetSetting(r.Context(), tickets.SettingRequireTwoFactor, "true")
	} else {
		err = s.store.DeleteSetting(r.Context(), tickets.SettingRequireTwoFactor)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.forgetTwoFactorRule()
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "two_factor.rule_changed", actorID, actorName, "require_two_factor", "succeeded", slog.Bool("required", *req.Required))
	s.getTwoFactorRule(w, r, tokenName)
}
